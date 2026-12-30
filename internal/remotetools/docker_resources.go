package remotetools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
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
	Key              string
	Cells            []string
	Dangling         bool  // true for untagged (<none>:<none>) images
	InUse            bool  // true when at least one container uses this image or volume
	VolumeUsageError error // the volume usage lookup failed or was incomplete
}

// listingAttempt is one template to try: the command, the number of cells it
// prints, and how many trailing cells to pad when the engine lacks a field.
type listingAttempt struct {
	command string
	fields  int
	pad     int
}

// listingAttempts returns the templates to try in order, richest first. An
// engine that cannot evaluate an optional field falls through to the next.
func (kind Kind) listingAttempts() []listingAttempt {
	switch kind {
	case Volumes:
		return []listingAttempt{
			{"docker volume ls --format '{{.Name}}|{{.Driver}}|{{.Scope}}' 2>&1", 3, 0},
			{"docker volume ls --format '{{.Name}}|{{.Driver}}' 2>&1", 3, 1},
		}
	case Networks:
		return []listingAttempt{
			{"docker network ls --format '{{.ID}}|{{.Name}}|{{.Driver}}|{{.Scope}}' 2>&1", 4, 0},
			{"docker network ls --format '{{.ID}}|{{.Name}}|{{.Driver}}' 2>&1", 4, 1},
			// nerdctl has no Driver or Scope template field; its ID is also
			// empty for the networks it did not create (bridge, host, none).
			{"docker network ls --format '{{.ID}}|{{.Name}}' 2>&1", 4, 2},
		}
	}
	// Images: .Containers is authoritative on Docker 29+ (zero extra commands).
	// Older engines fall back to reference matching via docker ps.
	return []listingAttempt{
		{"docker images --format '{{.ID}}|{{.Repository}}:{{.Tag}}|{{.Size}}|{{.CreatedSince}}|{{.Containers}}' 2>&1", 5, 0},
		{"docker images --format '{{.ID}}|{{.Repository}}:{{.Tag}}|{{.Size}}|{{.CreatedSince}}' 2>&1", 5, 1},
		{"docker images --format '{{.ID}}|{{.Repository}}:{{.Tag}}|{{.Size}}' 2>&1", 5, 2},
	}
}

func missingTemplateField(output []byte, field string) bool {
	text := string(output)
	return strings.Contains(text, "<."+field+">") && strings.Contains(text, "can't evaluate field "+field)
}

// templateFieldError reports whether the engine rejected a template field,
// meaning a simpler template may still work.
func templateFieldError(output []byte) bool {
	text := string(output)
	return strings.Contains(text, "can't evaluate field") ||
		strings.Contains(text, "map has no entry for key")
}

func appendEmptyCells(output []byte, cells int) []byte {
	if cells == 0 {
		return output
	}
	suffix := strings.Repeat("|", cells)
	var rows strings.Builder
	for _, row := range strings.Split(string(output), "\n") {
		row = strings.TrimSuffix(row, "\r")
		if row != "" {
			rows.WriteString(row)
			rows.WriteString(suffix)
			rows.WriteString("\n")
		}
	}
	return []byte(rows.String())
}

