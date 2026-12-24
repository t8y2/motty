package remotetools

import (
	"context"
	"path"
	"strings"
)

// DockerContext describes one configured Docker CLI context.
type DockerContext struct {
	Name        string
	Endpoint    string
	Description string
	Current     bool
}

// ValidContextName reports whether name is safe to pass as a Docker --context argument.
func ValidContextName(name string) bool {
	return validName(name)
}

const contextListCommand = "docker context ls --format '{{.Name}}|{{.Current}}|{{.DockerEndpoint}}|{{.Description}}' 2>&1"

// Contexts lists configured Docker CLI contexts on the remote host.
func Contexts(ctx context.Context, runner Runner) ([]DockerContext, error) {
	output, err := runner.RunCommand(ctx, contextListCommand, maxOutput)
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
	return ParseContexts(output), nil
}

// ParseContexts parses `docker context ls --format '{{.Name}}|{{.Current}}|{{.DockerEndpoint}}|{{.Description}}'` output.
func ParseContexts(output []byte) []DockerContext {
	var list []DockerContext
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) < 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if !validName(name) {
			continue
		}
		currentFlag := strings.TrimSpace(parts[1])
		current := strings.EqualFold(currentFlag, "true") || currentFlag == "*"
		endpoint := ""
		if len(parts) > 2 {
			endpoint = strings.TrimSpace(parts[2])
		}
		description := ""
		if len(parts) > 3 {
			description = strings.TrimSpace(parts[3])
		}
		list = append(list, DockerContext{
			Name:        name,
			Endpoint:    endpoint,
			Description: description,
			Current:     current,
		})
	}
	return list
}

type contextRunner struct {
	Runner
	contextName string
}

func (r *contextRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	return r.Runner.RunCommand(ctx, CommandWithContext(RuntimeDocker, command, r.contextName), limit)
}

// ForContext returns a Runner that targets contextName via `docker --context <name>`.
// When contextName is empty or invalid, runner is returned unchanged.
func ForContext(runner Runner, contextName string) Runner {
	if runner == nil || contextName == "" || !validName(contextName) {
		return runner
	}
	switch r := runner.(type) {
	case *systemRunner:
		if r.tool != "" && r.tool != "docker" {
			return runner
		}
		copyRunner := *r
		copyRunner.dockerContext = contextName
		return &copyRunner
	case *engineRunner:
		if r.runtime != RuntimeDocker {
			return runner
		}
		copyRunner := *r
		copyRunner.dockerContext = contextName
		return &copyRunner
	case *contextRunner:
		return &contextRunner{Runner: r.Runner, contextName: contextName}
	default:
		return &contextRunner{Runner: runner, contextName: contextName}
	}
}

// CommandWithContext injects `--context <name>` into a Docker CLI command line
// when targeting a specific Docker context. Non-Docker runtimes and `docker context`
// subcommands are returned unchanged.
func CommandWithContext(runtime Runtime, command, contextName string) string {
	if runtime != RuntimeDocker || contextName == "" || !validName(contextName) {
		return command
	}
	program, args, ok := strings.Cut(command, " ")
	if !ok || !validContainerProgram(program) || path.Base(program) != "docker" {
		return command
	}
	if strings.HasPrefix(args, "--context ") || strings.HasPrefix(args, "context ") {
		return command
	}
	return program + " --context " + contextName + " " + args
}
