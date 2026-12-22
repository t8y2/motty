package remotetools

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ValidContainerFileID reports whether id names a container in the form the
// file backend accepts. The value is passed as an argument to the engine, so
// only the hex ID the engine itself prints is allowed.
func ValidContainerFileID(id string) bool {
	return containerIDPattern.MatchString(id)
}

// ResolvedEngine reports how a runner produced by ResolveEngine reaches the
// engine: the program to execute, the runtime it is, and the docker context, if
// any. A runner that has not been resolved still names Docker on a POSIX
// system; ok is false when no POSIX engine command can be built (Windows).
func ResolvedEngine(runner Runner) (program string, runtime Runtime, dockerContext string, ok bool) {
	switch r := runner.(type) {
	case *engineRunner:
		if r.program == "" {
			return "", RuntimeDocker, r.dockerContext, false
		}
		return r.program, r.runtime, r.dockerContext, true
	case *contextRunner:
		program, runtime, _, ok := ResolvedEngine(r.Runner)
		if !ok {
			program, runtime = "docker", RuntimeDocker
		}
		return program, runtime, r.contextName, true
	case *systemRunner:
		if r.system == "windows" {
			return "", RuntimeDocker, r.dockerContext, false
		}
		return "docker", RuntimeDocker, r.dockerContext, true
	default:
		if runner == nil {
			return "", RuntimeDocker, "", false
		}
		return "docker", RuntimeDocker, "", true
	}
}

var containerProgramPattern = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

func validContainerProgram(program string) bool {
	if program == "" || strings.Contains(program, "..") || !containerProgramPattern.MatchString(program) {
		return false
	}
	base := program[strings.LastIndex(program, "/")+1:]
	switch base {
	case "docker", "podman", "nerdctl", "crictl":
		return true
	}
	return false
}

// ContainerExecCommand builds the host command that runs script under
// /bin/sh inside containerID, without attaching host stdin. The script itself
// is the only free-form part and is quoted as one argument, so the container ID
// and context name can never become shell syntax. A Kubernetes nerdctl runtime
// carries its namespace flag so the command reaches the same containers the
// list showed.
func ContainerExecCommand(runtime Runtime, program, dockerContext, containerID, script string) (string, error) {
	return containerExecCommand(runtime, program, dockerContext, containerID, script, false)
}

// ContainerExecCommandInput is ContainerExecCommand with the host stdin
// attached to the container process, for streaming data in.
func ContainerExecCommandInput(runtime Runtime, program, dockerContext, containerID, script string) (string, error) {
	return containerExecCommand(runtime, program, dockerContext, containerID, script, true)
}

func containerExecCommand(runtime Runtime, program, dockerContext, containerID, script string, input bool) (string, error) {
	if !ValidContainerFileID(containerID) {
		return "", fmt.Errorf("remotetools: %q is not a container id", containerID)
	}
	if !validContainerProgram(program) {
		return "", fmt.Errorf("remotetools: %q is not a container engine", program)
	}
	if dockerContext != "" && !validName(dockerContext) {
		return "", fmt.Errorf("remotetools: %q is not a container context", dockerContext)
	}
	if script == "" || strings.ContainsRune(script, 0) {
		return "", errors.New("remotetools: invalid container command")
	}
	var builder strings.Builder
	builder.WriteString(program)
	if dockerContext != "" {
		builder.WriteString(" --context ")
		builder.WriteString(dockerContext)
	}
	if runtime == RuntimeContainerdK8s {
		builder.WriteString(" --namespace k8s.io")
	}
	builder.WriteString(" exec")
	if input {
		builder.WriteString(" -i")
	}
	builder.WriteByte(' ')
	builder.WriteString(containerID)
	builder.WriteString(" /bin/sh -c ")
	builder.WriteString(quoteContainerArgument(script))
	builder.WriteString(" motty")
	return posixShellCommand(builder.String()), nil
}
