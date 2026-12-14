package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

type remoteWindowHost struct {
	windows []*remoteNativeWindow
	mu      sync.Mutex
	posted  []func()
}
type remoteNativeWindow struct {
	config app.Config
	closed func()
	done   bool
	shows  int
}

func (w *remoteNativeWindow) Close() {
	if !w.done {
		w.done = true
		if w.config.OnClosed != nil {
			w.config.OnClosed()
		}
		w.closed()
	}
}
func (w *remoteNativeWindow) Hide() {}
func (w *remoteNativeWindow) Show() { w.shows++ }
func (w *remoteNativeWindow) Frame() (gfx.Rect, bool) {
	return gfx.Rect{Width: float32(w.config.Width), Height: float32(w.config.Height)}, true
}
func (h *remoteWindowHost) OpenWindow(config app.Config, _ *gfx.Canvas, closed func()) (app.WindowControl, error) {
	w := &remoteNativeWindow{config: config, closed: closed}
	h.windows = append(h.windows, w)
	return w, nil
}
func (h *remoteWindowHost) AddStatusItem(app.StatusItemConfig) (app.StatusItemControl, error) {
	return nil, errors.New("not used")
}
func (h *remoteWindowHost) SetDockBadge(string) {}
func (h *remoteWindowHost) SetProgress(float32) {}

func (h *remoteWindowHost) Quit() {
	for _, w := range h.windows {
		w.Close()
	}
}
func (h *remoteWindowHost) until(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.drain()
		for _, w := range h.windows {
			if !w.done && w.config.OnWake != nil {
				w.config.OnWake()
			}
		}
		if done() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("remote window operation did not settle")
}

// useTestApplication gives state the application's windows and its delivery, as
// main does: a window state opens posts its work back through that delivery.
func useTestApplication(state *State, application *app.Application) {
	state.options.OpenContentWindow = application.OpenContentWindow
	state.options.Post = func(fn func()) { application.Delivery().Post(fn) }
}

func withRemoteWindowApplication(t *testing.T, run func(*app.Application, *remoteWindowHost)) {
	t.Helper()
	host := &remoteWindowHost{}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })
	if err := app.RunApplication(func(application *app.Application) error {
		run(application, host)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteNativeWindowSudoPromptUsesCapturedSession(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{failures: map[string]error{}}
		fake.runCommand = server.run
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		connection := &sudoRunnerTestConn{fakeConn: fake, run: server.run}
		session.conn = connection
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		if len(state.remoteWindows) != 1 {
			t.Fatal("native tools window did not open")
		}
		window := state.remoteWindows[0]
		host.until(t, func() bool { return !window.ui.remote.loading })
		window.act(hitRemoteSudo)
		if window.ui.modal != modalSudoSFTP || state.modal != modalNone || session.sudoCommands {
			t.Fatal("native window did not request its own authorization")
		}
		var canvas gfx.Canvas
		window.paint(&canvas, gfx.Size{Width: 1100, Height: 780})
		if _, ok := hitByID(&canvas, hitSudoSFTPPassword); !ok {
			t.Fatal("native window did not paint the sudo password field")
		}
		if input := host.windows[0].config.TextInput(app.TextInputContext{ID: hitSudoSFTPPassword}); input == nil || input.Editor != &window.ui.sudoSFTP.password {
			t.Fatal("native password field cannot receive text input")
		}
		window.act(hitSudoSFTPCancel)
		if window.ui.modal != modalRemoteTools || session.sudoCommands {
			t.Fatal("canceling native authorization changed the source")
		}
		window.act(hitRemoteSudo)
		window.ui.sudoSFTP.password.Insert("native-secret")
		window.act(hitSudoSFTPEnable)
		host.until(t, func() bool { return !window.ui.remote.loading })
		if !session.sudoCommands || session.sudoPassword != "native-secret" || !window.session.sudoCommands {
			t.Fatal("native authorization did not synchronize with captured source")
		}
		connection.mu.Lock()
		password, calls := connection.password, len(connection.commands)
		connection.mu.Unlock()
		if password != "native-secret" || calls == 0 {
			t.Fatalf("native sudo runner: password=%q calls=%d", password, calls)
		}
		window.act(hitRemoteSudo)
		if session.sudoCommands || session.sudoPassword != "" || window.session.sudoCommands || window.session.sudoPassword != "" {
			t.Fatal("native window did not discard sudo authorization")
		}
		window.act(hitRemoteSudo)
		window.ui.sudoSFTP.password.Insert("pending-secret")
		window.close()
		if window.ui.sudoSFTP.password.String() != "" || session.sudoPassword != "" {
			t.Fatal("closing native tools retained the pending sudo password")
		}
	})
}

