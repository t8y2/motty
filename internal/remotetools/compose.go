package remotetools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ErrNoCompose means the container engine is there but has no compose plugin or provider.
var ErrNoCompose = fmt.Errorf("remotetools: docker compose is not installed")
var ErrComposeListUnsupported = fmt.Errorf("remotetools: this docker compose cannot list projects as JSON")

// ComposeProject is one project `docker compose ls` reports.
type ComposeProject struct {
	Name        string
	Status      string // as compose prints it: "running(2), exited(1)"
	ConfigFiles string // comma separated paths
}

const composeListCommand = "docker compose ls -a --format json 2>&1"

// Compose lists every compose project, including stopped ones.
func Compose(ctx context.Context, runner Runner) ([]ComposeProject, error) {
	output, err := runner.RunCommand(ctx, composeListCommand, maxOutput)
	if err != nil {
		text := strings.TrimSpace(string(output))
		if strings.Contains(text, "'compose' is not a docker command") ||
			strings.Contains(text, "unknown command \"compose\"") ||
			strings.Contains(text, "looking up compose provider failed") {
			return nil, ErrNoCompose
		}
		if strings.Contains(text, "unknown shorthand flag") || strings.Contains(text, "unknown flag: --format") ||
			strings.Contains(text, "unknown command \"ls\"") {
			return nil, ErrComposeListUnsupported
		}
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		if text == "" {
			return nil, err
		}
		line, _, _ := strings.Cut(text, "\n")
		return nil, &Failure{Message: line, Err: err}
	}
	return ParseCompose(output)
}

// ParseCompose reads the JSON array the listing prints.
func ParseCompose(output []byte) ([]ComposeProject, error) {
	text := strings.TrimSpace(string(output))
	if text == "" {
		return nil, nil
	}
	if text == "null" {
		return nil, &Failure{Message: text, Err: ErrMalformed}
	}
	var raw []struct {
		Name        string `json:"Name"`
		Status      string `json:"Status"`
		ConfigFiles string `json:"ConfigFiles"`
	}
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		line, _, _ := strings.Cut(text, "\n")
		return nil, &Failure{Message: line, Err: ErrMalformed}
	}
	list := make([]ComposeProject, 0, len(raw))
	for _, project := range raw {
		list = append(list, ComposeProject{Name: project.Name, Status: project.Status, ConfigFiles: project.ConfigFiles})
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].Name < list[b].Name })
	if len(list) > maxItems {
		list = list[:maxItems]
	}
	return list, nil
}

// Compose normalizes project names to this alphabet.
var projectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ComposeAction is something done to a compose project.
type ComposeAction uint8

// The actions offered.
const (
	ComposeStart ComposeAction = iota
	ComposeStop
	ComposeRestart
	ComposeDown
)

func (action ComposeAction) verb() string {
	switch action {
	case ComposeStop:
		return "stop"
	case ComposeRestart:
		return "restart"
	case ComposeDown:
		return "down"
	}
	return "start"
}

// DoCompose runs an action on one project, named by its project name.
func DoCompose(ctx context.Context, runner Runner, action ComposeAction, name string) error {
	if !projectPattern.MatchString(name) {
		return fmt.Errorf("remotetools: %q is not a compose project name", name)
	}
	return run(ctx, runner, "docker compose -p "+name+" "+action.verb()+" 2>&1")
}

// ComposeGroup associates a Compose project with the containers belonging to
// it (matched by com.docker.compose.project). Synthetic is true when the
// project was inferred from container labels because `docker compose ls` was
// unavailable or omitted it.
type ComposeGroup struct {
	Project    ComposeProject
	Containers []Container
	Synthetic  bool
}

// BuildComposeGroups merges `docker compose ls` projects with containers
// carrying `com.docker.compose.project` labels so the UI can render a tree.
func BuildComposeGroups(projects []ComposeProject, containers []Container) []ComposeGroup {
	byProject := make(map[string][]Container)
	for _, c := range containers {
		if c.ComposeProject != "" {
			byProject[c.ComposeProject] = append(byProject[c.ComposeProject], c)
		}
	}
	seen := make(map[string]bool, len(projects))
	groups := make([]ComposeGroup, 0, len(projects)+len(byProject))
	for _, project := range projects {
		seen[project.Name] = true
		members := byProject[project.Name]
		sortComposeMembers(members)
		groups = append(groups, ComposeGroup{
			Project:    project,
			Containers: members,
		})
	}
	var extraNames []string
	for name := range byProject {
		if !seen[name] {
			extraNames = append(extraNames, name)
		}
	}
	sort.Strings(extraNames)
	for _, name := range extraNames {
		members := byProject[name]
		sortComposeMembers(members)
		running := 0
		for _, m := range members {
			if m.Running() {
				running++
			}
		}
		status := fmt.Sprintf("running(%d)", running)
		if exited := len(members) - running; exited > 0 {
			if running > 0 {
				status = fmt.Sprintf("running(%d), exited(%d)", running, exited)
			} else {
				status = fmt.Sprintf("exited(%d)", exited)
			}
		}
		groups = append(groups, ComposeGroup{
			Project:    ComposeProject{Name: name, Status: status},
			Containers: members,
			Synthetic:  true,
		})
	}
	return groups
}

