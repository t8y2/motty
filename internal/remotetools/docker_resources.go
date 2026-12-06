package remotetools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Kind is a sort of Docker object besides containers.
type Kind uint8

// The kinds listed.
const (
	Images Kind = iota
	Volumes
	Networks
)

// Resource is one image, volume or network as the cells its table shows. Key is
// what Remove addresses it by: an image's reference (or its ID when untagged), a
// volume's name, a network's ID.
type Resource struct {
	Key      string
	Cells    []string
	Dangling bool // true for untagged (<none>:<none>) images
}

// listing is the command and the number of `|` separated fields it prints.
func (kind Kind) listing() (command string, fields int) {
	switch kind {
	case Volumes:
		return "docker volume ls --format '{{.Name}}|{{.Driver}}|{{.Scope}}' 2>&1", 3
	case Networks:
		return "docker network ls --format '{{.ID}}|{{.Name}}|{{.Driver}}|{{.Scope}}' 2>&1", 4
	}
	return "docker images --format '{{.ID}}|{{.Repository}}:{{.Tag}}|{{.Size}}|{{.CreatedSince}}' 2>&1", 4
}

func (kind Kind) legacyListing() (command, unsupportedField string) {
	switch kind {
	case Volumes:
		return "docker volume ls --format '{{.Name}}|{{.Driver}}' 2>&1", "Scope"
	case Networks:
		return "docker network ls --format '{{.ID}}|{{.Name}}|{{.Driver}}' 2>&1", "Scope"
	default:
		return "docker images --format '{{.ID}}|{{.Repository}}:{{.Tag}}|{{.Size}}' 2>&1", "CreatedSince"
	}
}

func missingTemplateField(output []byte, field string) bool {
	text := string(output)
	return strings.Contains(text, "<."+field+">") && strings.Contains(text, "can't evaluate field "+field)
}

func appendMissingResourceField(output []byte) []byte {
	var rows strings.Builder
	for _, row := range strings.Split(string(output), "\n") {
		row = strings.TrimSuffix(row, "\r")
		if row != "" {
			rows.WriteString(row)
			rows.WriteString("|\n")
		}
	}
	return []byte(rows.String())
}

