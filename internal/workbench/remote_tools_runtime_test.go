package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

func TestContainerManagerSwitchesRuntimeForTheSession(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	server.onRun = func(command string) ([]byte, error, bool) {
		if (command == "motty-container-runtime" || strings.HasPrefix(command, "# motty-container-runtime")) &&
			strings.Contains(command, "motty_engine_answers crictl;") && !strings.Contains(command, "motty_engine_answers docker;") {
			return []byte("motty-cri-engine /usr/bin/crictl containerd\n"), nil, true
		}
		return nil, nil, false
	}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.host.ContainerTool = ""
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	if state.remoteCRI() {
		t.Fatal("automatic discovery on a Docker-only fixture was reported as CRI")
	}
	if containerToolForSession(session) != "" {
		t.Fatalf("initial runtime choice = %q, want automatic", containerToolForSession(session))
	}

	state.remote.tab = remoteCompose
	state.selectRemoteContainerTool("crictl")
	if got := state.remote.tab; got != remoteContainers {
		t.Fatalf("switching to crictl kept tab %v, want containers", got)
	}
	if containerToolForSession(session) != "crictl" || session.host.ContainerTool != "" {
		t.Fatalf("chosen tool = %q, host tool = %q", containerToolForSession(session), session.host.ContainerTool)
	}
	if !state.remoteCRI() {
		t.Fatal("crictl choice did not immediately hide Docker-only views")
	}
	if tabs := state.containerTabs(); len(tabs) != 2 || tabs[0] != remoteContainers || tabs[1] != remoteImages {
		t.Fatalf("crictl tabs = %v, want containers and images only", tabs)
	}
	waitFor(t, state, func() bool {
		return !state.remote.loading && state.remote.tabReads[remoteContainers] == 0
	})
	if server.ranPart("crictl") == 0 {
		t.Fatal("switching to crictl did not run its runtime probe")
	}

	state.selectRemoteContainerTool("")
	if got := containerToolForSession(session); got != "" {
		t.Fatalf("automatic choice kept fixed tool %q", got)
	}
	if state.remoteCRI() {
		t.Fatal("automatic choice kept the CRI-only view before probing")
	}
	waitFor(t, state, func() bool {
		return !state.remote.loading && len(state.remote.rows) == 2
	})
}

func TestRemoteContainerWindowPaintsRuntimeSelect(t *testing.T) {
	state, _, _, _ := liveSession(t)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.host.ContainerTool = "podman"
	state.setLanguage(i18n.English)
	w := &remoteToolsWindow{owner: state, connection: source.conn, mode: remoteModeContainers}
	w.session.ID = source.ID
	w.bind(state, source)
	w.ui.remoteWindow = w
	w.syncWindow()
	w.ui.remote = remoteToolsView{
		session: source.ID, mode: remoteModeContainers, tab: remoteContainers,
		runtimeKnown: true, runtime: remotetools.RuntimeDocker,
	}
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 1040, Height: 720})
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	if !contains(texts, "Podman") {
		t.Fatalf("container window toolbar does not paint the runtime selector: %q", texts)
	}
}

func TestContainerManagerAutoOverridesPinnedHostTool(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	server.onRun = func(command string) ([]byte, error, bool) {
		if strings.HasPrefix(command, "# motty-container-runtime") &&
			strings.Contains(command, "motty_engine_answers crictl;") && !strings.Contains(command, "motty_engine_answers docker;") {
			return []byte("motty-cri-engine /usr/bin/crictl containerd\n"), nil, true
		}
		return nil, nil, false
	}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.host.ContainerTool = "crictl"
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && state.remote.runtimeKnown })
	if !state.remoteCRI() || containerToolForSession(session) != "crictl" {
		t.Fatal("a new session did not use its host's crictl choice")
	}
	state.selectRemoteContainerTool("")
	waitFor(t, state, func() bool {
		return !state.remote.loading && state.remote.runtimeKnown && len(state.remote.rows) == 2
	})
	if state.remoteCRI() || containerToolForSession(session) != "" || session.host.ContainerTool != "crictl" {
		t.Fatal("automatic selection did not discover Docker independently of the host's crictl choice")
	}

	state.remote.tab = remoteCompose
	state.selectRemoteContainerTool("crictl")
	if got := state.remote.tab; got != remoteContainers || !state.remoteCRI() {
		t.Fatalf("choosing crictl kept tab %v or Docker-only views", got)
	}
}

func TestRemoteWindowCopiesSessionRuntimeChoice(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	tool := "docker"
	session.containerToolOverride = &tool
	w := &remoteToolsWindow{owner: state}
	w.bind(state, session)
	if got := containerToolForSession(&w.session); got != "docker" {
		t.Fatalf("window session runtime tool = %q, want docker", got)
	}
}

func TestContainerActionsIgnorePreviousEngineAfterSwitchingBack(t *testing.T) {
	const key = "same-container"
	for _, action := range []string{"single", "batch", "terminal"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				state, _, fake, _ := liveSession(t)
				server := &remoteServer{}
				fake.runCommand = server.run
				session, _ := state.sessionByIDPointer(state.activeSessionID)
				state.openRemoteToolsTab(session, remoteContainers, true)
				synctest.Wait()
				state.Wake()

				release := make(chan struct{})
				applied := false
				switch action {
				case "single":
					state.runRemoteAction("old success", func(context.Context, remotetools.Runner) error {
						<-release
						return errors.New("old failure")
					}, key)
				case "batch":
					state.runRemoteBatch([]string{key}, func(context.Context, remotetools.Runner) remotetools.BatchResult {
						<-release
						return remotetools.BatchResult{Succeeded: 1, Outcomes: []remotetools.BatchItemOutcome{{Key: key}}}
					})
				case "terminal":
					state.runContainerTerminalAction(remoteContainers, "", key,
						func(context.Context, remotetools.Runner, remotetools.Runtime) (string, error) {
							<-release
							return "old command", nil
						},
						func(*State, *Session, string) error {
							applied = true
							return nil
						})
				}
				synctest.Wait()

				state.selectRemoteContainerTool("crictl")
				state.selectRemoteContainerTool("")
				synctest.Wait()
				state.Wake()
				state.remote.checkedKeys = map[string]bool{key: true}
				newStatus := state.remote.status

				close(release)
				synctest.Wait()
				state.Wake()

				if applied || state.remote.failed || state.remote.note != "" || state.remote.status != newStatus || !state.remote.checkedKeys[key] {
					t.Fatalf("stale completion changed the current view: applied=%t failed=%t note=%q status=%q checked=%v",
						applied, state.remote.failed, state.remote.note, state.remote.status, state.remote.checkedKeys)
				}
			})
		})
	}
}