func sortComposeMembers(members []Container) {
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].Running() != members[j].Running() {
			return members[i].Running()
		}
		a := members[i].ComposeService
		if a == "" {
			a = members[i].Name
		}
		b := members[j].ComposeService
		if b == "" {
			b = members[j].Name
		}
		if a != b {
			return a < b
		}
		return members[i].Name < members[j].Name
	})
}

const maxComposeFileBytes = 256 << 10

// ReadComposeFile reads a Compose YAML file listed in ConfigFiles (bounded to
// 256 KiB) for read-only inspection. Paths with control characters are refused.
func ReadComposeFile(ctx context.Context, runner Runner, filePath string) (string, bool, error) {
	filePath = strings.TrimSpace(filePath)
	if !ValidSavePath(filePath) {
		return "", false, fmt.Errorf("remotetools: invalid compose file path")
	}
	var command string
	if runnerSystem(runner) == "windows" {
		escaped := escapePowerShellSingleQuoted(filePath)
		command = encodePowerShell(`$p='` + escaped + `'; if (!(Test-Path -LiteralPath $p -PathType Leaf)) { [Console]::Error.WriteLine('file not found'); exit 1 }; $raw=[System.IO.File]::ReadAllText($p); if ($raw.Length -gt 262145) { $raw=$raw.Substring(0,262145) }; [Console]::Write($raw)`)
	} else {
		// Use '"'"' rather than '\'' so wrapping the whole command in
		// exec /bin/sh -c '...' never creates a '\'' sequence inside single
		// quotes, which fish treats as an escaped closing quote.
		// A backslash before a quote is an escape under fish's single quotes
		// and would unbalance the wrapped command, so refuse it outright.
		if strings.Contains(filePath, `\`) {
			return "", false, fmt.Errorf("remotetools: invalid compose file path")
		}
		quotedPath := "'" + strings.ReplaceAll(filePath, "'", `'"'"'`) + "'"
		command = "LC_ALL=C head -c " + strconv.Itoa(maxComposeFileBytes+1) + " -- " + quotedPath + " 2>&1"
	}
	output, err := runner.RunCommand(ctx, command, maxComposeFileBytes+2048)
	if err != nil {
		text := strings.TrimSpace(string(output))
		if text != "" {
			line, _, _ := strings.Cut(text, "\n")
			return "", false, &Failure{Message: line, Err: err}
		}
		return "", false, err
	}
	truncated := len(output) > maxComposeFileBytes
	if truncated {
		output = output[:maxComposeFileBytes]
	}
	return strings.ToValidUTF8(string(output), ""), truncated, nil
}

// Niceness limits, as nice(1) defines them.
const (
	MinNice = -20
	MaxNice = 19
)

// Renice sets a process's niceness to nice. Lowering it below the current value
// needs root; the server's refusal comes back as the error. The command is
// "renice N -p PID" without -n: that form is an absolute value on Linux and on
// BSD and macOS alike, while -n means an absolute value on Linux but an
// increment on the BSDs.
func Renice(ctx context.Context, runner Runner, pid, nice int) error {
	if pid <= 1 {
		return fmt.Errorf("remotetools: refusing to renice process %d", pid)
	}
	if nice < MinNice || nice > MaxNice {
		return fmt.Errorf("remotetools: niceness %d is out of range", nice)
	}
	return run(ctx, runner, "renice "+strconv.Itoa(nice)+" -p "+strconv.Itoa(pid)+" 2>&1")
}

// escapePowerShellSingleQuoted doubles every character PowerShell accepts as a
// single quote inside a single-quoted string. Besides ASCII ' that includes
// the typographic quotes U+2018, U+2019, U+201A and U+201B.
func escapePowerShellSingleQuoted(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}
