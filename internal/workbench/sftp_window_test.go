package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/sftpclient"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

type sftpNativeHost struct {
	windows []*sftpNativeWindow
	scale   float64
	// loop makes Post queue its work for drain, which the test calls from its
	// own goroutine as an event loop runs posted work on its thread; without
	// it, Post runs the work at once, on the goroutine that posts.
	loop   bool
	mu     sync.Mutex
	posted []func()
	// referenceText lays the window out with the reference text metrics, which
	// a paint golden needs so its snapshot does not depend on the platform's
	// font engine.
	referenceText bool
}
type sftpNativeWindow struct {
	config app.Config
	view   *headless.Session
	closed func()
	done   bool
	shows  int
}

func (h *sftpNativeHost) OpenWindow(config app.Config, canvas *gfx.Canvas, closed func()) (app.WindowControl, error) {
	view, err := headless.Open(config, canvas, headless.Options{Scale: h.scale, ReferenceText: h.referenceText})
	if err != nil {
		return nil, err
	}
	w := &sftpNativeWindow{config: config, view: view, closed: closed}
	h.windows = append(h.windows, w)
	return w, nil
}
func (h *sftpNativeHost) AddStatusItem(app.StatusItemConfig) (app.StatusItemControl, error) {
	return nil, errors.New("not used")
}
func (h *sftpNativeHost) SetDockBadge(string) {}
func (h *sftpNativeHost) SetProgress(float32) {}

func (h *sftpNativeHost) Quit() {
	for _, w := range h.windows {
		w.Close()
	}
}
func (w *sftpNativeWindow) Close() {
	if !w.done {
		w.done = true
		w.view.Close()
		w.closed()
	}
}
func (w *sftpNativeWindow) Hide()                   {}
func (w *sftpNativeWindow) Show()                   { w.shows++ }
func (w *sftpNativeWindow) Frame() (gfx.Rect, bool) { return gfx.Rect{Width: 1200, Height: 800}, true }

func dualSFTPFixture(t *testing.T, scale float64) (*State, *sftpWindow, *workbenchSFTPRemote, *sftpNativeHost, string) {
	t.Helper()
	return dualSFTPFixtureWith(t, scale, false)
}

// dualSFTPReferenceFixture is dualSFTPFixture over the reference text metrics,
// for a golden that must not depend on the platform's font engine.
func dualSFTPReferenceFixture(t *testing.T, scale float64) (*State, *sftpWindow, *workbenchSFTPRemote, *sftpNativeHost, string) {
	t.Helper()
	return dualSFTPFixtureWith(t, scale, true)
}

func dualSFTPFixtureWith(t *testing.T, scale float64, referenceText bool) (*State, *sftpWindow, *workbenchSFTPRemote, *sftpNativeHost, string) {
	t.Helper()
	state, source, _, remote := openTestSFTP(t)
	host := &sftpNativeHost{scale: scale, referenceText: referenceText}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })
	var w *sftpWindow
	if err := app.RunApplication(func(application *app.Application) error {
		useTestApplication(state, application)
		var invalidator app.Invalidator
		cfg := state.WindowConfig(app.Config{
			Title: "Motty SFTP Workspace", Width: 1200, Height: 800, Tree: Tree(),
			Invalidator: &invalidator,
			Paint:       state.Paint, OnWake: state.Wake, OnPointer: state.Pointer,
			OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
			OnFileDrop: state.FileDrop, TextInput: state.SFTPTabInput,
		})
		if _, err := application.OpenWindow(cfg, nil); err != nil {
			return err
		}
		state.options.Invalidate = invalidator.Invalidate
		state.openSFTPWindow(source)
		w = state.sftpWorkspace
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w == nil {
		t.Fatal("no sftp workspace")
	}
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "中文上传.yml"), []byte("name: 中文\n"), 0600); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(localDir, "destination"), 0700)
	os.Mkdir(filepath.Join(localDir, "tree"), 0700)
	os.WriteFile(filepath.Join(localDir, "tree", "leaf.txt"), []byte("nested file"), 0600)
	w.navigate(true, localDir)
	dualWait(t, state, w, host.windows[0].view, func() bool {
		return !w.testRemoteView().busy && len(w.testRemoteView().rows) == 2 && w.folder(true).path == localDir
	})
	return state, w, remote, host, localDir
}

func dualWait(t *testing.T, state *State, w *sftpWindow, view *headless.Session, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		if done() {
			view.Rest()
			return
		}
		time.Sleep(time.Millisecond)
	}
	rv := w.testRemoteView()
	if rv != nil {
		t.Fatalf("dual pane did not settle: busy=%t status=%s error=%s", rv.busy, rv.status.text, rv.errorText)
	}
	t.Fatal("dual pane did not settle")
}