func TestRemoteNativeWindowDoesNotBlockTheWorkbenchAndKeepsItsServer(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, world, fake, shell := liveSession(t)
		server := &remoteServer{}
		fake.mu.Lock()
		fake.runCommand = server.run
		fake.mu.Unlock()
		useTestApplication(state, application)
		source := state.activeSessionID
		state.remote.tab = remoteProcesses
		state.Click(hitRemoteToolsOpen)
		if state.modal != modalNone || len(state.remoteWindows) != 1 || len(host.windows) != 1 {
			t.Fatal("opening native tools blocked the workbench or failed to create a window")
		}
		w := state.remoteWindows[0]
		if config := host.windows[0].config; config.MinWidth != remoteToolsMinWidth || config.MinHeight != remoteToolsMinHeight {
			t.Fatalf("remote tools window lost its native size limits: %+v", config)
		}
		if config := host.windows[0].config; config.WindowMode != app.WindowCustomTitlebar || config.TitlebarHeight != standaloneTitlebarHeight {
			t.Fatalf("remote tools window lost its custom titlebar: %+v", config)
		}
		host.until(t, func() bool { return !w.ui.remote.loading })
		var canvas gfx.Canvas
		w.paint(&canvas, gfx.Size{Width: 1100, Height: 780})
		movable := false
		for _, hit := range canvas.Hits() {
			movable = movable || hit.MovesWindow && hit.Bounds.Y == 0 && hit.Bounds.Height == standaloneTitlebarHeight
		}
		if !movable {
			t.Fatal("remote tools titlebar cannot drag the window")
		}
		if _, ok := hitByLabelRole(&canvas, w.owner.messages.Tools.RemoteRefresh, gfx.RoleButton); !ok {
			t.Fatal("remote tools refresh control missing")
		}
		if len(w.ui.remote.rows) != 3 || !strings.Contains(host.windows[0].config.Title, state.sessions[0].Address) {
			t.Fatal("native window lost source data or identity")
		}
		state.Click(hitRemoteToolsOpen)
		if len(host.windows) != 1 || host.windows[0].shows != 1 {
			t.Fatal("same session opened a duplicate native window")
		}
		other := liveTab(t, state, world, 1)
		otherServer := &remoteServer{}
		other.mu.Lock()
		other.runCommand = otherServer.run
		other.mu.Unlock()
		state.Click(hitRemoteToolsOpen)
		if len(host.windows) != 2 || state.modal != modalNone {
			t.Fatal("different session did not get an independent non-modal window")
		}
		if state.remoteWindows[0].pageRoot() == state.remoteWindows[1].pageRoot() {
			t.Fatal("two tools windows share one page root")
		}
		// Destructive confirmation belongs to the utility, while the main
		// window can still accept ordinary terminal input in its other tab.
		host.until(t, func() bool { return !w.ui.remote.loading })
		selectRemoteToolsWindowRow(w, 0)
		w.act(hitRemoteKill)
		if w.ui.modal != modalForm || state.modal != modalNone {
			t.Fatal("confirmation escaped into the workbench")
		}
		if result := key(state, len(state.sessions)-1, gfx.KeyEvent{Text: "echo free\r"}); !result.Handled {
			t.Fatal("main terminal was blocked by native confirmation")
		}
		w.act(hitFormSubmit)
		host.until(t, func() bool { return !w.ui.remote.loading })
		if server.ran("kill -KILL 2211") != 1 || otherServer.ran("kill") != 0 {
			t.Fatalf("confirmation operated on the selected main tab instead of the captured server: captured=%d other=%d",
				server.ran("kill"), otherServer.ran("kill"))
		}
		// Open the independent Containers window for the first session alongside its Processes window.
		state.activeSessionID = source
		state.Click(hitContainerToolsOpen)
		cw := state.remoteWindows[len(state.remoteWindows)-1]
		host.until(t, func() bool { return !cw.ui.remote.loading })
		clickRemoteTabChoice(t, cw, cw.owner.messages.Tools.RemoteTabImages)
		host.until(t, func() bool { return !cw.ui.remote.loading })
		cw.act(hitRemotePull)
		input := host.windows[len(host.windows)-1].config.TextInput(app.TextInputContext{ID: hitFormFieldList.At(0)})
		if input == nil || input.Editor == nil {
			t.Fatal("native image form has no platform text input")
		}
		input.Editor.Insert("alpine:latest")
		var formCanvas gfx.Canvas
		formSize := gfx.Size{Width: 1100, Height: 780}
		cw.paint(&formCanvas, formSize)
		clickPageControl(t, cw, &formCanvas, cw.owner.messages.Tools.RemotePull, gfx.RoleButton, formSize)
		// The command is built for the server's engine off the window thread.
		host.until(t, func() bool {
			shell.mu.Lock()
			defer shell.mu.Unlock()
			return strings.Contains(string(shell.input), "docker pull alpine:latest\r")
		})
		shell.mu.Lock()
		actual := string(shell.input)
		shell.mu.Unlock()
		if !strings.Contains(actual, "docker pull alpine:latest\r") || state.activeSessionID != source || cw.ui.modal != modalRemoteTools || cw.closed {
			t.Fatalf("pull did not target original terminal and keep tools open: %q", actual)
		}
		state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
		openHostInSplit(t, state, state.hosts[1].ID, layoutcore.Horizontal)
		peer := world.conns[len(world.conns)-1]
		peer.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
		state.Wake()
		peerShell := peer.shell(t)
		peerShell.say("\x1b[0m")
		state.Wake()
		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		clickRemoteTabChoice(t, cw, cw.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !cw.ui.remote.loading })
		selectRemoteToolsWindowRow(cw, 0)
		cw.ui.remote.auto.enabled = true
		cw.ui.remote.auto.restart()
		cw.act(hitRemoteLogs)
		host.until(t, func() bool { return strings.Contains(shell.typed(), "docker logs") })
		if !strings.Contains(shell.typed(), "docker logs") || strings.Contains(peerShell.typed(), "docker logs") ||
			!cw.ui.remote.auto.enabled || cw.ui.modal != modalRemoteTools {
			t.Fatal("tool command was broadcast into another pane or disabled the tool surface")
		}
		cw.close()
		w.close()
		fake.mu.Lock()
		canceled := fake.canceled
		fake.mu.Unlock()
		if canceled != 0 || !host.windows[0].done {
			t.Fatal("closing tools disconnected SSH or left native window alive")
		}
	})
}

func TestRemoteNativeWindowCloseShortcut(t *testing.T) {
	for _, name := range []string{"default", "search", "process details", "container details", "rebound", "release", "repeat", "form", "sudo", "menu"} {
		t.Run(name, func(t *testing.T) {
			withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
				state, _, fake, _ := liveSession(t)
				fake.mu.Lock()
				fake.runCommand = (&remoteServer{}).run
				fake.mu.Unlock()
				useTestApplication(state, application)
				state.Click(hitRemoteToolsOpen)
				w := state.remoteWindows[0]
				host.until(t, func() bool { return !w.ui.remote.loading })
				wantTitle := state.messages.Tools.RemoteContainersTitle + " · " + w.session.Title + " · " + w.session.Address
				if host.windows[0].config.Title != wantTitle {
					t.Fatalf("window title = %q, want %q", host.windows[0].config.Title, wantTitle)
				}
				sourceID := state.activeSessionID
				event := gfx.KeyEvent{Key: gfx.Key('w'), Text: "w", Modifiers: keymap.Primary}
				wantClose := true
				switch name {
				case "search":
					event.Target = hitRemoteSearch
				case "process details":
					w.ui.remote.processDetails.open = true
				case "container details":
					w.ui.remote.containerDetails.open = true
				case "rebound":
					state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'w'})
					if w.shortcut(event).Handled || w.closed {
						t.Fatal("default close chord remained active after rebinding")
					}
					event.Modifiers |= gfx.ModifierShift
				case "release":
					event.Release, wantClose = true, false
				case "repeat":
					event.Repeat, wantClose = true, false
				case "form":
					w.ui.modal, wantClose = modalForm, false
				case "sudo":
					w.ui.modal, wantClose = modalSudoSFTP, false
				case "menu":
					w.ui.remote.auto.open, wantClose = true, false
				}
				result := w.shortcut(event)
				if w.closed != wantClose || host.windows[0].done != wantClose {
					t.Fatalf("closed = %v, native closed = %v, want %v", w.closed, host.windows[0].done, wantClose)
				}
				if wantClose && (!result.Handled || len(state.remoteWindows) != 0 || w.ctx.Err() == nil) {
					t.Fatal("close shortcut left the window or its work alive")
				}
				if _, ok := state.sessionByIDPointer(sourceID); !ok {
					t.Fatal("close shortcut removed the source SSH session")
				}
				fake.mu.Lock()
				canceled := fake.canceled
				fake.mu.Unlock()
				if canceled != 0 {
					t.Fatal("close shortcut disconnected SSH")
				}
			})
		})
	}
}

func TestRemoteNativeWindowCloseShortcutThroughDriver(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		driver, err := app.NewDriver(host.windows[0].config, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer driver.Close()
		if err := driver.Chord(keymap.Primary, "f"); err != nil {
			t.Fatal(err)
		}
		if driver.Snapshot().Focused != hitRemoteSearch {
			t.Fatal("Find did not focus the tools search")
		}
		if err := driver.Chord(keymap.Primary, "w"); err != nil {
			t.Fatal(err)
		}
		if !w.closed || !host.windows[0].done || len(state.remoteWindows) != 0 || len(state.sessions) == 0 {
			t.Fatal("driver close chord did not close only the tools window")
		}
	})
}

