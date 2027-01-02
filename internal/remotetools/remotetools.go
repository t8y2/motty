// Package remotetools lists and acts on a server's processes and Docker or
// Podman containers over an authenticated connection. Every command is fixed text;
// what varies is a number or a validated container name, never free text, so
// nothing the server prints or the user types can become shell syntax.
package remotetools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Runner executes one bounded command and returns its standard output. A
// non-zero exit comes back as an error together with whatever was printed.
type Runner interface {
	RunCommand(ctx context.Context, command string, maxOutputBytes int) ([]byte, error)
}

// Errors callers act on; test with errors.Is.
var (
	// ErrUnsupported means the server's ps does not understand the options used.
	ErrUnsupported = errors.New("remotetools: this server's ps is not supported")
	// ErrNoContainerRuntime means the server has neither Docker, Podman,
	// nerdctl (containerd) nor crictl (containerd CRI or CRI-O).
	ErrNoContainerRuntime = errors.New("remotetools: neither docker, podman, nerdctl nor crictl is installed")
	// ErrEngineUnsupported means the engine has no API for the operation,
	// as CRI has no volume, network or Compose management.
	ErrEngineUnsupported = errors.New("remotetools: this container engine does not support the operation")
	// ErrContainerPermission means the engine is installed but its socket
	// refuses the login user, which a privileged run can get past.
	ErrContainerPermission = errors.New("remotetools: permission denied by the container engine")
	// ErrNoShell means none of the supported interactive shells could start.
	ErrNoShell = errors.New("remotetools: no supported shell inside this container")
	// ErrMalformed means the output was not what the command prints.
	ErrMalformed = errors.New("remotetools: unexpected output")
)

// Failure is a command the server refused, with what it said.
type Failure struct {
	Message string
	Err     error
}

func (failure *Failure) Error() string { return failure.Message }
func (failure *Failure) Unwrap() error { return failure.Err }

// Is lets errors.Is(err, ErrContainerPermission) recognize an engine that
// refused the login user's access to its socket, whichever command hit it.
func (failure *Failure) Is(target error) bool {
	return target == ErrContainerPermission && containerPermissionDenied(failure.Message)
}

const (
	maxOutput    = 1 << 20
	maxProcesses = 60
	maxCommand   = 240
	maxItems     = 200
)

// SortKey orders the process list.
type SortKey uint8

// The orders a process list may have.
const (
	SortCPU SortKey = iota
	SortMemory
)

// Process is one line of the process table.
type Process struct {
	PID           int
	ParentPID     int
	User          string
	State         string
	CPU           float64 // percent of one CPU
	Memory        float64 // percent of memory
	ResidentBytes uint64
	VirtualBytes  uint64
	Elapsed       string // running time as ps prints it
	Command       string
	// StartIdentity is empty when this reading cannot safely identify an
	// instance. Legacy listings deliberately remain read-only for guarded APIs.
	StartIdentity string
	// ContainerID and ContainerName identify the container owning this host
	// process when detected via cgroup matching; empty for host processes.
	ContainerID   string
	ContainerName string
	// ListeningPorts lists the observed local socket ports in numeric order.
	ListeningPorts string
}

// Signal is a signal that may be sent to a process.
type Signal uint8

// The signals offered.
const (
	Terminate Signal = iota
	Kill
	Hangup
)

func (signal Signal) name() string {
	switch signal {
	case Kill:
		return "KILL"
	case Hangup:
		return "HUP"
	}
	return "TERM"
}

// collectorMarker identifies the listing's own command line in the process
// table, wherever a shell wraps it.
const collectorMarker = "ps -e -o pid= -o user= -o pcpu="

func processCommand(key SortKey) string {
	column := "3"
	if key == SortMemory {
		column = "4"
	}
	// Older procps treats commas after pid= as part of its header, leaving only
	// the PID column. Separate -o options keep every column and suppress headers.
	return psTextLocale + collectorMarker + " -o pmem= -o etime= -o args= 2>&1 | LC_ALL=C sort -k" + column + "," + column + "nr | head -n " +
		strconv.Itoa(maxProcesses+8) + " | cut -c1-" + strconv.Itoa(maxCommand+60)
}