// Docker object names are a restricted alphabet; an image reference may also
// carry a registry path, a tag and a digest.
var referencePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/@-]{0,255}$`)

// Resources lists every object of the kind.
func Resources(ctx context.Context, runner Runner, kind Kind) ([]Resource, error) {
	command, fields := kind.listing()
	output, err := runner.RunCommand(ctx, command, maxOutput)
	legacyCommand, optionalField := kind.legacyListing()
	legacy := err != nil && missingTemplateField(output, optionalField)
	if legacy {
		output, err = runner.RunCommand(ctx, legacyCommand, maxOutput)
	}
	if err != nil {
		text := strings.TrimSpace(string(output))
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		if text == "" {
			return nil, err
		}
		line, _, _ := strings.Cut(text, "\n")
		return nil, &Failure{Message: line, Err: err}
	}
	if legacy {
		output = appendMissingResourceField(output)
	}
	list, err := ParseResources(kind, output, fields)
	if err != nil {
		return nil, err
	}
	if kind == Networks {
		addNetworkSubnets(ctx, runner, list)
	}
	return list, nil
}

// ParseResources reads a listing command's output.
func ParseResources(kind Kind, output []byte, fields int) ([]Resource, error) {
	var list []Resource
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", fields)
		if len(parts) != fields {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		resource := Resource{Cells: parts}
		switch kind {
		case Images:
			// Cells: name (repository:tag), ID, size, age. An image with several
			// tags is one row per tag; an untagged one is removed by its ID.
			resource.Key = parts[1]
			if strings.HasSuffix(parts[1], ":<none>") || strings.HasPrefix(parts[1], "<none>:") || parts[1] == "<none>:<none>" {
				resource.Key = parts[0]
				resource.Dangling = true
			}
			resource.Cells = []string{parts[1], parts[0], parts[2], parts[3]}
		case Volumes:
			resource.Key = parts[0]
		case Networks:
			// Cells: name, subnet, ID, driver, scope. The listing has no subnet;
			// addNetworkSubnets fills that cell from inspect.
			resource.Key = parts[0]
			resource.Cells = []string{parts[1], "", parts[0], parts[2], parts[3]}
		}
		if !referencePattern.MatchString(resource.Key) {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		list = append(list, resource)
	}
	if kind == Volumes {
		// Docker names a volume nobody named with 64 hex digits. A server can have
		// hundreds of them, so the named ones come first and survive the limit.
		sort.SliceStable(list, func(a, b int) bool { return !anonymousVolume(list[a].Key) && anonymousVolume(list[b].Key) })
	}
	if len(list) > maxItems {
		list = list[:maxItems]
	}
	return list, nil
}

// networkSubnetCell is where a network row keeps the subnet its listing does
// not print: after the name, before the ID.
const networkSubnetCell = 1

// networkShortIDLength is the number of an ID's leading characters both engines
// print in a listing, while an inspect reports the whole thing.
const networkShortIDLength = 12

// networkInspectReport is the part of an inspected network this package reads.
// Docker reports the subnets under IPAM.Config, Podman under Subnets, and JSON
// matches field names without case, so one report reads both engines.
type networkInspectReport struct {
	ID      string          `json:"id"`
	IPAM    networkIPAM     `json:"ipam"`
	Subnets []networkSubnet `json:"subnets"`
}

type networkIPAM struct {
	Config []networkSubnet `json:"config"`
}

type networkSubnet struct {
	Subnet string `json:"subnet"`
}

// subnetText is every address range the network hands out, as one cell.
func (report networkInspectReport) subnetText() string {
	parts := make([]string, 0, len(report.IPAM.Config)+len(report.Subnets))
	for _, config := range report.IPAM.Config {
		if config.Subnet != "" {
			parts = append(parts, config.Subnet)
		}
	}
	for _, subnet := range report.Subnets {
		if subnet.Subnet != "" {
			parts = append(parts, subnet.Subnet)
		}
	}
	return strings.Join(parts, ", ")
}

// addNetworkSubnets fills each network row's subnet cell. `docker network ls`
// does not print it, so one inspect reads them all by the IDs the listing just
// produced. A subnet is more than the table needs to stay useful, so an inspect
// that fails or answers in a shape this package does not know leaves the cells
// empty instead of failing the tab; rows keep their keys either way.
func addNetworkSubnets(ctx context.Context, runner Runner, list []Resource) {
	ids := make([]string, 0, len(list))
	for _, resource := range list {
		ids = append(ids, resource.Key)
	}
	if len(ids) == 0 {
		return
	}
	output, _ := runner.RunCommand(ctx, "docker network inspect "+strings.Join(ids, " "), maxOutput)
	var reports []networkInspectReport
	if json.Unmarshal(output, &reports) != nil {
		return
	}
	subnets := make(map[string]string, len(reports)*2)
	for _, report := range reports {
		if report.ID == "" {
			continue
		}
		text := report.subnetText()
		subnets[report.ID] = text
		if len(report.ID) > networkShortIDLength {
			subnets[report.ID[:networkShortIDLength]] = text
		}
	}
	for index := range list {
		list[index].Cells[networkSubnetCell] = subnets[list[index].Key]
	}
}

var anonymousVolumePattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func anonymousVolume(name string) bool { return anonymousVolumePattern.MatchString(name) }

// RemoveResource removes one image, volume or network by its Key. Docker itself
// refuses what is in use, and its one-line reason is returned.
func RemoveResource(ctx context.Context, runner Runner, kind Kind, key string) error {
	if !referencePattern.MatchString(key) {
		return fmt.Errorf("remotetools: %q is not a docker object name", key)
	}
	verb := "rmi"
	switch kind {
	case Volumes:
		verb = "volume rm"
	case Networks:
		verb = "network rm"
	}
	return run(ctx, runner, "docker "+verb+" "+key+" 2>&1")
}

// ValidName reports whether name is acceptable for a volume or network created
// here: the characters Docker allows in an object name.
func ValidName(name string) bool { return validName(name) }

// PullCommand is the command line that pulls an image, for the user to run in
// their own terminal: a pull takes as long as the network does, prints its
// progress, and the user may want to stop it.
func PullCommand(runtime Runtime, reference string) (string, bool) {
	if !ValidReference(reference) {
		return "", false
	}
	return runtime.CLI() + " pull " + reference, true
}

// SaveCommand is the command line that writes an image to a tar archive at path
// on the server, for the user to run in their own terminal: an archive can be
// gigabytes, and the user may want to watch or stop it. A leading ~/ is left for
// the shell to expand; path is otherwise quoted, and a path that could end the
// line early is refused.
func SaveCommand(runtime Runtime, reference, path string) (string, bool) {
	if !ValidReference(reference) || !ValidSavePath(path) {
		return "", false
	}
	target := quoteContainerArgument(path)
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		target = "~/" + quoteContainerArgument(rest)
	}
	return runtime.CLI() + " save -o " + target + " " + reference, true
}

// ValidSavePath reports whether path can name the archive: a file, not the home
// directory itself, with no control characters, which the terminal would act on.
func ValidSavePath(path string) bool {
	if path == "" || path == "~" || strings.HasSuffix(path, "/") || strings.HasPrefix(path, "-") {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// SaveFileName is the archive name offered for an image: its reference with the
// characters a file name should not carry replaced.
func SaveFileName(reference string) string {
	name := strings.NewReplacer("/", "-", ":", "-", "@", "-").Replace(reference)
	return name + ".tar"
}

// ValidReference reports whether reference is acceptable as an image reference.
func ValidReference(reference string) bool { return referencePattern.MatchString(reference) }

// CreateResource creates an empty volume or a network (the default bridge
// driver) with the given name. Docker refuses a name in use; its one-line
// reason is returned.
func CreateResource(ctx context.Context, runner Runner, kind Kind, name string) error {
	if !validName(name) {
		return fmt.Errorf("remotetools: %q is not a docker object name", name)
	}
	switch kind {
	case Volumes:
		return run(ctx, runner, "docker volume create "+name+" 2>&1")
	case Networks:
		return run(ctx, runner, "docker network create "+name+" 2>&1")
	}
	return fmt.Errorf("remotetools: images are pulled, not created")
}

// PruneTarget identifies which category of unused container engine resources
// to reclaim.
type PruneTarget uint8

const (
	PruneDanglingImages PruneTarget = iota
	PruneUnusedImages
	PruneStoppedContainers
	PruneUnusedVolumes
	PruneUnusedNetworks
	PruneBuildCache
)

func (target PruneTarget) command() string {
	switch target {
	case PruneUnusedImages:
		return "docker image prune -a -f 2>&1"
	case PruneStoppedContainers:
		return "docker container prune -f 2>&1"
	case PruneUnusedVolumes:
		return "docker volume prune -f 2>&1"
	case PruneUnusedNetworks:
		return "docker network prune -f 2>&1"
	case PruneBuildCache:
		return "docker builder prune -f 2>&1"
	default:
		return "docker image prune -f 2>&1"
	}
}

// PruneResult captures the summary returned by a prune command.
type PruneResult struct {
	Reclaimed string
	Output    string
}

// Prune removes unused Docker/Podman objects of the chosen category.
func Prune(ctx context.Context, runner Runner, target PruneTarget) (PruneResult, error) {
	output, err := runner.RunCommand(ctx, target.command(), maxOutput)
	text := strings.TrimSpace(string(output))
	if err != nil {
		if missingContainerCLI(output) {
			return PruneResult{}, ErrNoContainerRuntime
		}
		if text != "" {
			line, _, _ := strings.Cut(text, "\n")
			return PruneResult{}, &Failure{Message: line, Err: err}
		}
		return PruneResult{}, err
	}
	return ParsePruneOutput(text), nil
}

// ParsePruneOutput extracts the reclaimed space line when present.
func ParsePruneOutput(text string) PruneResult {
	result := PruneResult{Output: text}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "total reclaimed space:") {
			_, value, _ := strings.Cut(trimmed, ":")
			result.Reclaimed = strings.TrimSpace(value)
			break
		}
	}
	return result
}

// DiskUsageRow is one category returned by `docker system df`.
type DiskUsageRow struct {
	Type        string `json:"Type"`
	TotalCount  string `json:"TotalCount"`
	Active      string `json:"Active"`
	Size        string `json:"Size"`
	Reclaimable string `json:"Reclaimable"`
}

// DiskUsage reads engine storage usage via `docker system df --format '{{json .}}'`.
func DiskUsage(ctx context.Context, runner Runner) ([]DiskUsageRow, error) {
	output, err := runner.RunCommand(ctx, "docker system df --format '{{json .}}' 2>&1", maxOutput)
	if err != nil {
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		text := strings.TrimSpace(string(output))
		if text != "" {
			line, _, _ := strings.Cut(text, "\n")
			return nil, &Failure{Message: line, Err: err}
		}
		return nil, err
	}
	return ParseDiskUsage(output)
}

// ParseDiskUsage reads either NDJSON (`{{json .}}`) or JSON array output from
// `docker system df` / `podman system df`.
func ParseDiskUsage(output []byte) ([]DiskUsageRow, error) {
	text := strings.TrimSpace(string(output))
	if text == "" {
		return nil, nil
	}
	if strings.HasPrefix(text, "[") {
		var rows []DiskUsageRow
		if err := json.Unmarshal([]byte(text), &rows); err != nil {
			return nil, ErrMalformed
		}
		return rows, nil
	}
	var rows []DiskUsageRow
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row DiskUsageRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// TagImage applies targetRef to sourceRef. Both references are validated.
func TagImage(ctx context.Context, runner Runner, sourceRef, targetRef string) error {
	if !ValidReference(sourceRef) {
		return fmt.Errorf("remotetools: %q is not an image reference", sourceRef)
	}
	if !ValidReference(targetRef) {
		return fmt.Errorf("remotetools: %q is not an image reference", targetRef)
	}
	return run(ctx, runner, "docker tag "+sourceRef+" "+targetRef+" 2>&1")
}

// ImageHistoryLayer is one layer line from `docker history`.
type ImageHistoryLayer struct {
	ID           string
	CreatedSince string
	Size         string
	CreatedBy    string
}

// ImageHistory lists the layers of an image reference or ID.
func ImageHistory(ctx context.Context, runner Runner, ref string) ([]ImageHistoryLayer, error) {
	if !ValidReference(ref) {
		return nil, fmt.Errorf("remotetools: %q is not an image reference", ref)
	}
	output, err := runner.RunCommand(ctx, "docker history --no-trunc --format '{{.ID}}|{{.CreatedSince}}|{{.Size}}|{{.CreatedBy}}' "+ref+" 2>&1", maxOutput)
	if err != nil {
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		text := strings.TrimSpace(string(output))
		if text != "" {
			line, _, _ := strings.Cut(text, "\n")
			return nil, &Failure{Message: line, Err: err}
		}
		return nil, err
	}
	return ParseImageHistory(output), nil
}

// ParseImageHistory parses pipe-delimited `docker history` lines.
func ParseImageHistory(output []byte) []ImageHistoryLayer {
	var layers []ImageHistoryLayer
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) < 4 {
			continue
		}
		layers = append(layers, ImageHistoryLayer{
			ID:           strings.TrimSpace(parts[0]),
			CreatedSince: strings.TrimSpace(parts[1]),
			Size:         strings.TrimSpace(parts[2]),
			CreatedBy:    strings.TrimSpace(parts[3]),
		})
		if len(layers) == maxItems {
			break
		}
	}
	return layers
}
