package workbench

import (
	"strings"
	"testing"

	"motty/internal/remotetools"

	"github.com/vivaui/viva/gfx"
)

func TestRemoteDockerContextDiscoveryAndSwitching(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)

	server.mu.Lock()
	server.contexts = "" +
		"default|true|unix:///var/run/docker.sock|Default\n" +
		"orbstack|false|unix:///Users/me/.orbstack/run/docker.sock|OrbStack\n"
	server.onRun = func(command string) ([]byte, error, bool) {
		if !strings.Contains(command, "--context orbstack") {
			return nil, nil, false
		}
		switch {
		case strings.Contains(command, "ps -a"):
			return []byte("b2c3d4e5f6a1|orb-api|node:22|running|Up 2 hours\n"), nil, true
		case strings.Contains(command, "images"):
			return []byte("112233445566|node:22|120MB|1 day ago|1\n"), nil, true
		case strings.Contains(command, "stats"):
			return []byte("b2c3d4e5f6a1|1.0%|10MiB / 1GiB|1.0%|1kB / 2kB|0B / 0B|1\n"), nil, true
		}
		return nil, nil, false
	}
	server.mu.Unlock()

	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.dockerContexts) == 2 })

	if got := state.activeDockerContext(); got != "default" {
		t.Fatalf("activeDockerContext = %q, want default", got)
	}

	// Switch to orbstack: should clear tab cache and re-read containers with --context orbstack.
	state.selectDockerContext("orbstack")
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.containers) == 1 })

	if state.remote.containers[0].Name != "orb-api" {
		t.Fatalf("containers after context switch = %+v, want orb-api", state.remote.containers)
	}
	if state.activeDockerContext() != "orbstack" {
		t.Fatalf("activeDockerContext = %q, want orbstack", state.activeDockerContext())
	}

	// Switching to Images tab should also target --context orbstack.
	state.remote.tab = remoteImages
	state.applyRemoteTab()
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.resources) == 1 })

	if state.remote.resources[0].Key != "node:22" || !state.remote.resources[0].InUse {
		t.Fatalf("images in orbstack context = %+v, want node:22 in use", state.remote.resources)
	}

	// Terminal action command should carry --context orbstack as well.
	cmd := remotetools.CommandWithContext(remotetools.RuntimeDocker, "docker logs -f --tail 200 b2c3d4e5f6a1", state.remote.dockerContext)
	if cmd != "docker --context orbstack logs -f --tail 200 b2c3d4e5f6a1" {
		t.Fatalf("CommandWithContext = %q", cmd)
	}
}

func TestRemoteDockerContextSelectorVisibility(t *testing.T) {
	state, _, _ := openRemoteContainersDialog(t)
	state.remote.dockerContexts = []remotetools.DockerContext{
		{Name: "default", Current: true},
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if remoteCanvasHasText(&canvas, "default") {
		t.Fatal("single context should not render a context switcher button")
	}

	state.remote.dockerContexts = []remotetools.DockerContext{
		{Name: "default", Current: true},
		{Name: "orbstack"},
	}
	state.remote.dockerContext = "orbstack"
	var canvas2 gfx.Canvas
	state.Paint(&canvas2, gfx.Size{Width: 1400, Height: 900})
	if !remoteCanvasHasText(&canvas2, "orbstack") {
		t.Fatalf("multi-context should render active context button, texts=%v", canvas2.Texts())
	}
}

func TestRemoteDockerContextPreservedOnDiscoveryFailureAndClearedOnSwitchFailure(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)

	server.mu.Lock()
	server.contexts = "" +
		"default|true|unix:///var/run/docker.sock|Default\n" +
		"orbstack|false|unix:///Users/me/.orbstack/run/docker.sock|OrbStack\n" +
		"broken|false|unix:///tmp/broken.sock|Broken\n"
	server.onRun = func(command string) ([]byte, error, bool) {
		if strings.Contains(command, "--context orbstack") && strings.Contains(command, "ps -a") {
			return []byte("b2c3d4e5f6a1|orb-api|node:22|running|Up 2 hours\n"), nil, true
		}
		if strings.Contains(command, "--context orbstack") && strings.Contains(command, "stats") {
			return []byte("b2c3d4e5f6a1|1.0%|10MiB / 1GiB|1.0%|1kB / 2kB|0B / 0B|1\n"), nil, true
		}
		if strings.Contains(command, "--context broken") {
			return []byte("Cannot connect to the Docker daemon"), contextError("exit status 1"), true
		}
		return nil, nil, false
	}
	server.mu.Unlock()

	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.dockerContexts) == 3 })

	state.selectDockerContext("orbstack")
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.containers) == 1 })

	// Explicit refresh where `docker context ls` fails must keep orbstack selected and its list intact.
	server.mu.Lock()
	prevOnRun := server.onRun
	server.onRun = func(command string) ([]byte, error, bool) {
		if strings.Contains(command, "docker context ls") {
			return []byte("context error"), contextError("exit status 1"), true
		}
		return prevOnRun(command)
	}
	server.mu.Unlock()

	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading })
	if state.remote.dockerContext != "orbstack" || len(state.remote.dockerContexts) != 3 {
		t.Fatalf("context lost on discovery failure: ctx=%q list=%+v", state.remote.dockerContext, state.remote.dockerContexts)
	}

	// Switching to a failing context must clear old context containers/rows rather than repainting them.
	state.selectDockerContext("broken")
	waitFor(t, state, func() bool { return !state.remote.loading })
	if !state.remote.failed || len(state.remote.containers) != 0 || len(state.remote.rows) != 0 {
		t.Fatalf("failed context switch leaked previous rows: failed=%v containers=%+v rows=%+v", state.remote.failed, state.remote.containers, state.remote.rows)
	}
}

type contextError string

func (e contextError) Error() string { return string(e) }