func TestRemoteNativeWindowCloseCancelsWorkAndRejectsLateResults(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		started, stopped := make(chan struct{}), make(chan struct{})
		fake.mu.Lock()
		fake.runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return []byte(processFixture), nil
		}
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("remote listing did not start")
		}
		host.windows[0].Close() // native title-bar close, not an in-app action
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Fatal("closing native tools left the remote request running")
		}
		if !w.closed || len(state.remoteWindows) != 0 {
			t.Fatal("closed utility retained state")
		}
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		state.Click(hitRemoteToolsOpen)
		state.closeSession(state.activeSessionID)
		if !host.windows[1].done || len(state.remoteWindows) != 0 {
			t.Fatal("closing the source left an orphan tool window")
		}
	})
}

func TestClosingTheProcessWindowCancelsItsPortProbe(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		started, stopped := make(chan struct{}), make(chan struct{})
		fake.mu.Lock()
		fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
			if strings.HasPrefix(unwrapRemoteShell(command), "# motty-process-ports\n") {
				close(started)
				<-ctx.Done()
				close(stopped)
				return nil, ctx.Err()
			}
			return server.run(ctx, command, limit)
		}
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitProcessToolsOpen)
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("port query did not start")
		}
		host.windows[0].Close()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Fatal("closing the process window left its port query running")
		}
	})
}

func TestRemoteProcessButtonOpensTheContainersTabAndReusesItsWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.mu.Lock()
		fake.runCommand = server.run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitContainerToolsOpen)
		if len(host.windows) != 1 || len(state.remoteWindows) != 1 {
			t.Fatal("containers button did not open the containers window")
		}
		cw := state.remoteWindows[0]
		host.until(t, func() bool { return !cw.ui.remote.loading })
		if cw.mode != remoteModeContainers || cw.ui.remote.tab != remoteContainers || state.modal != modalNone {
			t.Fatalf("containers button opened mode=%v tab=%v with owner modal %v", cw.mode, cw.ui.remote.tab, state.modal)
		}

		// Opening processes launches a separate independent window for the same session.
		state.Click(hitProcessToolsOpen)
		if len(host.windows) != 2 || len(state.remoteWindows) != 2 {
			t.Fatalf("process button did not open an independent processes window: got %d", len(host.windows))
		}
		pw := state.remoteWindows[1]
		host.until(t, func() bool { return !pw.ui.remote.loading })
		if pw.mode != remoteModeProcesses || pw.ui.remote.tab != remoteProcesses {
			t.Fatalf("processes button opened mode=%v tab=%v", pw.mode, pw.ui.remote.tab)
		}

		// Re-clicking each button reuses its corresponding window without duplicating.
		state.Click(hitContainerToolsOpen)
		state.Click(hitProcessToolsOpen)
		if len(host.windows) != 2 || host.windows[0].shows != 1 || host.windows[1].shows != 1 {
			t.Fatal("re-clicking container/process entries duplicated existing windows")
		}
	})
}

func TestRemoteNativeWindowContainerShellUsesItsOriginalConnection(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		world, options := newSharingWorld(t)
		options.OpenContentWindow = application.OpenContentWindow
		options.Post = func(fn func()) { application.Delivery().Post(fn) }
		state := newTestState(t, options)
		original := world.connectFirst(t, state)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true
		server := &remoteServer{}
		original.mu.Lock()
		original.runCommand = server.run
		original.mu.Unlock()
		state.openRemoteTools(source)
		w := state.remoteWindows[0]
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading })
		state.activeSessionID = 0
		state.containerShellMode = containerShellBash
		selectRemoteToolsWindowRow(w, 0)
		w.ui.remote.auto.enabled = true
		w.ui.remote.auto.restart()
		w.act(hitRemoteShell)
		host.until(t, func() bool { return !w.ui.remote.loading && len(state.sessions) == 2 })
		if w.ui.remote.failed || len(world.conns) != 1 || len(world.shared) != 1 || len(state.sessions) != 2 ||
			state.modal != modalNone || w.closed || !w.ui.remote.auto.enabled || w.ui.modal != modalRemoteTools {
			t.Fatal("container shell lost its original SSH connection or closed tools", w.ui.remote.status)
		}
		if len(world.shared[0].configs) != 1 || world.shared[0].configs[0].Command != "docker exec -it 0f1e2d3c4b5a"+strings.Repeat("0", 52)+" bash" {
			t.Fatal("container shell was not started in the new tab")
		}
		// Custom default command runs directly on 1-click Enter Shell.
		state.containerShellMode = containerShellCustom
		state.containerShellCommand = "bash -l"
		w.act(hitRemoteShell)
		host.until(t, func() bool { return !w.ui.remote.loading && len(state.sessions) == 3 })
		wantCustom := "docker exec -it 0f1e2d3c4b5a" + strings.Repeat("0", 52) + " bash -l"
		if len(world.shared) != 2 || len(world.shared[1].configs) != 1 || world.shared[1].configs[0].Command != wantCustom {
			t.Fatalf("custom container command = %+v, want %q", world.shared, wantCustom)
		}
		state.Close()
		if !w.closed || !host.windows[0].done {
			t.Fatal("closing the workbench left its utility window alive")
		}
	})
}

func TestRemoteNativeWindowFollowsItsSessionBetweenWorkbenchWindows(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		pair := newTwoWindows(t)
		fake := liveTab(t, pair.first, pair.firstW, 0)
		liveTab(t, pair.second, pair.secondW, 1) // consumes the old session ID in destination
		server := &remoteServer{}
		fake.mu.Lock()
		fake.runCommand = server.run
		fake.mu.Unlock()
		useTestApplication(pair.first, application)
		useTestApplication(pair.second, application)
		pair.first.remote.tab = remoteProcesses
		pair.first.Click(hitRemoteToolsOpen)
		w := pair.first.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		payload, ok := pair.first.detachWorkspace(pair.first.deck.ActiveWorkspace())
		if !ok || !pair.second.attachPayload(payload, tabDrop{kind: dropReorder}) {
			t.Fatal("session did not move")
		}
		pair.first.Close()
		if w.closed {
			t.Fatal("old workbench closed a utility now owned by another window")
		}
		pair.second.Click(hitProcessToolsOpen)
		if w.owner != pair.second || len(host.windows) != 1 || host.windows[0].shows != 1 {
			t.Fatal("moving a session detached or duplicated its utility window")
		}
		host.until(t, func() bool { return !w.ui.remote.loading })
		selectRemoteToolsWindowRow(w, 0)
		w.act(hitRemoteNiceLower)
		host.until(t, func() bool { return !w.ui.remote.loading })
		if server.ran("renice 10 -p 2211") != 1 {
			t.Fatal("moved source lost its tool actions")
		}
		fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseFailed })
		pair.second.Wake()
		if !w.closed || !host.windows[0].done {
			t.Fatal("disconnected source left its tool window alive")
		}
	})
}

func TestRemoteNativeWindowReopenAndRestoreReadTheHostAgain(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{containers: containerFixture}
		fake.mu.Lock()
		fake.runCommand = server.run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading })
		if len(w.ui.remote.rows) != 2 {
			t.Fatalf("initial rows = %d", len(w.ui.remote.rows))
		}

		// A container created after the snapshot must not look deleted forever:
		// asking for the tools again reads the host again.
		server.setContainers(containerFixture + "c3c3c3c3c3c3|new|alpine:3.19|running|Up 1 minute\n")
		state.Click(hitRemoteToolsOpen)
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 3 })

		// Restoring the window is looking at it again too.
		server.setContainers(containerFixture)
		host.windows[0].config.OnMinimize(false)
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 2 })
	})
}