// ownPipeline reports whether a command line is the listing's own: the shell
// that runs it and the stages of its pipe would otherwise head the list.
// The locale setup is longer than the short listing's command limit, so the
// ps marker can be cut off; the locale loop variable is matched as well.
func ownPipeline(command string) bool {
	return strings.Contains(command, "_motty_ps_locale") ||
		strings.Contains(command, collectorMarker) ||
		strings.Contains(command, "ps -e -o pid= -o ppid= -o user= -o state=") ||
		strings.Contains(command, "/bin/ps -A -o pid= -o user= -o pcpu=") ||
		strings.Contains(command, "/bin/ps -A -o pid= -o ppid= -o user= -o state=") ||
		strings.HasPrefix(command, "sort -k") ||
		strings.HasPrefix(command, "head -n ") || strings.HasPrefix(command, "cut -c1-")
}

// Processes lists the busiest processes, most first.
func Processes(ctx context.Context, runner Runner, key SortKey) ([]Process, error) {
	if runnerSystem(runner) == "windows" {
		snapshot, err := readWindowsProcesses(ctx, runner, key)
		if len(snapshot.Processes) > maxProcesses {
			snapshot.Processes = snapshot.Processes[:maxProcesses]
		}
		return snapshot.Processes, err
	}
	output, err := runner.RunCommand(ctx, processCommand(key), maxOutput)
	if unsupportedPSOptions(output) {
		output, err = runner.RunCommand(ctx, legacyProcessCommand, maxOutput)
		if err != nil {
			if unsupportedPSOptions(output) {
				line, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
				return nil, &Failure{Message: line, Err: ErrUnsupported}
			}
			return nil, err
		}
		return parseLegacyProcesses(output, key)
	}
	if err != nil {
		if text := strings.TrimSpace(string(output)); text != "" {
			line, _, _ := strings.Cut(text, "\n")
			return nil, &Failure{Message: line, Err: err}
		}
		return nil, err
	}
	list, parseErr := ParseProcesses(output, key)
	if parseErr != nil {
		return nil, parseErr
	}
	return list, nil
}

// ParseProcesses reads the listing command's output.
func ParseProcesses(output []byte, key SortKey) ([]Process, error) {
	var list []Process
	var firstBad string
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" {
			continue
		}
		process, ok := parseProcess(line)
		if !ok {
			if firstBad == "" {
				firstBad = line
			}
			continue
		}
		if ownPipeline(process.Command) {
			continue
		}
		list = append(list, process)
	}
	if len(list) == 0 {
		if firstBad != "" {
			return nil, &Failure{Message: firstBad, Err: ErrUnsupported}
		}
		return nil, ErrMalformed
	}
	sort.SliceStable(list, func(a, b int) bool {
		if key == SortMemory {
			return list[a].Memory > list[b].Memory
		}
		return list[a].CPU > list[b].CPU
	})
	if len(list) > maxProcesses {
		list = list[:maxProcesses]
	}
	return list, nil
}

func parseProcess(line string) (Process, bool) {
	return parseProcessWithLimit(line, maxCommand)
}

func parseProcessWithLimit(line string, commandLimit int) (Process, bool) {
	rest := line
	var fields [5]string
	for index := range fields {
		rest = strings.TrimLeft(rest, " \t")
		end := strings.IndexAny(rest, " \t")
		if end < 0 {
			if index < len(fields)-1 || rest == "" {
				return Process{}, false
			}
			fields[index], rest = rest, ""
			continue
		}
		fields[index], rest = rest[:end], rest[end:]
	}
	pid, pidErr := strconv.Atoi(fields[0])
	cpu, cpuErr := strconv.ParseFloat(fields[2], 64)
	memory, memErr := strconv.ParseFloat(fields[3], 64)
	if pidErr != nil || cpuErr != nil || memErr != nil || pid <= 0 {
		return Process{}, false
	}
	command := strings.TrimSpace(rest)
	if len(command) > commandLimit {
		command = strings.ToValidUTF8(command[:commandLimit], "") + "…"
	}
	return Process{PID: pid, User: fields[1], CPU: cpu, Memory: memory, Elapsed: fields[4], Command: command}, true
}

// SendSignal signals a process. Process 1 and negative or zero numbers, which
// would reach a process group, are refused.
func SendSignal(ctx context.Context, runner Runner, pid int, signal Signal) error {
	if pid <= 1 {
		return fmt.Errorf("remotetools: refusing to signal process %d", pid)
	}
	return run(ctx, runner, "kill -"+signal.name()+" "+strconv.Itoa(pid)+" 2>&1")
}

