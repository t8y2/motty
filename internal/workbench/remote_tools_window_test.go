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