func TestRemoteNativeWindowResizesWithReachableActionsAndVirtualScroll(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.remote.tab = remoteProcesses
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		w.ui.remote.procs = append(w.ui.remote.procs, w.ui.remote.procs...)
		w.ui.remote.procs = append(w.ui.remote.procs, w.ui.remote.procs...)
		w.ui.remote.procs = append(w.ui.remote.procs, w.ui.remote.procs...)
		w.ui.rebuildRemoteRows()
		for _, language := range []i18n.Language{i18n.Chinese, i18n.English} {
			state.setLanguage(language)
			for _, size := range []gfx.Size{{Width: 600, Height: 500}, {Width: 1100, Height: 780}, {Width: 1400, Height: 900}} {
				if scroll := w.ui.remote.tableScroll; scroll != nil {
					scroll.ScrollTo(0)
				}
				var canvas gfx.Canvas
				w.paint(&canvas, size)
				for _, control := range []struct {
					label string
					id    gfx.ID
				}{
					{state.messages.Tools.RemoteRefresh, gfx.ID{}},
					{state.messages.Tools.RemoteTerminate, gfx.ID{}},
					{state.messages.Tools.RemoteForceKill, gfx.ID{}},
				} {
					var hit gfx.Hit
					var ok bool
					if control.id.IsZero() {
						hit, ok = hitByLabelRole(&canvas, control.label, gfx.RoleButton)
					} else {
						hit, ok = hitByID(&canvas, control.id)
					}
					if !ok || hit.Bounds.X < 0 || hit.Bounds.Y < 0 || hit.Bounds.X+hit.Bounds.Width > size.Width+.01 || hit.Bounds.Y+hit.Bounds.Height > size.Height+.01 {
						t.Fatalf("language %v viewport %+v: control %q is unreachable: %+v", language, size, control.label, hit)
					}
				}
				// In Processes mode the refresh controls remain reachable at every viewport size.
				refresh, refreshOK := hitByLabelRole(&canvas, state.messages.Tools.RemoteRefresh, gfx.RoleButton)
				if !refreshOK || refresh.Bounds.Y < standaloneTitlebarHeight {
					t.Fatalf("language %v viewport %+v: refresh missing or overlapped titlebar: %+v", language, size, refresh.Bounds)
				}
				if _, ok := hitByLabelRoleLast(&canvas, state.messages.KnownHostsNext, gfx.RoleButton); ok {
					t.Fatal("process list still paints pagination controls")
				}
				scroll := w.ui.remote.tableScroll
				if scroll == nil || scroll.Max() <= 0 {
					t.Fatalf("language %v viewport %+v: the table has no scroll range", language, size)
				}
				bounds := remoteWindowListHit(t, w, size).Bounds
				before := scroll.Offset
				result := w.scroll(gfx.ScrollEvent{
					X: bounds.X + bounds.Width/2, Y: bounds.Y + min(bounds.Height/2, 40),
					DeltaY: 20, Precise: true, Viewport: size,
				})
				if !result.Handled || scroll.Offset <= before {
					t.Fatalf("language %v viewport %+v: virtual scroll did not move: %+v", language, size, result)
				}
			}
		}
	})
}

func TestRemoteNativeWindowScrollsThroughAllDockerObjects(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })

		size := gfx.Size{Width: 1100, Height: 780}
		for _, tab := range []remoteTab{remoteContainers, remoteImages, remoteVolumes, remoteNetworks, remoteCompose} {
			clickRemoteTabChoice(t, w, w.ui.remoteTabLabel(tab))
			host.until(t, func() bool { return !w.ui.remote.loading && w.ui.remote.tab == tab })
			w.ui.remote.rows = make([]remoteRow, 40)
			for index := range w.ui.remote.rows {
				w.ui.remote.rows[index] = remoteRow{
					key:   fmt.Sprintf("resource-%02d", index),
					cells: [remoteMaxColumns]string{fmt.Sprintf("resource-%02d", index)},
				}
			}
			var canvas gfx.Canvas
			w.paint(&canvas, size)
			for _, label := range []string{w.ui.messages.KnownHostsPrevious, w.ui.messages.KnownHostsNext} {
				if _, ok := hitByLabelRoleLast(&canvas, label, gfx.RoleButton); ok {
					t.Fatalf("tab %v still paints %q", tab, label)
				}
			}
			scroll := w.ui.remote.tableScroll
			if scroll == nil || scroll.Max() <= 0 {
				t.Fatalf("tab %v has no virtual scroll range", tab)
			}
			bounds := remoteWindowListHit(t, w, size).Bounds
			result := w.scroll(gfx.ScrollEvent{
				X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2,
				DeltaY: 100, Precise: true, Viewport: size,
			})
			if !result.Handled || scroll.Offset <= 0 {
				t.Fatalf("tab %v wheel did not scroll: %+v", tab, result)
			}
			scroll.ScrollToEnd()
			canvas = gfx.Canvas{}
			w.paint(&canvas, size)
			if !remoteCanvasHasText(&canvas, "resource-39") {
				t.Fatalf("tab %v cannot scroll to its last resource", tab)
			}
		}
	})
}

// The wheel the window's page does not use must still end: the window's own
// OnScroll is not the page's fallback, so Page.Wheel cannot call back into it.
// A wheel over the titlebar, the status line or the footer used to bounce
// between the two until the stack ran out.
func TestRemoteNativeWindowWheelEndsOutsideTheTable(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.remote.tab = remoteProcesses
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })

		size := gfx.Size{Width: 1100, Height: 780}
		wheel := host.windows[0].config.OnScroll
		if wheel == nil {
			t.Fatal("the tools window has no wheel handler")
		}
		bounds := remoteWindowListHit(t, w, size).Bounds
		w.ui.remote.rows = make([]remoteRow, 40)
		for index := range w.ui.remote.rows {
			w.ui.remote.rows[index] = remoteRow{
				key:   fmt.Sprintf("wheel-row-%02d", index),
				cells: [remoteMaxColumns]string{fmt.Sprintf("%d", index+1)},
			}
		}
		remoteWindowListHit(t, w, size)
		scroll := w.ui.remote.tableScroll
		if scroll == nil {
			t.Fatal("the tools table has no scroll state")
		}
		before := scroll.Offset
		if result := wheel(gfx.ScrollEvent{
			X: bounds.X + bounds.Width/2, Y: bounds.Y + min(bounds.Height/2, 40),
			DeltaY: 20, Precise: true, Viewport: size,
		}); !result.Handled || scroll.Offset <= before {
			t.Fatalf("the wheel over the table did not move it: %+v", result)
		}
		// The titlebar and the footer hold no scroll area: the event reaches the
		// window's handler from the page's fallback and has to come back.
		for _, point := range []gfx.Point{
			{X: size.Width / 2, Y: standaloneTitlebarHeight / 2},
			{X: size.Width / 2, Y: size.Height - 4},
		} {
			_ = wheel(gfx.ScrollEvent{X: point.X, Y: point.Y, DeltaY: 120, Viewport: size})
		}
	})
}