func run(ctx context.Context, runner Runner, command string) error {
	output, err := runner.RunCommand(ctx, command, maxOutput)
	if err == nil {
		return nil
	}
	message := strings.TrimSpace(string(output))
	if message == "" {
		return err
	}
	if line, _, found := strings.Cut(message, "\n"); found {
		message = line
	}
	return &Failure{Message: message, Err: err}
}

// Container is one line of the container table.
type Container struct {
	ID             string
	Name           string
	Image          string
	State          string // running, exited, paused, ...
	Status         string // the human line: "Up 2 hours"
	Ports          string // published ports summary from docker ps
	Networks       string // the networks docker ps lists, "host" for the host network
	ComposeProject string // com.docker.compose.project label when present
	ComposeService string // com.docker.compose.service label when present
}

// Running reports whether the container is up.
func (container Container) Running() bool { return container.State == "running" }

// Paused reports whether the container is paused.
func (container Container) Paused() bool { return container.State == "paused" }

const containerCommand = "docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}|{{.Networks}}|{{json .Labels}}' 2>&1"
const portsContainerCommand = "docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}|{{json .Labels}}' 2>&1"
const basicContainerCommand = "docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}' 2>&1"
const legacyContainerCommand = "docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.Status}}' 2>&1"

// nerdctlContainerCommand reads the container list from nerdctl, which reaches
// containerd. Its listing has no State or Networks template fields, but knows
// the status, published ports, Compose labels and the network label nerdctl
// stores on the container.
const nerdctlContainerCommand = `docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.Status}}|{{.Ports}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.service"}}|{{.Label "nerdctl/networks"}}' 2>&1`

// Containers lists every container, running ones first.
func Containers(ctx context.Context, runner Runner) ([]Container, error) {
	if runtime, known := runnerRuntime(runner); known && runtime.usesNerdctl() {
		return nerdctlContainers(ctx, runner)
	}
	output, err := runner.RunCommand(ctx, containerCommand, maxOutput)
	withNetworks := err == nil
	if err != nil && missingTemplateField(output, "Networks") {
		output, err = runner.RunCommand(ctx, portsContainerCommand, maxOutput)
	}
	if err != nil && (missingTemplateField(output, "Ports") || missingTemplateField(output, "Labels") || strings.Contains(string(output), `function "json" not defined`)) {
		output, err = runner.RunCommand(ctx, basicContainerCommand, maxOutput)
	}
	if err != nil && strings.Contains(string(output), "<.State>") && strings.Contains(string(output), "can't evaluate field State") {
		output, err = runner.RunCommand(ctx, legacyContainerCommand, maxOutput)
		if err == nil {
			return parseLegacyContainers(output)
		}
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
	return parseContainers(output, withNetworks)
}

// nerdctlContainers reads nerdctl's listing. Its engine is containerd, whose
// CLI reports a container's status line instead of the separate State field
// Docker has, so the state is derived from the status. A version without the
// Label method still lists the four fields every nerdctl prints.
func nerdctlContainers(ctx context.Context, runner Runner) ([]Container, error) {
	output, err := runner.RunCommand(ctx, nerdctlContainerCommand, maxOutput)
	if err != nil && templateFieldError(output) {
		output, err = runner.RunCommand(ctx, legacyContainerCommand, maxOutput)
		if err == nil {
			return parseLegacyContainers(output)
		}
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
	return parseNerdctlContainers(output)
}

// nerdctlPodSandboxName reports whether nerdctl's k8s://namespace/pod name
// belongs to a Kubernetes pod sandbox. The sandbox is the infrastructure
// container for a pod, not one of its workloads, so it is left out of the list.
func nerdctlPodSandboxName(name string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(name), "k8s://")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

// parseNerdctlContainers reads the eight columns nerdctlContainerCommand
// prints. Docker's "{{.Networks}}" is a comma-separated list; nerdctl keeps the
// same names as a JSON array in its own label.
func parseNerdctlContainers(output []byte) ([]Container, error) {
	var list []Container
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 8)
		if len(parts) != 8 || !validName(parts[0]) {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		if nerdctlPodSandboxName(parts[1]) {
			continue
		}
		c := Container{
			ID:             parts[0],
			Name:           parts[1],
			Image:          parts[2],
			State:          stateFromStatus(parts[3]),
			Status:         parts[3],
			Ports:          strings.TrimSpace(parts[4]),
			ComposeProject: strings.TrimSpace(parts[5]),
			ComposeService: strings.TrimSpace(parts[6]),
			Networks:       nerdctlNetworkNames(parts[7]),
		}
		list = append(list, c)
		if len(list) == maxItems {
			break
		}
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].Running() && !list[b].Running() })
	return list, nil
}

