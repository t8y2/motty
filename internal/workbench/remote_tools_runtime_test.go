package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

func TestContainerManagerSwitchesRuntimeForTheSession(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	server.onRun = func(command string) ([]byte, error, bool) {
		if (command == "motty-container-runtime" || strings.HasPrefix(command, "# motty-container-runtime")) &&
			strings.Contains(command, "crictl") && !strings.Contains(command, "docker") {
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
	if state.remoteContainerTool() != "" {
		t.Fatalf("initial runtime choice = %q, want automatic", state.remoteContainerTool())
	}

	state.remote.tab = remoteCompose
	state.selectRemoteContainerTool("crictl")
	if got := state.remote.tab; got != remoteContainers {
		t.Fatalf("switching to crictl kept tab %v, want containers", got)
	}
	if session.containerToolOverride != "crictl" || session.host.ContainerTool != "" {
		t.Fatalf("runtime override = %q, host tool = %q", session.containerToolOverride, session.host.ContainerTool)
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
	if session.containerToolOverride != "" {
		t.Fatalf("automatic choice kept override %q", session.containerToolOverride)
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
	m := w.ui.messages.Tools
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 1040, Height: 720})
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	if !contains(texts, m.RemoteContainerRuntime) && !contains(texts, m.RemoteContainerRuntimeDocker) && !contains(texts, m.RemoteContainerRuntimeAuto) {
		t.Fatalf("container window toolbar does not paint the runtime selector: %q", texts)
	}
}

func TestContainerManagerAutoKeepsCRITabsSupported(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	server.onRun = func(command string) ([]byte, error, bool) {
		if command == "motty-container-runtime" || strings.HasPrefix(command, "# motty-container-runtime") {
			return []byte("motty-cri-engine /usr/bin/crictl containerd\n"), nil, true
		}
		return nil, nil, false
	}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.host.ContainerTool = "crictl"
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && state.remote.runtimeKnown })
	if !state.remoteCRI() {
		t.Fatalf("host crictl was not detected as CRI: runtime=%v known=%v tab=%v", state.remote.runtime, state.remote.runtimeKnown, state.remote.tab)
	}
	state.selectRemoteContainerTool("docker")
	if state.remoteCRI() {
		t.Fatal("docker override still reported CRI")
	}
	state.remote.tab = remoteCompose
	state.selectRemoteContainerTool("")
	if got := state.remote.tab; got != remoteContainers {
		t.Fatalf("returning to automatic crictl kept tab %v, want containers", got)
	}
	if !state.remoteCRI() {
		t.Fatal("returning to automatic host crictl did not restore the CRI view")
	}
}

func TestRemoteWindowCopiesSessionRuntimeChoice(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.containerToolOverride = "docker"
	w := &remoteToolsWindow{owner: state}
	w.bind(state, session)
	if w.session.containerToolOverride != "docker" {
		t.Fatalf("window runtime override = %q, want docker", w.session.containerToolOverride)
	}
	if got := containerToolForSession(&w.session); got != "docker" {
		t.Fatalf("window session runtime tool = %q, want docker", got)
	}
}