// The table's workspace surface belongs under its rows. It was an absolute
// slot, which the page paints after its flow children, so the surface covered
// the header and the rows the list had loaded.
func TestRemoteNativeWindowTableSurfacePaintsUnderItsRows(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		w.ui.remote.rows = []remoteRow{{key: "surface-row", cells: [remoteMaxColumns]string{"row-0"}}}

		size := gfx.Size{Width: 1100, Height: 780}
		var canvas gfx.Canvas
		w.paint(&canvas, size)
		var row gfx.Text
		found := false
		for _, text := range canvas.Texts() {
			if text.Value == "row-0" {
				row, found = text, true
				break
			}
		}
		if !found {
			t.Fatal("the loaded row was not painted")
		}
		list := remoteWindowListHit(t, w, size).Bounds
		surface := gfx.Rectangle{}
		covered := false
		for _, rect := range canvas.Rectangles() {
			if rect.Color != w.ui.pal.workspace || !rectContains(rect.Bounds, row.Bounds) {
				continue
			}
			// The page's own background also contains the row. The table's
			// surface is the smallest workspace rectangle under it, inset from
			// the window and containing the list.
			area := rect.Bounds.Width * rect.Bounds.Height
			if !covered || area < surface.Bounds.Width*surface.Bounds.Height {
				surface, covered = rect, true
			}
			if rect.Order > row.Order {
				t.Fatalf("a workspace surface at %+v is painted after the row it holds", rect.Bounds)
			}
		}
		if !covered || !rectContains(surface.Bounds, list) || surface.Bounds.Width >= size.Width || surface.Bounds.Height >= size.Height {
			t.Fatalf("the table has no surface of its own: %+v", surface.Bounds)
		}
	})
}

// rectContains reports whether inner lies within outer.
func rectContains(outer, inner gfx.Rect) bool {
	return outer.X <= inner.X && outer.Y <= inner.Y &&
		outer.X+outer.Width >= inner.X+inner.Width &&
		outer.Y+outer.Height >= inner.Y+inner.Height
}

// A click in the native window's table must select the row painted under the
// pointer even when a precise scroll stopped between two rows.
func TestRemoteNativeWindowRowHitTestFollowsPaintedRows(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })

		size := gfx.Size{Width: 1100, Height: 780}
		clickRemoteTabChoice(t, w, w.ui.remoteTabLabel(remoteContainers))
		host.until(t, func() bool { return !w.ui.remote.loading && w.ui.remote.tab == remoteContainers })
		w.ui.remote.rows = make([]remoteRow, 40)
		for index := range w.ui.remote.rows {
			w.ui.remote.rows[index] = remoteRow{
				key:   fmt.Sprintf("resource-%02d", index),
				cells: [remoteMaxColumns]string{fmt.Sprintf("resource-%02d", index)},
			}
		}
		var canvas gfx.Canvas
		w.paint(&canvas, size)
		rowHeight := w.ui.remote.tableRowHeight
		if rowHeight <= 0 {
			t.Fatal("the table has no row height")
		}
		scroll := w.ui.remote.tableScroll
		if scroll == nil || scroll.Max() <= 0 {
			t.Fatal("the container list has no scroll range")
		}
		// Stop more than half a row into the list: an offset that is not a
		// multiple of the row height, as a precise wheel or dragged scrollbar gives.
		scroll.ScrollTo(8*rowHeight + 2*rowHeight/3)
		canvas.Reset()
		w.paint(&canvas, size)
		label := "resource-09"
		id := w.ui.remote.lists[remoteContainers].RowID(9)
		hit, ok := hitByID(&canvas, id)
		if !ok {
			t.Fatalf("%q is not painted after scrolling", label)
		}
		var bounds gfx.Rect
		for _, painted := range canvas.Texts() {
			if painted.Value == label && pointInRect(painted.Bounds.X, painted.Bounds.Y, hit.Bounds) {
				bounds = painted.Bounds
				break
			}
		}
		if bounds.Width == 0 {
			t.Fatalf("%q is not painted on its row hit after scrolling", label)
		}
		canvas.BeginEventPass(id, gfx.ClickInfo{Clicks: 1})
		w.paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		if w.ui.remote.selected != label {
			t.Fatalf("clicking the painted %q selected %q", label, w.ui.remote.selected)
		}
	})
}

func TestRemoteNativeWindowContainerRowDoubleClickOpensDetails(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 2 })
		driver := nativeWindowDriver(t, host.windows[0].config)

		bounds := remoteWindowListHit(t, w, gfx.Size{Width: 1100, Height: 780}).Bounds
		x, y := bounds.X+bounds.Width/2, bounds.Y+w.ui.remote.tableRowHeight/2
		if err := driver.Click(x, y); err != nil {
			t.Fatal(err)
		}
		if w.ui.remote.containerDetails.open {
			t.Fatal("a single click opened native container details")
		}
		if w.ui.remote.selected != w.ui.remote.rows[0].key {
			t.Fatal("a single click did not select the native container")
		}
		if err := driver.DoubleClick(x, y); err != nil {
			t.Fatal(err)
		}
		if !w.ui.remote.containerDetails.open || w.ui.remote.containerDetails.container.Name != "web" {
			t.Fatalf("double-clicking a native container did not open its details: %+v", w.ui.remote.containerDetails)
		}
	})
}

func TestRemoteNativeWindowContainerContextMenuIncludesFooterActions(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 2 })
		driver := nativeWindowDriver(t, host.windows[0].config)
		actions, count := w.ui.remoteToolActions()

		bounds := remoteWindowListHit(t, w, gfx.Size{Width: 1100, Height: 780}).Bounds
		x, y := bounds.X+bounds.Width/2, bounds.Y+w.ui.remote.tableRowHeight/2
		if err := driver.ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
			t.Fatal(err)
		}
		if w.ui.remote.selected != w.ui.remote.rows[0].key {
			t.Fatal("right-click did not select the native container")
		}
		for _, action := range actions[:count] {
			found := false
			for _, hit := range driver.Snapshot().Hits {
				if hit.Label == action.Label && hit.Role == gfx.RoleMenuItem && !hit.Block {
					found = true
					break
				}
			}
			if action.ID == hitRemoteClose {
				if found {
					t.Error("native container context menu includes Close")
				}
				continue
			}
			if !found {
				t.Errorf("native container context menu lacks %q", action.Label)
			}
		}
		driverClick(t, driver, driverHit(t, driver, w.ui.messages.Tools.RemoteContainerDetails, gfx.RoleMenuItem))
		if !w.ui.remote.containerDetails.open || w.ui.remote.containerDetails.container.Name != "web" {
			t.Fatalf("native container context menu did not open details: selected=%q modal=%v details=%+v", w.ui.remote.selected, w.ui.modal, w.ui.remote.containerDetails)
		}
	})
}

// clickRemoteTabChoice clicks one of the remote tools window's tabs by label.
// The tab switch is a page Choice, so the click is applied in its event pass.
func clickRemoteTabChoice(t *testing.T, w *remoteToolsWindow, label string) {
	t.Helper()
	size := gfx.Size{Width: 1100, Height: 780}
	var canvas gfx.Canvas
	w.paint(&canvas, size)
	hit, ok := settingsChoiceIn(&canvas, label)
	if !ok {
		t.Fatalf("no remote tab labeled %q", label)
	}
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	w.paint(&canvas, size)
	canvas.EndEventPass()
}

