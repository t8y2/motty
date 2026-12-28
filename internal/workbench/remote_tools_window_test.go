package workbench

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

type remoteWindowHost struct {
	windows []*remoteNativeWindow
	mu      sync.Mutex
	posted  []func()
	// acceptTopmost makes windows opened by this host accept an always-on-top
	// request, like a platform that can keep the level. It is off by default:
	// the headless host cannot keep a window above others, so a pin click comes
	// back unpinned.
	acceptTopmost bool
}
type remoteNativeWindow struct {
	config        app.Config
	closed        func()
	done          bool
	shows         int
	moves         int
	edges         []app.WindowEdge
	acceptTopmost bool
	topmost       bool
}

// SetAlwaysOnTop accepts or rejects the level according to the host's
// acceptTopmost flag, and records the request as the native host would.
func (w *remoteNativeWindow) SetAlwaysOnTop(enabled bool) error {
	if !w.acceptTopmost {
		return app.ErrUnsupported
	}
	w.topmost = enabled
	return nil
}

func (w *remoteNativeWindow) BeginMove() error {
	w.moves++
	return nil
}

func (w *remoteNativeWindow) BeginResize(edge app.WindowEdge) error {
	w.edges = append(w.edges, edge)
	return nil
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
	w := &remoteNativeWindow{config: config, closed: closed, acceptTopmost: h.acceptTopmost}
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

// rectContains reports whether inner lies within outer.
func rectContains(outer, inner gfx.Rect) bool {
	return outer.X <= inner.X && outer.Y <= inner.Y &&
		outer.X+outer.Width >= inner.X+inner.Width &&
		outer.Y+outer.Height >= inner.Y+inner.Height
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
		world.lentSFTP = &workbenchSFTPRemote{cwd: "/home/test"}
		container := w.ui.remote.containers[0]
		name := container.Name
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
		configureContainerFake(t, world.shared[0])
		state.Click(hitSFTPOpen)
		if location := shell.filesContainer; location == nil || location.id != container.ID || location.name != name {
			t.Fatalf("the shell's file panel opened %v, want container %s", location, container.ID)
		}
		waitSFTP(t, state, shell, func(view *sftpView) bool {
			return view.container && !view.busy && view.path == "/" && len(view.rows) == 2
		})
		if !state.switchSessionContainer(shell, nil) || shell.files == nil || shell.files.container {
			t.Fatal("switching back to host files reopened the container")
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
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	if err := state.openCommandTab(source, "top", "top"); err != nil {
		t.Fatal(err)
	}
	session := &state.sessions[len(state.sessions)-1]
	if session.containerName != "" || session.containerTools != nil {
		t.Fatalf("a plain command tab took container %q", session.containerName)
	}
}