func dualRow(t *testing.T, w *sftpWindow, local bool, name string) gfx.ID {
	t.Helper()
	for i, row := range w.folder(local).rows {
		if row.entry.Name == name {
			return sftpWindowRows[sideIndex(local)].At(i)
		}
	}
	t.Fatal("missing row", name)
	return gfx.ID{}
}
func dualHit(t *testing.T, view *headless.Session, id gfx.ID) gfx.Rect {
	t.Helper()
	for _, h := range view.Snapshot().Hits {
		if h.ID == id && !h.Block {
			return h.Bounds
		}
	}

	for side, scope := range sftpWindowRows {
		index, ok := id.In(scope)
		if !ok {
			continue
		}
		if listScope := sftpWindowListRows[side]; !listScope.IsZero() {
			want := listScope.At(index)
			for _, h := range view.Snapshot().Hits {
				if h.ID == want && !h.Block {
					return h.Bounds
				}
			}
		}
	}
	t.Fatal("missing hit", id)
	return gfx.Rect{}
}
func dualDrag(t *testing.T, view *headless.Session, source, target gfx.Rect) {
	t.Helper()
	x, y := source.X+30, source.Y+source.Height/2
	for _, step := range []func() error{func() error { return view.Press(x, y) }, func() error { return view.Move(x+10, y+2) }, func() error { return view.Move(target.X+30, target.Y+target.Height/2) }, func() error { return view.Release(target.X+30, target.Y+target.Height/2) }} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
}

type selectiveStalledSFTPRemote struct {
	*workbenchSFTPRemote
	stalledName         string
	opened, release     chan struct{}
	openOnce, closeOnce sync.Once
}

func (r *selectiveStalledSFTPRemote) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	if strings.Contains(name, r.stalledName) && flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		r.openOnce.Do(func() { close(r.opened) })
		<-r.release
	}
	return r.workbenchSFTPRemote.OpenTransferFile(name, flags)
}

func (r *selectiveStalledSFTPRemote) Close() error {
	r.closeOnce.Do(func() { close(r.release) })
	return nil
}

type stalledSFTPRemote struct {
	*workbenchSFTPRemote
	opened, release     chan struct{}
	openOnce, closeOnce sync.Once
}

func (r *stalledSFTPRemote) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		r.openOnce.Do(func() { close(r.opened) })
		<-r.release
		return nil, os.ErrClosed
	}
	return r.workbenchSFTPRemote.OpenTransferFile(name, flags)
}
func (r *stalledSFTPRemote) Close() error { r.closeOnce.Do(func() { close(r.release) }); return nil }

// queueHitPainted reports whether a queue control is in the last paint.
func queueHitPainted(view *headless.Session, id gfx.ID) bool {
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id && !hit.Block {
			return true
		}
	}
	return false
}

func sftpWindowRowIndex(t *testing.T, w *sftpWindow, local bool, name string) int {
	t.Helper()
	for i, row := range w.folder(local).rows {
		if row.entry.Name == name {
			return i
		}
	}
	t.Fatal("missing row", name)
	return -1
}

func sftpWindowPrimaryModifier() string {
	if runtime.GOOS == "darwin" {
		return "cmd"
	}
	return "ctrl"
}

func (h *sftpNativeHost) Post(fn func()) {
	if fn == nil {
		return
	}
	if !h.loop {
		fn()
		return
	}
	h.mu.Lock()
	h.posted = append(h.posted, fn)
	h.mu.Unlock()
}

// drain runs the work Post queued, on the calling goroutine, until none waits.
func (h *sftpNativeHost) drain() {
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

// snapshotMenuHit is the painted row of an open page menu named label.
func snapshotMenuHit(view *headless.Session, label string) (gfx.Hit, bool) {
	if label == "" {
		return gfx.Hit{}, false
	}
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && strings.HasPrefix(hit.Label, label) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// dualHitLabel is dualHit for a page menu row, which the page names by its label.
func dualHitLabel(t *testing.T, view *headless.Session, label string) gfx.Rect {
	t.Helper()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	hit, ok := snapshotMenuHit(view, label)
	if !ok {
		t.Fatalf("no menu row named %q is painted", label)
	}
	return hit.Bounds
}

// dualClickMenuLabel clicks the painted row of an open page menu named label,
// as a user does.
func dualClickMenuLabel(t *testing.T, view *headless.Session, label string) {
	t.Helper()

	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	hit, ok := snapshotMenuHit(view, label)
	if !ok {
		var labels []string
		for _, h := range view.Snapshot().Hits {
			if h.Role == gfx.RoleMenuItem {
				labels = append(labels, h.Label)
			}
		}
		t.Fatalf("no menu row named %q is painted; have %q", label, labels)
	}
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
}

// menuRowsLabel is the label of the row a menu would paint for id.
func menuRowsLabel(rows menuRows, id gfx.ID) (string, bool) {
	for index := range rows.count {
		entry := rows.entry(index)
		if entry.separator || entry.content != nil {
			continue
		}
		if entry.item.ID == id {
			return entry.item.Label, true
		}
	}
	return "", false
}

// windowMenuRowLabel is the label of the file list's context menu row for id.
func (w *sftpWindow) windowMenuRowLabel(id gfx.ID) string {
	label, _ := menuRowsLabel(w.windowMenuRows(), id)
	return label
}

// headerMenuRowLabel is the label of one pane's More menu row for id.
func (w *sftpWindow) headerMenuRowLabel(side int, id gfx.ID) string {
	label, _ := menuRowsLabel(w.headerMenuRows(side, w.ui.panes[side].bounds.Width), id)
	return label
}

// panelMenuRowLabel is the label of the docked panel's More menu row for id.
func (state *State) panelMenuRowLabel(view *sftpView, id gfx.ID) string {
	label, _ := menuRowsLabel(state.panelHeaderMenuRows(view.active(), view), id)
	return label
}

// canvasMenuHit is the painted row of an open page menu named label.
func canvasMenuHit(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	if label == "" {
		return gfx.Hit{}, false
	}
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && strings.HasPrefix(hit.Label, label) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}