// hitByLabel finds a page control by its accessible label and role.
func hitByLabelRole(canvas *gfx.Canvas, label string, role gfx.Role) (gfx.Hit, bool) {
	for _, hit := range canvas.Hits() {
		if hit.Label == label && hit.Role == role && !hit.Block {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// hitByLabelPrefix finds a page control whose accessible label starts with
// prefix: the auto-refresh control names itself with its current interval.
func hitByLabelPrefix(canvas *gfx.Canvas, prefix string, role gfx.Role) (gfx.Hit, bool) {
	for _, hit := range canvas.Hits() {
		if strings.HasPrefix(hit.Label, prefix) && hit.Role == role && !hit.Block {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// hitByLabelAny finds a page hit by label whatever its role.
func hitByLabelAny(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	for _, hit := range canvas.Hits() {
		if hit.Label == label && !hit.Block {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// hitByLabelRoleLast finds the last page control with label and role: a dialog
// button painted over the page's own.
func hitByLabelRoleLast(canvas *gfx.Canvas, label string, role gfx.Role) (gfx.Hit, bool) {
	for i := len(canvas.Hits()) - 1; i >= 0; i-- {
		hit := canvas.Hits()[i]
		if hit.Label == label && hit.Role == role && !hit.Block {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// dualLabelHit finds a page control by label in the last frame of a native
// window.
func dualLabelHit(t *testing.T, view *headless.Session, label string, role gfx.Role) gfx.Hit {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == label && hit.Role == role && !hit.Block {
			return hit
		}
	}
	for _, hit := range view.Snapshot().Hits {
		if strings.HasPrefix(hit.Label, label) && hit.Role == role && !hit.Block {
			return hit
		}
	}
	t.Fatalf("missing %v %q", role, label)
	return gfx.Hit{}
}

// clickPageControl delivers a click on a page control in the event pass and
// runs its deferred action, as the window runtime does.
func clickPageControl(t *testing.T, w *remoteToolsWindow, canvas *gfx.Canvas, label string, role gfx.Role, size gfx.Size) {
	t.Helper()
	hit, ok := hitByLabelRoleLast(canvas, label, role)
	if !ok {
		t.Fatalf("no page control labeled %q", label)
	}
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	w.paint(canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

// pointerPageControl delivers a pointer event to the page's control handlers.
func pointerPageControl(w *remoteToolsWindow, event gfx.PointerEvent) {
	w.config().OnPointer(event)
}

// remoteWindowListHit is the window's process/object List as painted at size.
func remoteWindowListHit(t *testing.T, w *remoteToolsWindow, size gfx.Size) gfx.Hit {
	t.Helper()
	var canvas gfx.Canvas
	w.paint(&canvas, size)
	hit, ok := hitByLabelRole(&canvas, w.ui.remoteTabLabel(w.ui.remote.tab), gfx.RoleListBox)
	if !ok {
		t.Fatalf("no table list labeled %q", w.ui.remoteTabLabel(w.ui.remote.tab))
	}
	return hit
}

// nativeWindowDriver runs a tools window's config in the app runtime, which is
// where hit testing, the press, and the click pass live. The paint helpers above
// deliver a click to a control by its identity, so they cannot see a base
// pointer handler swallow the press a page control needs.
func nativeWindowDriver(t *testing.T, config app.Config) *app.Driver {
	t.Helper()
	driver, err := app.NewDriver(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	return driver
}

// driverHit finds the page control a label and role name in the driver's frame.
func driverHit(t *testing.T, driver *app.Driver, label string, role gfx.Role) gfx.Hit {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == label && hit.Role == role && !hit.Block {
			return hit
		}
	}
	t.Fatalf("missing %v %q", role, label)
	return gfx.Hit{}
}

// driverHitPrefix finds the page control whose label starts with prefix.
func driverHitPrefix(t *testing.T, driver *app.Driver, prefix string, role gfx.Role) gfx.Hit {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if strings.HasPrefix(hit.Label, prefix) && hit.Role == role && !hit.Block {
			return hit
		}
	}
	t.Fatalf("missing %v with prefix %q", role, prefix)
	return gfx.Hit{}
}

// driverClick clicks the center of a hit, as the pointer would.
func driverClick(t *testing.T, driver *app.Driver, hit gfx.Hit) {
	t.Helper()
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
}

// TestRemoteNativeWindowProcessDetailsTakesPointerAndKeys holds the details
// dialog's own dismiss targets live through the real input path: its Close
// button, its corner close, a press on the scrim, and the key activation of the
// focused button. A press the window's base pointer handler swallows never
// reaches the page's click pass, which leaves the dialog impossible to close
// except by the native titlebar.
func TestRemoteNativeWindowProcessDetailsTakesPointerAndKeys(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.remote.tab = remoteProcesses
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		driver := nativeWindowDriver(t, host.windows[0].config)

		bounds := remoteWindowListHit(t, w, gfx.Size{Width: 1100, Height: 780}).Bounds
		x, y := bounds.X+bounds.Width/2, bounds.Y+w.ui.remote.tableRowHeight/2
		open := func() {
			t.Helper()
			if err := driver.Click(x, y); err != nil {
				t.Fatal(err)
			}
			if !w.ui.remote.processDetails.open {
				t.Fatal("a single click on a process row did not open its details")
			}
			if w.ui.remote.selected != w.ui.remote.rows[0].key {
				t.Fatal("a single click did not select the native process")
			}
		}

		open()
		driverClick(t, driver, driverHit(t, driver, w.ui.messages.Tools.RemoteClose, gfx.RoleButton))
		if w.ui.remote.processDetails.open {
			t.Fatal("the pointer did not reach the details' Close button")
		}

		open()
		if err := driver.Key(gfx.KeyEnter, 0); err != nil {
			t.Fatal(err)
		}
		if w.ui.remote.processDetails.open {
			t.Fatal("Enter did not activate the focused Close button")
		}

		open()
		var corner gfx.Hit
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == hitRemoteProcessDetailsClose {
				corner = hit
			}
		}
		if corner.ID.IsZero() {
			t.Fatal("the details dialog has no corner close")
		}
		driverClick(t, driver, corner)
		if w.ui.remote.processDetails.open {
			t.Fatal("the corner close did not take the click")
		}

		// A Dialog keeps its surface 16 pixels inside the frame, so this point is
		// the scrim whatever the viewport and the text metrics are.
		open()
		if err := driver.Click(8, 8); err != nil {
			t.Fatal(err)
		}
		if w.ui.remote.processDetails.open {
			t.Fatal("a press on the scrim did not dismiss the details")
		}

		if err := driver.ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
			t.Fatal(err)
		}
		driverClick(t, driver, driverHit(t, driver, w.ui.messages.Tools.RemoteProcessDetails, gfx.RoleMenuItem))
		if !w.ui.remote.processDetails.open || w.ui.remote.processDetails.process.PID != 2211 {
			t.Fatal("the process context menu did not open the selected process")
		}
	})
}

// TestRemoteToolbarRefreshPressDoesNotShowTheKeyboardRing: a press on the toolbar's
// refresh button moves pointer focus onto it, which is not a keyboard focus. The
// halo belongs to the keyboard, so the press must leave the button quiet.
func TestRemoteToolbarRefreshPressDoesNotShowTheKeyboardRing(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		driver := nativeWindowDriver(t, host.windows[0].config)
		refresh := driverHit(t, driver, w.ui.messages.Tools.RemoteRefresh, gfx.RoleButton)
		driverClick(t, driver, refresh)
		host.until(t, func() bool { return !w.ui.remote.loading })
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		snapshot := driver.Snapshot()
		if snapshot.Focused != refresh.ID {
			t.Fatalf("a press on the refresh button focused %v, want %v", snapshot.Focused, refresh.ID)
		}
		halo := components.ButtonRecipe(w.ui.Theme(), components.ButtonGhost, gfx.State{FocusVisible: true}).Ring
		for _, primitive := range snapshot.Primitives {
			if primitive.Color == halo {
				t.Fatalf("the pressed refresh button paints the keyboard's focus ring: %+v", primitive)
			}
		}
	})
}

// TestRemoteNativeWindowMenusAndFormsTakePointer holds the window's other
// overlays live through the real input path: an interval menu opened from its
// control, and the confirmation a footer action opens.
func TestRemoteNativeWindowMenusAndFormsTakePointer(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		useTestApplication(state, application)
		state.remote.tab = remoteProcesses
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		driver := nativeWindowDriver(t, host.windows[0].config)

		driverClick(t, driver, driverHitPrefix(t, driver, w.ui.remoteAutoAccessibleLabel(), gfx.RoleButton))
		if !w.ui.remote.auto.open {
			t.Fatal("a press on the auto-refresh control did not open its menu")
		}
		driverClick(t, driver, driverHit(t, driver, w.ui.messages.Tools.RemoteAutoStart, gfx.RoleMenuItem))
		if w.ui.remote.auto.open {
			t.Fatal("a press on a menu item did not close the menu")
		}

		selectRemoteToolsWindowRow(w, 0)
		driverClick(t, driver, driverHit(t, driver, w.ui.messages.Tools.RemoteForceKill, gfx.RoleButton))
		if w.ui.modal != modalForm {
			t.Fatal("a press on Force kill did not open its confirmation")
		}
		driverClick(t, driver, driverHit(t, driver, w.ui.messages.Cancel, gfx.RoleButton))
		if w.ui.modal != modalRemoteTools {
			t.Fatal("the pointer did not reach the confirmation's Cancel button")
		}
	})
}

func TestRemoteNativeWindowDialogsArePageControls(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{containers: containerFixture}
		fake.mu.Lock()
		fake.runCommand = server.run
		fake.mu.Unlock()
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		session.conn = &sudoRunnerTestConn{fakeConn: fake, run: server.run}
		useTestApplication(state, application)
		state.remote.tab = remoteProcesses
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })

		size := gfx.Size{Width: 1100, Height: 780}
		var canvas gfx.Canvas
		w.paint(&canvas, size)
		if _, ok := hitByLabelRole(&canvas, w.ui.messages.Tools.RemoteTabProcesses, gfx.RoleListBox); !ok {
			t.Fatal("the process table is not a page control")
		}
		id := w.ui.remote.lists[remoteProcesses].RowID(0)
		canvas.BeginEventPass(id, gfx.ClickInfo{Clicks: 2})
		w.paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		if !w.ui.remote.processDetails.open {
			t.Fatal("the table control's press did not open the process details dialog")
		}
		canvas.Reset()
		w.paint(&canvas, size)
		if !remoteCanvasHasText(&canvas, w.ui.remote.processDetails.process.Command) {
			t.Fatal("the process details body is not painted in its dialog slot")
		}
		closeHit, ok := hitByLabelRoleLast(&canvas, w.ui.messages.Tools.RemoteClose, gfx.RoleButton)
		if !ok {
			t.Fatal("the process details dialog has no page Close button")
		}
		if canvas.FocusRequest() != closeHit.ID {
			t.Fatalf("the process details dialog did not request focus on its page Close button: %v", canvas.FocusRequest())
		}
		clickPageControl(t, w, &canvas, w.ui.messages.Tools.RemoteClose, gfx.RoleButton, size)
		if w.ui.remote.processDetails.open {
			t.Fatal("the dialog's page Close button did not close it")
		}

		state.Click(hitContainerToolsOpen)
		cw := state.remoteWindows[len(state.remoteWindows)-1]
		host.until(t, func() bool { return !cw.ui.remote.loading && cw.ui.remote.tab == remoteContainers })
		canvas.Reset()
		cw.paint(&canvas, size)
		if _, ok := hitByLabelRole(&canvas, cw.ui.messages.Tools.RemoteTabContainers, gfx.RoleListBox); !ok {
			t.Fatal("the container table is not a page control")
		}
		selectRemoteToolsWindowRow(cw, 0)
		clickPageControl(t, cw, &canvas, cw.ui.messages.Tools.RemoteContainerDetails, gfx.RoleButton, size)
		if !cw.ui.remote.containerDetails.open {
			t.Fatal("the container details page button did not open its dialog")
		}
		canvas.Reset()
		cw.paint(&canvas, size)
		if !remoteCanvasHasText(&canvas, cw.ui.remote.containerDetails.container.Name) {
			t.Fatal("the container details body is not painted in its dialog slot")
		}
		clickPageControl(t, cw, &canvas, cw.ui.messages.Tools.RemoteClose, gfx.RoleButton, size)
		if cw.ui.remote.containerDetails.open {
			t.Fatal("the container details dialog's page Close button did not close it")
		}

		w.act(hitRemoteSudo)
		if w.ui.modal != modalSudoSFTP {
			t.Fatal("sudo did not open its dialog")
		}
		canvas.Reset()
		w.paint(&canvas, size)
		if _, ok := hitByID(&canvas, hitSudoSFTPPassword); !ok {
			t.Fatal("the sudo dialog's page field is not painted")
		}
		clickPageControl(t, w, &canvas, w.ui.messages.Cancel, gfx.RoleButton, size)
		if w.ui.modal != modalRemoteTools {
			t.Fatal("the sudo dialog's page Cancel button did not return to the tools")
		}
	})
}