// nerdctlNetworkNames reads the JSON string array nerdctl stores in the
// nerdctl/networks label as docker ps' comma-separated network names.
func nerdctlNetworkNames(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	var names []string
	if err := json.Unmarshal([]byte(label), &names); err != nil {
		return ""
	}
	clean := names[:0]
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			clean = append(clean, name)
		}
	}
	return strings.Join(clean, ", ")
}

func stateFromStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	switch {
	case strings.HasPrefix(status, "up"):
		if strings.Contains(status, "(paused)") {
			return "paused"
		}
		return "running"
	case strings.HasPrefix(status, "exited"):
		return "exited"
	case strings.HasPrefix(status, "created"):
		return "created"
	case strings.HasPrefix(status, "restarting"):
		return "restarting"
	case strings.HasPrefix(status, "dead"):
		return "dead"
	case strings.HasPrefix(status, "removing"):
		return "removing"
	default:
		return "unknown"
	}
}

func parseLegacyContainers(output []byte) ([]Container, error) {
	var list []Container
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 || !validName(parts[0]) {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		if nerdctlPodSandboxName(parts[1]) {
			continue
		}
		list = append(list, Container{ID: parts[0], Name: parts[1], Image: parts[2], State: stateFromStatus(parts[3]), Status: parts[3]})
		if len(list) == maxItems {
			break
		}
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].Running() && !list[b].Running() })
	return list, nil
}

// ParseContainers reads the listing command's output, accepting both the
// extended seven-column format (with ports and JSON or raw labels) and the
// five-column format used by older engines and existing fixtures.
func ParseContainers(output []byte) ([]Container, error) {
	return parseContainers(output, false)
}

// parseContainers reads the listing; withNetworks says the output is the
// eight-column format, whose networks sit between the ports and the labels.
// The command that ran decides it, not the line: labels may hold a '|'. A
// line of seven columns still reads as the format without networks.
func parseContainers(output []byte, withNetworks bool) ([]Container, error) {
	columns := 7
	if withNetworks {
		columns = 8
	}
	var list []Container
	lastExtended := false
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", columns)
		if len(parts) != columns && len(parts) != 7 && len(parts) != 5 {
			// Guard against engines/fixtures that emit raw multiline label
			// values (such as OCI image descriptions with embedded newlines).
			if lastExtended && len(list) > 0 {
				if project, service := parseComposeLabels(line); project != "" || service != "" {
					if list[len(list)-1].ComposeProject == "" && project != "" {
						list[len(list)-1].ComposeProject = project
					}
					if list[len(list)-1].ComposeService == "" && service != "" {
						list[len(list)-1].ComposeService = service
					}
				}
				continue
			}
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		if !validName(parts[0]) {
			if lastExtended && len(list) > 0 {
				if project, service := parseComposeLabels(line); project != "" || service != "" {
					if list[len(list)-1].ComposeProject == "" && project != "" {
						list[len(list)-1].ComposeProject = project
					}
					if list[len(list)-1].ComposeService == "" && service != "" {
						list[len(list)-1].ComposeService = service
					}
				}
				continue
			}
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		c := Container{ID: parts[0], Name: parts[1], Image: parts[2], State: parts[3], Status: parts[4]}
		if len(parts) >= 7 {
			c.Ports = strings.TrimSpace(parts[5])
			if len(parts) == 8 {
				c.Networks = strings.TrimSpace(parts[6])
			}
			c.ComposeProject, c.ComposeService = parseComposeLabels(parts[len(parts)-1])
			lastExtended = true
		} else {
			lastExtended = false
		}
		list = append(list, c)
		if len(list) == maxItems {
			break
		}
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].Running() && !list[b].Running() })
	return list, nil
}