// Docker object names are a restricted alphabet; an image reference may also
// carry a registry path, a tag and a digest.
var referencePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/@-]{0,255}$`)

// Resources lists every object of the kind.
func Resources(ctx context.Context, runner Runner, kind Kind) ([]Resource, error) {
	list, attempt, err := listResources(ctx, runner, kind)
	if err != nil {
		return nil, err
	}
	if kind == Images {
		markImagesInUse(ctx, runner, list, attempt.pad > 0)
	}
	if kind == Volumes {
		addVolumeUsers(ctx, runner, list)
	}
	if kind == Networks {
		addNetworkSubnets(ctx, runner, list)
	}
	return list, nil
}

// listResources runs the listing command of the kind and parses it, reading
// nothing else. The networks tab takes the same listing and reads the one
// inspect that follows for both the subnets and the containers on each network.
func listResources(ctx context.Context, runner Runner, kind Kind) ([]Resource, listingAttempt, error) {
	var output []byte
	var err error
	var attempt listingAttempt
	for _, a := range kind.listingAttempts() {
		output, err = runner.RunCommand(ctx, a.command, maxOutput)
		if err == nil {
			attempt = a
			break
		}
		if !templateFieldError(output) {
			attempt = a
			break
		}
		attempt = a
	}
	if err != nil {
		text := strings.TrimSpace(string(output))
		if missingContainerCLI(output) {
			return nil, attempt, ErrNoContainerRuntime
		}
		if text == "" {
			return nil, attempt, err
		}
		line, _, _ := strings.Cut(text, "\n")
		return nil, attempt, &Failure{Message: line, Err: err}
	}
	output = appendEmptyCells(output, attempt.pad)
	list, err := ParseResources(kind, output, attempt.fields)
	if err != nil {
		return nil, attempt, err
	}
	return list, attempt, nil
}

// markImagesInUse sets InUse on each image. When the listing already carries
// .Containers (Docker 29+), the count is authoritative and no extra command is
// needed. Otherwise one docker ps reads the containers' image references and
// matches them in memory.
func markImagesInUse(ctx context.Context, runner Runner, images []Resource, needReferences bool) {
	if len(images) == 0 {
		return
	}
	if !needReferences {
		// .Containers was present: parse the count from the last cell.
		// If any count is unparseable (e.g. "N/A" on some engines), fall
		// through to reference matching rather than silently showing unused.
		parsed := true
		for i := range images {
			if len(images[i].Cells) < 5 {
				parsed = false
				continue
			}
			n, err := strconv.Atoi(strings.TrimSpace(images[i].Cells[4]))
			if err != nil || n < 0 {
				parsed = false
				continue
			}
			if n > 0 {
				images[i].InUse = true
			}
		}
		if parsed {
			return
		}
	}
	// Older engine: read container image references and match.
	output, err := runner.RunCommand(ctx, "docker ps -a --format '{{.ID}}|{{.Image}}' 2>&1", maxOutput)
	if err != nil {
		return // best effort; the listing still matters
	}
	byRef := make(map[string]string, len(images))
	byID := make(map[string][]int, len(images))
	for i := range images {
		id := strings.TrimPrefix(images[i].Cells[1], "sha256:")
		id = id[:min(12, len(id))]
		byRef[images[i].Cells[0]] = id
		byID[id] = append(byID[id], i)
	}
	used := make(map[string]bool)
	var unresolvedContainers []string
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		containerID, ref, hasID := strings.Cut(line, "|")
		if !hasID {
			ref = line
			containerID = ""
		} else {
			containerID = strings.TrimSpace(containerID)
			ref = strings.TrimSpace(ref)
		}
		if ref == "" {
			continue
		}
		if id, ok := matchImageReference(ref, byRef); ok {
			used[id] = true
		} else if hasID && strings.Contains(ref, "@") && referencePattern.MatchString(containerID) {
			unresolvedContainers = append(unresolvedContainers, containerID)
		}
	}
	resolveContainerImageIDs(ctx, runner, unresolvedContainers, used)
	for id := range used {
		for _, i := range byID[id] {
			images[i].InUse = true
		}
	}
}

func resolveContainerImageIDs(ctx context.Context, runner Runner, containerIDs []string, used map[string]bool) {
	const chunkSize = 64
	for start := 0; start < len(containerIDs); start += chunkSize {
		end := min(start+chunkSize, len(containerIDs))
		cmd := "docker inspect --format '{{.Image}}' " + strings.Join(containerIDs[start:end], " ") + " 2>&1"
		output, err := runner.RunCommand(ctx, cmd, maxOutput)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(output), "\n") {
			hexID := strings.TrimPrefix(strings.TrimSpace(line), "sha256:")
			if isHexID(hexID) {
				used[hexID[:min(12, len(hexID))]] = true
			}
		}
	}
}

func matchImageReference(ref string, byRef map[string]string) (string, bool) {
	hexID := strings.TrimPrefix(ref, "sha256:")
	if isHexID(hexID) {
		return hexID[:min(12, len(hexID))], true
	}
	base, _, hasDigest := strings.Cut(ref, "@")
	if hasDigest {
		// Digest-only references (e.g. app@sha256:...) cannot safely guess a tag;
		// only match when an explicit tag is also present (repo:tag@sha256:...).
		if base == "" || !hasExplicitTag(base) {
			return "", false
		}
		ref = base
	}
	candidates := []string{ref}
	if trimmed, ok := strings.CutPrefix(ref, "docker.io/library/"); ok {
		candidates = append(candidates, trimmed)
	} else if trimmed, ok := strings.CutPrefix(ref, "docker.io/"); ok {
		candidates = append(candidates, trimmed)
	}
	for _, candidate := range candidates {
		if id, ok := byRef[candidate]; ok {
			return id, true
		}
		if !hasExplicitTag(candidate) {
			if id, ok := byRef[candidate+":latest"]; ok {
				return id, true
			}
		}
	}
	return "", false
}

func hasExplicitTag(ref string) bool {
	lastSlash := strings.LastIndexByte(ref, '/')
	lastColon := strings.LastIndexByte(ref, ':')
	return lastColon > lastSlash
}

// isHexID reports whether a reference looks like an image ID (12-64 hex chars).
func isHexID(s string) bool {
	if len(s) < 12 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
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
			// Cells: name (repository:tag), ID, size, age, containers count.
			// An image with several tags is one row per tag; an untagged one is
			// removed by its ID. The count cell is empty when the engine's
			// template lacks .Containers (older Docker/Podman).
			resource.Key = parts[1]
			if strings.HasSuffix(parts[1], ":<none>") || strings.HasPrefix(parts[1], "<none>:") || parts[1] == "<none>:<none>" {
				resource.Key = parts[0]
				resource.Dangling = true
			}
			resource.Cells = []string{parts[1], parts[0], parts[2], parts[3]}
			if len(parts) > 4 {
				resource.Cells = append(resource.Cells, parts[4])
			}
		case Volumes:
			resource.Key = parts[0]
		case Networks:
			// Cells: name, subnet, ID, driver, scope. The listing has no subnet;
			// addNetworkSubnets fills that cell from inspect.
			id := parts[0]
			if id == "" {
				// nerdctl does not give its built-in networks an ID; their
				// unique name addresses them instead.
				id = parts[1]
			}
			resource.Key = id
			resource.Cells = []string{parts[1], "", id, parts[2], parts[3]}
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
// matches field names without case, so one report reads both engines. The
// containers on the network come from the same document.
type networkInspectReport struct {
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	IPAM       networkIPAM                `json:"ipam"`
	Subnets    []networkSubnet            `json:"subnets"`
	Containers map[string]networkEndpoint `json:"containers"`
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
	fillNetworkSubnets(list, inspectNetworks(ctx, runner, networkIDs(list)))
}

// networkIDs is what the inspect addresses: the keys the listing printed.
func networkIDs(list []Resource) []string {
	ids := make([]string, 0, len(list))
	for _, resource := range list {
		ids = append(ids, resource.Key)
	}
	return ids
}

// inspectNetworks reads every network's document in one command. An inspect
// that fails or answers in an unknown shape returns nothing; both callers then
// leave their cells empty rather than taking the tab down.
func inspectNetworks(ctx context.Context, runner Runner, ids []string) []networkInspectReport {
	if len(ids) == 0 {
		return nil
	}
	output, _ := runner.RunCommand(ctx, "docker network inspect "+strings.Join(ids, " "), maxOutput)
	var reports []networkInspectReport
	if json.Unmarshal(output, &reports) != nil {
		return nil
	}
	return reports
}

// fillNetworkSubnets puts each report's ranges in the row of the network it
// belongs to, matching by name, full ID and the short ID a listing prints.
func fillNetworkSubnets(list []Resource, reports []networkInspectReport) {
	subnets := make(map[string]string, len(reports)*2)
	for _, report := range reports {
		text := report.subnetText()
		if report.Name != "" {
			subnets[report.Name] = text
		}
		if report.ID == "" {
			continue
		}
		subnets[report.ID] = text
		if len(report.ID) > networkShortIDLength {
			subnets[report.ID[:networkShortIDLength]] = text
		}
	}
	for index := range list {
		list[index].Cells[networkSubnetCell] = subnets[list[index].Key]
	}
}

// addVolumeUsers records which containers mount each volume using typed mount
// records from `docker inspect` filtered to `Type == "volume"`. This works
// identically on Docker and Podman and avoids misinterpreting bind-mount paths
// (including paths containing commas). Best-effort: listing still succeeds if
// container lookup fails.
func addVolumeUsers(ctx context.Context, runner Runner, volumes []Resource) {
	if len(volumes) == 0 {
		return
	}
	known := make(map[string]int, len(volumes))
	for i := range volumes {
		known[volumes[i].Key] = i
	}
	byVolume := make(map[string][]string)

	lines, usageErr := readVolumeMountsViaInspect(ctx, runner)

	seen := make(map[string]bool)
	for _, line := range lines {
		name, mounts, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		container := strings.TrimPrefix(strings.TrimSpace(name), "/")
		if container == "" || strings.TrimSpace(mounts) == "" {
			continue
		}
		clear(seen)
		for _, rawMount := range strings.Split(mounts, ",") {
			vol := strings.TrimSpace(rawMount)
			if vol == "" || seen[vol] {
				continue
			}
			if _, exists := known[vol]; !exists {
				continue
			}
			seen[vol] = true
			byVolume[vol] = append(byVolume[vol], container)
		}
	}

	for vol, containers := range byVolume {
		idx, ok := known[vol]
		if !ok || len(containers) == 0 {
			continue
		}
		sort.Strings(containers)
		containers = slices.Compact(containers)
		volumes[idx].InUse = true
		usedText := strings.Join(containers, ", ")
		if len(volumes[idx].Cells) > 3 {
			volumes[idx].Cells[3] = usedText
		} else {
			for len(volumes[idx].Cells) < 3 {
				volumes[idx].Cells = append(volumes[idx].Cells, "")
			}
			volumes[idx].Cells = append(volumes[idx].Cells, usedText)
		}
	}
	for i := range volumes {
		volumes[i].VolumeUsageError = usageErr
	}
}

const volumeInspectPrefix = "motty-vol:"
const volumeInspectFormat = `'` + volumeInspectPrefix + `{{.Name}}|{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}},{{end}}{{end}}'`

// Windows PowerShell 5.1 strips unescaped double quotes inside single-quoted
// native CLI arguments; Docker documents escaping them with a backslash.
const windowsVolumeInspectFormat = `'` + volumeInspectPrefix + `{{.Name}}|{{range .Mounts}}{{if eq .Type \"volume\"}}{{.Name}},{{end}}{{end}}'`

func volumeInspectFormatFor(runner Runner) string {
	if runnerSystem(runner) == "windows" {
		return windowsVolumeInspectFormat
	}
	return volumeInspectFormat
}

func readVolumeMountsViaInspect(ctx context.Context, runner Runner) ([]string, error) {
	idsOut, err := runner.RunCommand(ctx, "docker ps -a -q 2>&1", maxOutput)
	if err != nil {
		return nil, volumeLookupFailure(idsOut, err)
	}
	var ids []string
	for _, line := range strings.Fields(string(idsOut)) {
		if !containerIDPattern.MatchString(line) {
			return nil, ErrMalformed
		}
		ids = append(ids, line)
	}

	const chunkSize = 64
	var records []string
	var lookupErr error
	for start := 0; start < len(ids); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return records, err
		}
		batch := ids[start:min(start+chunkSize, len(ids))]
		found, err := inspectVolumeMounts(ctx, runner, batch)
		records = append(records, found...)
		if err == nil {
			continue
		}
		if len(batch) == 1 {
			lookupErr = err
			continue
		}
		// Keep valid records from the batch. Retry individually because a
		// container may have disappeared between the listing and inspection.
		for _, id := range batch {
			if err := ctx.Err(); err != nil {
				return records, err
			}
			found, err := inspectVolumeMounts(ctx, runner, []string{id})
			records = append(records, found...)
			if err != nil {
				lookupErr = err
			}
		}
	}
	return records, lookupErr
}

func inspectVolumeMounts(ctx context.Context, runner Runner, ids []string) ([]string, error) {
	cmd := "docker inspect --format " + volumeInspectFormatFor(runner) + " " + strings.Join(ids, " ") + " 2>&1"
	output, err := runner.RunCommand(ctx, cmd, maxOutput)
	var records []string
	seen := make(map[string]bool, len(ids))
	for _, raw := range strings.Split(string(output), "\n") {
		record, ok := strings.CutPrefix(strings.TrimSpace(raw), volumeInspectPrefix)
		if !ok {
			continue
		}
		name, mounts, ok := strings.Cut(record, "|")
		name = strings.TrimPrefix(name, "/")
		if !ok || !referencePattern.MatchString(name) || seen[name] {
			continue
		}
		// The template writes a trailing comma for every volume. A cut-off
		// record cannot establish that the container has no other mounts.
		if mounts != "" && !strings.HasSuffix(mounts, ",") {
			continue
		}
		seen[name] = true
		records = append(records, record)
	}
	if err != nil {
		return records, volumeLookupFailure(output, err)
	}
	if len(records) != len(ids) {
		return records, ErrMalformed
	}
	return records, nil
}

func volumeLookupFailure(output []byte, err error) error {
	for _, raw := range strings.Split(string(output), "\n") {
		line := strings.TrimSpace(raw)
		if line != "" && !strings.HasPrefix(line, volumeInspectPrefix) {
			return &Failure{Message: line, Err: err}
		}
	}
	return err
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
	return runtime.Command() + " pull " + reference, true
}

// SaveCommand is the command line that writes an image to a tar archive at path
// on the server, for the user to run in their own terminal: an archive can be
// gigabytes, and the user may want to watch or stop it. A leading ~/ is left for
// the shell to expand; path is otherwise quoted, and a path that could end the
// line early is refused.
func SaveCommand(runtime Runtime, reference, path string) (string, bool) {
	if runtime.IsCRI() || !ValidReference(reference) || !ValidSavePath(path) {
		return "", false
	}
	target := quoteContainerArgument(path)
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		target = "~/" + quoteContainerArgument(rest)
	}
	return runtime.Command() + " save -o " + target + " " + reference, true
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
	if err != nil && missingTemplateField(output, "ID") {
		// nerdctl's history row names the layer Snapshot instead of ID.
		output, err = runner.RunCommand(ctx, "docker history --no-trunc --format '{{.Snapshot}}|{{.CreatedSince}}|{{.Size}}|{{.CreatedBy}}' "+ref+" 2>&1", maxOutput)
	}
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