// Post queues the work for the test's goroutine, as the application runs it on
// the loop after the handler that asked for it: work run at once, from the
// goroutine that built it, can land before that handler has returned.
func (h *remoteWindowHost) Post(fn func()) {
	if fn != nil {
		h.mu.Lock()
		h.posted = append(h.posted, fn)
		h.mu.Unlock()
	}
}

func (h *remoteWindowHost) drain() {
	for {
		h.mu.Lock()
		if len(h.posted) == 0 {
			h.mu.Unlock()
			return
		}
		fn := h.posted[0]
		h.posted = h.posted[1:]
		h.mu.Unlock()
		fn()
	}
}

// A reading that finishes asks the tools window for a frame. The application's
// delivery runs the update without waking any window, so without that the
// finished list stayed behind "Reading from the server" until the next pointer
// move or key.
func TestARemoteToolsWindowRepaintsWhenItsReadingFinishes(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		useTestApplication(state, application)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		state.openRemoteToolsWindowTab(source, remoteContainers, true)
		if len(state.remoteWindows) != 1 {
			t.Fatal("tools window did not open")
		}
		w := state.remoteWindows[0]
		var mu sync.Mutex
		frames := 0
		w.invalidate = func() {
			mu.Lock()
			frames++
			mu.Unlock()
		}
		asked := func() int {
			mu.Lock()
			defer mu.Unlock()
			return frames
		}
		host.until(t, func() bool { return !w.ui.remote.loading })
		if asked() == 0 || len(w.ui.remote.containers) == 0 {
			t.Fatalf("the finished container list asked for %d frames (%d containers)", asked(), len(w.ui.remote.containers))
		}
		before := asked()
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabNetworks)
		host.until(t, func() bool { return !w.ui.remote.loading })
		if asked() == before {
			t.Fatal("the finished network list asked for no frame")
		}
	})
}