// parseComposeLabels extracts standard Docker Compose project and service
// labels from docker ps's {{json .Labels}} (JSON string on Docker, JSON object
// on Podman) or raw comma-separated {{.Labels}} field.
func parseComposeLabels(labels string) (project, service string) {
	labels = strings.TrimSpace(labels)
	if labels == "" || labels == "null" {
		return "", ""
	}
	if strings.HasPrefix(labels, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(labels), &m); err == nil {
			return strings.TrimSpace(m["com.docker.compose.project"]), strings.TrimSpace(m["com.docker.compose.service"])
		}
	}
	if strings.HasPrefix(labels, `"`) {
		var unquoted string
		if err := json.Unmarshal([]byte(labels), &unquoted); err == nil {
			labels = unquoted
		}
	}
	for _, entry := range strings.Split(labels, ",") {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "com.docker.compose.project":
			project = strings.TrimSpace(value)
		case "com.docker.compose.service":
			service = strings.TrimSpace(value)
		}
	}
	return project, service
}

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

func validName(value string) bool { return namePattern.MatchString(value) }

// Action is something done to a container.
type Action uint8

// The actions offered.
const (
	Start Action = iota
	Stop
	Restart
	Remove
	Pause
	Unpause
	ForceRemove
)

func (action Action) verb() string {
	switch action {
	case Stop:
		return "stop"
	case Restart:
		return "restart"
	case Remove:
		return "rm"
	case Pause:
		return "pause"
	case Unpause:
		return "unpause"
	case ForceRemove:
		return "rm -f"
	}
	return "start"
}

// Do runs an action on one container, named by ID.
func Do(ctx context.Context, runner Runner, action Action, id string) error {
	if !validName(id) {
		return fmt.Errorf("remotetools: %q is not a container id", id)
	}
	return run(ctx, runner, "docker "+action.verb()+" "+id+" 2>&1")
}

// RenameContainer renames one container. Both id and newName are validated
// against the restricted Docker object name alphabet.
func RenameContainer(ctx context.Context, runner Runner, id, newName string) error {
	if !validName(id) {
		return fmt.Errorf("remotetools: %q is not a container id", id)
	}
	if !validName(newName) {
		return fmt.Errorf("remotetools: %q is not a container name", newName)
	}
	return run(ctx, runner, "docker rename "+id+" "+newName+" 2>&1")
}

// LogsCommand is the command line that follows a container's log, for the user
// to run in their own terminal.
func LogsCommand(runtime Runtime, id string) (string, bool) {
	if !validName(id) {
		return "", false
	}
	return runtime.Command() + " logs -f --tail 200 " + id, true
}

// resolveContainerID validates id and expands a short container ID to its full
// 64-character hex identifier so subsequent exec commands target one container.
func resolveContainerID(ctx context.Context, runner Runner, id string) (string, error) {
	if !containerIDPattern.MatchString(id) {
		return "", fmt.Errorf("remotetools: %q is not a container id", id)
	}
	if len(id) == 64 {
		return id, nil
	}
	output, err := runner.RunCommand(ctx, "docker inspect --format '{{.Id}}' "+id+" 2>&1", maxOutput)
	if err != nil {
		message, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
		if message != "" {
			return "", &Failure{Message: message, Err: err}
		}
		return "", err
	}
	id = strings.TrimSpace(string(output))
	if len(id) != 64 || !containerIDPattern.MatchString(id) {
		return "", ErrMalformed
	}
	return id, nil
}

func missingShellMessage(shell string, output []byte) bool {
	message := strings.ToLower(string(output))
	if strings.Contains(message, "exec: \""+shell+"\"") &&
		(strings.Contains(message, "executable file not found") || strings.Contains(message, "no such file or directory")) {
		return true
	}
	// crun names the missing executable separately from the OS error.
	return strings.Contains(message, "executable file `"+shell+"` not found in $path: no such file or directory")
}

// containerLocaleProbeScript checks both that a shell exists inside the
// container and whether a UTF-8 locale is already active. When the container
// defaults to C/POSIX (as most official Debian/Ubuntu/Redis images do), it
// selects an installed UTF-8 locale (preferring C.UTF-8/C.utf8, then
// en_US.UTF-8/en_US.utf8, or C.UTF-8 on minimal musl/Alpine images without the
// locale binary). The script intentionally contains no double quotes, single
// quotes, or backslashes so it survives PowerShell 5.1 native argument passing
// on Windows hosts without splitting or quote stripping.
const containerLocaleProbeScript = `l=${LC_ALL:-${LC_CTYPE:-$LANG}}; ` +
	`case $l in *[Uu][Tt][Ff]*8*) exit 0;; esac; ` +
	`if command -v locale >/dev/null 2>&1; then ` +
	`f=; for l in $(locale -a 2>/dev/null); do ` +
	`case $l in C.UTF-8|C.utf8) echo $l; exit 0;; en_US.UTF-8|en_US.utf8) f=$l;; *[Uu][Tt][Ff]*8*) case x$f in x) f=$l;; esac;; esac; ` +
	`done; case x$f in x?*) echo $f;; esac; ` +
	`else echo C.UTF-8; fi`

