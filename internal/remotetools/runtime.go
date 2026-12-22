package remotetools

import (
	"context"
	"strings"
)

// Runtime is the container engine CLI a server provides. Docker, Podman and
// nerdctl accept the same verbs and templates for everything this package
// runs, so commands are written once with the "docker" verb and the runner
// substitutes the engine the server has. containerd is reached through
// nerdctl, or through crictl when Kubernetes stores its containers in the
// k8s.io namespace; CRI-O is reached through crictl, whose CRI API is adapted
// to the same command protocol in crio.go.
type Runtime uint8

// The engines, in the order a server is probed: Docker comes first when
// several are installed and reach an engine.
const (
	RuntimeDocker Runtime = iota
	RuntimePodman
	RuntimeContainerd
	RuntimeCRIO
	// RuntimeContainerdK8s is nerdctl against the namespace Kubernetes
	// containers live in, so its operations carry --namespace k8s.io.
	RuntimeContainerdK8s
	// RuntimeContainerdCRI is containerd's CRI plugin reached through crictl.
	RuntimeContainerdCRI
)

// CLI is the program name the user types in a terminal.
func (runtime Runtime) CLI() string {
	switch runtime {
	case RuntimePodman:
		return "podman"
	case RuntimeContainerd, RuntimeContainerdK8s:
		return "nerdctl"
	case RuntimeCRIO, RuntimeContainerdCRI:
		return "crictl"
	}
	return "docker"
}

// Command is the engine prefix a terminal command starts with, including the
// global arguments the runtime needs. A Kubernetes nerdctl runner must target
// the k8s.io namespace explicitly, or it would read the empty default one.
func (runtime Runtime) Command() string {
	if runtime == RuntimeContainerdK8s {
		return runtime.CLI() + " --namespace k8s.io"
	}
	return runtime.CLI()
}

// IsCRI reports whether the runtime is reached through crictl's CRI API, which
// has no Compose, volume or network management.
func (runtime Runtime) IsCRI() bool {
	return runtime == RuntimeCRIO || runtime == RuntimeContainerdCRI
}

// usesNerdctl reports whether the runtime lists containers through nerdctl,
// whose template fields differ from Docker's.
func (runtime Runtime) usesNerdctl() bool {
	return runtime == RuntimeContainerd || runtime == RuntimeContainerdK8s
}

// DisplayName is the engine's name for labels that do not spell a command.
func (runtime Runtime) DisplayName() string {
	switch runtime {
	case RuntimePodman:
		return "Podman"
	case RuntimeContainerd, RuntimeContainerdK8s, RuntimeContainerdCRI:
		return "containerd"
	case RuntimeCRIO:
		return "CRI-O"
	}
	return "Docker"
}

// runtimeProbeCommand is the fixed command the system runner answers with the
// name of the engine it would run, or the missing marker.
const runtimeProbeCommand = "motty-container-runtime"

// DetectRuntime reports which engine the server runs commands with. A runner
// that does not know the server's system has only the portable Docker command,
// so it answers Docker.
func DetectRuntime(ctx context.Context, runner Runner) (Runtime, error) {
	system, ok := systemOf(runner)
	if !ok {
		return RuntimeDocker, nil
	}
	output, err := runner.RunCommand(ctx, runtimeProbeCommand, 256)
	text := strings.TrimSpace(string(output))
	if err == nil {
		if _, runtime, ok := resolveEngineProgram(system.system, text); ok {
			return runtime, nil
		}
	}
	if missingContainerCLI(output) {
		return RuntimeDocker, ErrNoContainerRuntime
	}
	if line, _, _ := strings.Cut(text, "\n"); line != "" && err != nil {
		return RuntimeDocker, &Failure{Message: line, Err: err}
	}
	if err != nil {
		return RuntimeDocker, err
	}
	return RuntimeDocker, ErrMalformed
}

// runnerRuntime reports the engine a resolved runner is bound to. A runner
// that has not passed through ResolveEngine still probes the chain for every
// command, so its runtime stays unknown here.
func runnerRuntime(runner Runner) (Runtime, bool) {
	switch r := runner.(type) {
	case *engineRunner:
		return r.runtime, true
	case *contextRunner:
		return runnerRuntime(r.Runner)
	}
	return RuntimeDocker, false
}