// A container shell opened from the tools window says which container it is
// in, under its terminal, and an exit from the shell goes back to the window it
// came from rather than leaving the user at the terminal behind it.
func TestAContainerShellNamesItsContainerAndGoesBackToTheToolsOnExit(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		world, options := newSharingWorld(t)
		options.OpenContentWindow = application.OpenContentWindow
		options.Post = func(fn func()) { application.Delivery().Post(fn) }
		state := newTestState(t, options)
		original := world.connectFirst(t, state)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true
		server := &remoteServer{}
		original.mu.Lock()
		original.runCommand = server.run
		original.mu.Unlock()
		state.openRemoteTools(source)
		w := state.remoteWindows[0]
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading })
		state.containerShellMode = containerShellBash
		selectRemoteToolsWindowRow(w, 0)
		name := w.ui.remote.containers[0].Name
		w.act(hitRemoteShell)
		host.until(t, func() bool { return !w.ui.remote.loading && len(state.sessions) == 2 })
		if w.ui.remote.status != "" {
			t.Fatalf("the tools window still says %q after the shell opened", w.ui.remote.status)
		}
		shell := &state.sessions[1]
		if shell.containerName != name || shell.containerTools != w {
			t.Fatalf("container tab name = %q, from the tools window: %v", shell.containerName, shell.containerTools == w)
		}
		if chrome, _ := state.terminalChromeForSession(shell.ID); chrome.bottom != containerBarHeight {
			t.Fatalf("container tab keeps %v under its terminal, want the container strip", chrome.bottom)
		}
		if chrome, _ := state.terminalChromeForSession(source.ID); chrome.bottom != 0 {
			t.Fatal("the host's own terminal shows a container strip")
		}
		// The strip takes its height from the terminal, so the grid and the PTY
		// it sizes lose those rows rather than drawing under it.
		shellChrome, _ := state.terminalChromeForSession(shell.ID)
		hostChrome, _ := state.terminalChromeForSession(source.ID)
		bounds, pad := gfx.Rect{Width: 800, Height: 600}, padNormal.padding()
		withStrip := terminalPaneGeometry(bounds, 8, 16, shellChrome, pad)
		without := terminalPaneGeometry(bounds, 8, 16, hostChrome, pad)
		if withStrip.area.Height != without.area.Height-containerBarHeight {
			t.Fatalf("the container tab's grid is %v high, want %v less than the host's %v", withStrip.area.Height, containerBarHeight, without.area.Height)
		}
		if withStrip.area.Y+withStrip.area.Height > bounds.Height-containerBarHeight {
			t.Fatal("the container tab's grid runs under its strip")
		}
		if wantRows := max(int((bounds.Height-containerBarHeight-pad.top-pad.bottom)/16), minTerminalRows) - shellChrome.bottomRows; withStrip.rows != wantRows || withStrip.rows >= without.rows {
			t.Fatalf("the container tab has %d rows, want %d, fewer than the host's %d", withStrip.rows, wantRows, without.rows)
		}
		if state.activeSessionID != shell.ID {
			t.Fatal("the container shell did not open in front")
		}
		shows := host.windows[0].shows
		state.closeEndedSession(shell.ID)
		if len(state.sessions) != 1 {
			t.Fatal("the ended container tab did not close")
		}
		if host.windows[0].shows != shows+1 {
			t.Fatal("an exit from the container shell did not bring the tools window back")
		}
	})
}

// A container shell that ends in a tab the user has left, with another tab in
// front, closes without bringing its tools window, or the application, up.
func TestAContainerShellEndingBehindAnotherTabLeavesTheToolsWindowAlone(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		world, options := newSharingWorld(t)
		options.OpenContentWindow = application.OpenContentWindow
		options.Post = func(fn func()) { application.Delivery().Post(fn) }
		state := newTestState(t, options)
		original := world.connectFirst(t, state)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true
		server := &remoteServer{}
		original.mu.Lock()
		original.runCommand = server.run
		original.mu.Unlock()
		state.openRemoteTools(source)
		w := state.remoteWindows[0]
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading })
		state.containerShellMode = containerShellBash
		selectRemoteToolsWindowRow(w, 0)
		w.act(hitRemoteShell)
		host.until(t, func() bool { return !w.ui.remote.loading && len(state.sessions) == 2 })
		shell := &state.sessions[1]
		shellID, sourceID := shell.ID, source.ID
		if shell.containerTools != w {
			t.Fatal("the container shell does not know its tools window")
		}
		if !state.ActivatePane(sourceID) || state.activeSessionID != sourceID {
			t.Fatal("the host's terminal did not come to the front")
		}
		shows := host.windows[0].shows
		state.closeEndedSession(shellID)
		if len(state.sessions) != 1 {
			t.Fatal("the ended container tab did not close")
		}
		if host.windows[0].shows != shows {
			t.Fatal("a container shell ending behind another tab brought the tools window up")
		}
	})
}

// A container shell that ends in front while the user is in another
// application closes without bringing its tools window, or the application,
// forward over what the user is doing.
func TestAContainerShellEndingWhileTheAppIsInTheBackgroundLeavesTheToolsWindowAlone(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		world, options := newSharingWorld(t)
		options.OpenContentWindow = application.OpenContentWindow
		options.Post = func(fn func()) { application.Delivery().Post(fn) }
		state := newTestState(t, options)
		original := world.connectFirst(t, state)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true
		server := &remoteServer{}
		original.mu.Lock()
		original.runCommand = server.run
		original.mu.Unlock()
		state.openRemoteTools(source)
		w := state.remoteWindows[0]
		clickRemoteTabChoice(t, w, w.owner.messages.Tools.RemoteTabContainers)
		host.until(t, func() bool { return !w.ui.remote.loading })
		state.containerShellMode = containerShellBash
		selectRemoteToolsWindowRow(w, 0)
		w.act(hitRemoteShell)
		host.until(t, func() bool { return !w.ui.remote.loading && len(state.sessions) == 2 })
		shellID := state.sessions[1].ID
		if state.activeSessionID != shellID {
			t.Fatal("the container shell did not open in front")
		}
		state.windowInactive = true
		shows := host.windows[0].shows
		state.closeEndedSession(shellID)
		if len(state.sessions) != 1 {
			t.Fatal("the ended container tab did not close")
		}
		if host.windows[0].shows != shows {
			t.Fatal("a container shell ending while the app was in the background brought the tools window up")
		}
	})
}

// A command tab that is no container shell has no container strip.
func TestACommandTabHasNoContainerStrip(t *testing.T) {
	listing := muxTwoSessions
	state, _, source := muxSharedHost(t, &listing)
	if err := state.openCommandTab(source, "top", "top"); err != nil {
		t.Fatal(err)
	}
	session := &state.sessions[len(state.sessions)-1]
	if session.containerName != "" || session.containerTools != nil {
		t.Fatalf("a plain command tab took container %q", session.containerName)
	}
}