const maxProbedLocaleLength = 64

// validUTF8LocaleToken strictly validates a probed locale identifier, allowing
// only safe locale token characters and requiring utf-8/utf8 so untrusted
// container output can never inject host shell arguments.
func validUTF8LocaleToken(token string) bool {
	if token == "" || len(token) > maxProbedLocaleLength {
		return false
	}
	lower := strings.ToLower(token)
	if !strings.Contains(lower, "utf-8") && !strings.Contains(lower, "utf8") {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' && c != '@' {
			return false
		}
	}
	return true
}

func parseProbedUTF8Locale(output []byte) string {
	for _, line := range strings.Split(string(output), "\n") {
		token := strings.TrimSpace(line)
		if validUTF8LocaleToken(token) {
			return token
		}
	}
	return ""
}

// resolvedEngineProgram returns the resolved non-Windows engine executable
// carried by runner (such as /usr/local/bin/docker), ignoring unresolved runners.
func resolvedEngineProgram(runner Runner) (string, bool) {
	switch r := runner.(type) {
	case *engineRunner:
		if r.system == "windows" || r.program == "" {
			return "", false
		}
		return r.program, true
	case *contextRunner:
		return resolvedEngineProgram(r.Runner)
	default:
		return "", false
	}
}

func engineCommandForRunner(runner Runner, runtime Runtime) string {
	if program, ok := resolvedEngineProgram(runner); ok && validContainerProgram(program) {
		if runtime == RuntimeContainerdK8s && path.Base(program) == "nerdctl" {
			return program + " --namespace k8s.io"
		}
		return program
	}
	return runtime.Command()
}

// engineArgvForRunner returns the executable and leading flags needed to invoke
// runner's container engine directly without a host shell. Unlike
// engineCommandForRunner, it preserves resolved absolute Windows paths (which
// may contain spaces or live outside PATH) and any active Docker context.
func engineArgvForRunner(runner Runner, runtime Runtime) []string {
	if program, _, dockerContext, ok := ResolvedEngine(runner); ok && program != "" {
		argv := []string{program}
		if runtime == RuntimeContainerdK8s && path.Base(strings.ReplaceAll(program, "\\", "/")) == "nerdctl" {
			argv = append(argv, "--namespace", "k8s.io")
		}
		if runtime == RuntimeDocker && dockerContext != "" && validName(dockerContext) {
			argv = append(argv, "--context", dockerContext)
		}
		return argv
	}
	argv := strings.Fields(runtime.Command())
	if runtime == RuntimeDocker {
		if _, _, dockerContext, _ := ResolvedEngine(runner); dockerContext != "" && validName(dockerContext) {
			argv = append(argv, "--context", dockerContext)
		}
	}
	return argv
}

func containerShellExecArgs(engineArgv []string, runtime Runtime, id, shell, utf8Locale string) []string {
	args := make([]string, 0, len(engineArgv)+12)
	args = append(args, engineArgv...)
	args = append(args, "exec", "-it")
	if runtime.IsCRI() {
		args = append(args, id)
		if utf8Locale != "" {
			args = append(args, "env", "LANG="+utf8Locale, "LC_CTYPE="+utf8Locale, "LC_ALL=")
		}
	} else {
		if utf8Locale != "" {
			args = append(args, "-e", "LANG="+utf8Locale, "-e", "LC_CTYPE="+utf8Locale, "-e", "LC_ALL=")
		}
		args = append(args, id)
	}
	args = append(args, shell, "-c", "stty iutf8 2>/dev/null; exec "+shell)
	return args
}

// containerShellExecCommand builds the interactive container exec command:
//  1. When the container lacks a UTF-8 locale, passes -e LANG=<loc> -e LC_CTYPE=<loc>
//     -e LC_ALL= so a container's LC_ALL=C or LC_CTYPE=C cannot override LANG.
//  2. Enables IUTF8 on the container's own newly allocated PTY via stty (ignoring
//     errors if stty is absent) before exec'ing the target shell, because docker
//     exec allocates an inner PTY that does not inherit IUTF8 from the outer sshd PTY.
func containerShellExecCommand(runtime Runtime, id, shell, utf8Locale string) string {
	return containerShellExecCommandWith(runtime.Command(), runtime, id, shell, utf8Locale)
}

