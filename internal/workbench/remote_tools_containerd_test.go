//go:build darwin || windows || linux

package workbench

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

// A server whose Docker and Podman CLIs reach no engine but whose containerd
// does through nerdctl must list its containers and say which engine it uses.
// Docker context discovery must stay off nerdctl.
func TestRemoteToolsUseNerdctlForContainerd(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	contextsBefore := server.ranPart("docker context ls")

	server.mu.Lock()
	server.onRun = func(command string) ([]byte, error, bool) {
		switch {
		case strings.HasPrefix(command, "# motty-container-runtime"):
			return []byte("nerdctl\n"), nil, true
		case strings.Contains(command, "nerdctl ps -a"):
			return []byte("" +
				"a1b2c3d4e5f6|mailer|registry.example.com/shop/mailer:1.2|Exited (137) 2 hours ago||shop|mailer|[\"shop_default\"]\n" +
				"0f1e2d3c4b5a|api|registry.example.com/shop/api:2.0|Up|0.0.0.0:8080->8080/tcp|shop|api|[\"host\"]\n"), nil, true
		case strings.Contains(command, "nerdctl stats"):
			return []byte("0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5\n"), nil, true
		}
		return nil, nil, false
	}
	server.mu.Unlock()

	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading })

	if state.remote.failed || !state.remote.runtimeKnown || state.remote.runtime != remotetools.RuntimeContainerd {
		t.Fatalf("failed=%v status=%q runtimeKnown=%v runtime=%v",
			state.remote.failed, state.remote.status, state.remote.runtimeKnown, state.remote.runtime)
	}
	if len(state.remote.containers) != 2 {
		t.Fatalf("containers=%+v", state.remote.containers)
	}
	api := state.remote.containers[0]
	if api.Name != "api" || api.State != "running" || api.Ports != "0.0.0.0:8080->8080/tcp" ||
		api.Networks != "host" || api.ComposeProject != "shop" || api.ComposeService != "api" {
		t.Fatalf("running container = %+v", api)
	}
	if state.remote.containers[1].State != "exited" || state.remote.containerUsage["0f1e2d3c4b5a"].PIDs != "5" {
		t.Fatalf("rows=%+v usage=%+v", state.remote.containers, state.remote.containerUsage)
	}
	if got := server.ranPart("docker context ls"); got != contextsBefore {
		t.Fatalf("nerdctl ran Docker context discovery: before %d now %d", contextsBefore, got)
	}
	if got := server.ranPart("--context"); got != 0 {
		t.Fatalf("nerdctl commands carried a Docker context: %d", got)
	}

}

// The nerdctl runtime must not be displayed as Docker when the probe found it.
func TestNerdctlWindowNamesContainerdNotDocker(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setLanguage(i18n.Chinese)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &remoteToolsWindow{owner: state, connection: session.conn, mode: remoteModeContainers, ctx: ctx, cancel: cancel}
	w.session = *session
	w.session.Title = "prod-app-01"
	w.session.Address = "10.0.4.12:22"
	w.ui.language, w.ui.messages = state.language, state.messages
	w.ui.appearance, w.ui.pal, w.ui.theme = state.appearance, state.pal, state.theme
	w.ui.modal, w.ui.activeSessionID, w.ui.remoteWindow = modalRemoteTools, session.ID, w
	w.ui.remote = remoteToolsView{
		session:            session.ID,
		title:              w.session.Title,
		mode:               remoteModeContainers,
		tab:                remoteContainers,
		runtime:            remotetools.RuntimeContainerd,
		runtimeKnown:       true,
		hasContainerEngine: true,
		collectedAt:        time.Now(),
		checkedKeys:        map[string]bool{},
	}
	w.ui.updateRemoteSnapshotStatus()
	w.ui.rebuildRemoteRows()
	cfg := w.config()
	cfg.Width, cfg.Height = 1180, 740
	view, err := headless.Open(cfg, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatalf("headless.Open: %v", err)
	}
	defer view.Close()
	_ = view.Rest()
	found := false
	for _, text := range view.Snapshot().Texts {
		if text.Value == "containerd" {
			found = true
		}
		if text.Value == "Docker" {
			t.Fatal("containerd window is still painted as Docker")
		}
	}
	if !found {
		t.Fatal("missing containerd badge")
	}
}

// nerdctl's Docker-compatible inspect reports no HostConfig, so the
// configuration rows must omit the restart policy instead of claiming "no".
func TestContainerConfigurationRowsOmitAnUnreportedRestartPolicy(t *testing.T) {
	state, _, _ := openRemoteContainersDialog(t)
	m := state.messages.Tools
	details := remotetools.ContainerDetails{Command: "nginx", RestartPolicy: ""}
	for _, row := range containerInspectRows(details, m) {
		if row[0] == m.RemoteContainerRestartPolicy {
			t.Fatalf("an unreported restart policy was painted as %q", row[1])
		}
	}
	details.RestartPolicy = "no"
	found := false
	for _, row := range containerInspectRows(details, m) {
		if row[0] == m.RemoteContainerRestartPolicy && row[1] == "no" {
			found = true
		}
	}
	if !found {
		t.Fatal("a reported restart policy disappeared")
	}
}