func containerShellExecCommandWith(engineCommand string, runtime Runtime, id, shell, utf8Locale string) string {
	var b strings.Builder
	b.WriteString(engineCommand)
	b.WriteString(" exec -it ")
	if runtime.IsCRI() {
		b.WriteString(id)
		b.WriteByte(' ')
		// CRI's ExecRequest has no environment field; set the locale through
		// env inside the container instead of Docker's -e flags.
		if utf8Locale != "" {
			b.WriteString("env LANG=")
			b.WriteString(utf8Locale)
			b.WriteString(" LC_CTYPE=")
			b.WriteString(utf8Locale)
			b.WriteString(" LC_ALL= ")
		}
	} else {
		if utf8Locale != "" {
			b.WriteString("-e LANG=")
			b.WriteString(utf8Locale)
			b.WriteString(" -e LC_CTYPE=")
			b.WriteString(utf8Locale)
			b.WriteString(" -e LC_ALL= ")
		}
		b.WriteString(id)
		b.WriteByte(' ')
	}
	b.WriteString(shell)
	b.WriteString(" -c 'stty iutf8 2>/dev/null; exec ")
	b.WriteString(shell)
	b.WriteByte('\'')
	return b.String()
}

func probeContainerShell(ctx context.Context, runner Runner, runtime Runtime, id string, shells []string) (string, []string, error) {
	id, err := resolveContainerID(ctx, runner, id)
	if err != nil {
		return "", nil, err
	}
	engineCommand := engineCommandForRunner(runner, runtime)
	engineArgv := engineArgvForRunner(runner, runtime)
	for _, shell := range shells {
		output, err := runner.RunCommand(ctx, "docker exec "+id+" "+shell+" -c '"+containerLocaleProbeScript+"' 2>&1", maxOutput)
		if err == nil {
			locale := parseProbedUTF8Locale(output)
			return containerShellExecCommandWith(engineCommand, runtime, id, shell, locale),
				containerShellExecArgs(engineArgv, runtime, id, shell, locale),
				nil
		}
		if missingShellMessage(shell, output) {
			continue
		}
		if line, _, found := strings.Cut(strings.TrimSpace(string(output)), "\n"); found {
			return "", nil, &Failure{Message: line, Err: err}
		} else if line != "" {
			return "", nil, &Failure{Message: line, Err: err}
		}
		return "", nil, err
	}
	return "", nil, ErrNoShell
}

// ShellCommand probes a fixed set of shells before opening a PTY, preferring
// bash for full line editing and falling back to sh and ash. A shell's later
// exit status belongs to the user and never triggers another candidate.
func ShellCommand(ctx context.Context, runner Runner, runtime Runtime, id string) (string, error) {
	cmd, _, err := ShellCommandArgv(ctx, runner, runtime, id)
	return cmd, err
}

// ShellCommandArgv is like ShellCommand and also returns the direct executable
// and argument vector for launching without a host shell.
func ShellCommandArgv(ctx context.Context, runner Runner, runtime Runtime, id string) (string, []string, error) {
	return probeContainerShell(ctx, runner, runtime, id, []string{"bash", "sh", "ash"})
}

// ShellCommandPrefer tries preferred first and falls back to the standard
// container shells (bash, sh, ash) if preferred is not installed.
func ShellCommandPrefer(ctx context.Context, runner Runner, runtime Runtime, id, preferred string) (string, error) {
	cmd, _, err := ShellCommandPreferArgv(ctx, runner, runtime, id, preferred)
	return cmd, err
}

// ShellCommandPreferArgv is like ShellCommandPrefer and also returns the direct
// executable and argument vector.
func ShellCommandPreferArgv(ctx context.Context, runner Runner, runtime Runtime, id, preferred string) (string, []string, error) {
	preferred = strings.TrimSpace(preferred)
	if preferred == "" {
		return ShellCommandArgv(ctx, runner, runtime, id)
	}
	if !validPlainShellToken(preferred) {
		return "", nil, fmt.Errorf("remotetools: %q is not a valid shell name", preferred)
	}
	candidates := make([]string, 0, 4)
	candidates = append(candidates, preferred)
	for _, fallback := range [...]string{"bash", "sh", "ash"} {
		if fallback != preferred {
			candidates = append(candidates, fallback)
		}
	}
	return probeContainerShell(ctx, runner, runtime, id, candidates)
}

// ShellCommandWith probes a specific shell inside the container before opening
// a PTY, returning ErrNoShell if that shell is not installed.
func ShellCommandWith(ctx context.Context, runner Runner, runtime Runtime, id, shell string) (string, error) {
	cmd, _, err := ShellCommandWithArgv(ctx, runner, runtime, id, shell)
	return cmd, err
}

// ShellCommandWithArgv is like ShellCommandWith and also returns the direct
// executable and argument vector.
func ShellCommandWithArgv(ctx context.Context, runner Runner, runtime Runtime, id, shell string) (string, []string, error) {
	shell = strings.TrimSpace(shell)
	if shell == "" || !validPlainShellToken(shell) {
		return "", nil, fmt.Errorf("remotetools: %q is not a valid shell name", shell)
	}
	return probeContainerShell(ctx, runner, runtime, id, []string{shell})
}

const maxCustomShellCommand = 1024

// ParseCustomShellCommand splits a single-line container exec command into
// argv tokens using POSIX quoting rules (single quotes, double quotes, and
// backslash escapes). It returns false for empty commands, control characters,
// or unbalanced quotes.
func ParseCustomShellCommand(command string) ([]string, bool) {
	command = strings.TrimSpace(command)
	if command == "" || len(command) > maxCustomShellCommand {
		return nil, false
	}
	for i := 0; i < len(command); i++ {
		b := command[i]
		if b < 0x20 && b != '\t' || b == 0x7f {
			return nil, false
		}
	}
	var args []string
	var current strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			} else {
				current.WriteByte(c)
			}
		case inDouble:
			if c == '"' {
				inDouble = false
			} else if c == '\\' && i+1 < len(command) {
				next := command[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					current.WriteByte(next)
					i++
				} else {
					current.WriteByte(c)
				}
			} else {
				current.WriteByte(c)
			}
		default:
			switch c {
			case ' ', '\t':
				if inToken {
					args = append(args, current.String())
					current.Reset()
					inToken = false
				}
			case '\'':
				inSingle = true
				inToken = true
			case '"':
				inDouble = true
				inToken = true
			case '\\':
				if i+1 >= len(command) {
					return nil, false
				}
				i++
				current.WriteByte(command[i])
				inToken = true
			default:
				current.WriteByte(c)
				inToken = true
			}
		}
	}
	if inSingle || inDouble {
		return nil, false
	}
	if inToken {
		args = append(args, current.String())
	}
	if len(args) == 0 || args[0] == "" {
		return nil, false
	}
	return args, true
}

func validPlainShellToken(token string) bool {
	if token == "" {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '/' && c != ':' && c != '@' && c != '+' && c != '=' && c != '-' {
			return false
		}
	}
	return true
}

func formatShellArg(arg string) string {
	if validPlainShellToken(arg) {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// CustomShellCommand builds an interactive container exec command line for a
// user-specified command. Each parsed argument is safely quoted so host shell
// metacharacters cannot execute outside the container.
func CustomShellCommand(ctx context.Context, runner Runner, runtime Runtime, id, command string) (string, error) {
	cmd, _, err := CustomShellCommandArgv(ctx, runner, runtime, id, command)
	return cmd, err
}

// CustomShellCommandArgv is like CustomShellCommand and also returns the direct
// executable and unquoted argument vector for launching without a host shell.
func CustomShellCommandArgv(ctx context.Context, runner Runner, runtime Runtime, id, command string) (string, []string, error) {
	args, ok := ParseCustomShellCommand(command)
	if !ok {
		return "", nil, fmt.Errorf("remotetools: invalid container command")
	}
	id, err := resolveContainerID(ctx, runner, id)
	if err != nil {
		return "", nil, err
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = formatShellArg(arg)
	}
	engineArgv := engineArgvForRunner(runner, runtime)
	argv := make([]string, 0, len(engineArgv)+3+len(args))
	argv = append(argv, engineArgv...)
	argv = append(argv, "exec", "-it", id)
	argv = append(argv, args...)
	return engineCommandForRunner(runner, runtime) + " exec -it " + id + " " + strings.Join(quoted, " "), argv, nil
}
