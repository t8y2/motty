package workbench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/kvm"
	"motty/internal/sshconn"
)

var kvmWindowSeq atomic.Uint32

const (
	kvmWindowDefaultWidth  = 920
	kvmWindowDefaultHeight = 660
	kvmWindowMinWidth      = 740
	kvmWindowMinHeight     = 510
)

// All presentation state belongs to the UI thread. Workers borrow only the
// original connection, never the current tab or an address into sessions.
type kvmWindow struct {
	owner         *State
	group         *Group
	conn          Connection
	subtitle      string
	window        *app.ContentWindow
	ctx           context.Context
	cancel        context.CancelFunc
	busy, writing bool
	err           error
	notice        string
	rows          []kvm.VM
	selected      *kvm.VM
	resources     map[string]*kvmListResources
	info          map[string]kvmRowInfo
	filtered      []kvm.VM
	list          ui.ListState
	search        ui.Field
	query         string
	filter        int
	confirm       string
	confirmVM     *kvm.VM
	pending       func()
	columnWidths  [kvmColumnCount]float32
	columnResize  kvmColumnResize
}

// kvmRowInfo holds the read-only network and disk details for a list row.
type kvmRowInfo struct {
	Networks []kvm.Network
	Disks    []kvm.Disk
	baseline kvm.Config
}

func kvmRowKey(vm kvm.VM) string { return vm.Source + ":" + vm.ID }

func (s *State) kvmHost(session *Session) bool {
	return s.options.OpenContentWindow != nil && session != nil && session.hasServer() && !session.interactiveOnlySession() && !session.unprobedGateway() && commandSystem(session) != sshconn.SystemWindows
}

func kvmWindowOwners(state *State) []*State {
	owners := []*State{state}
	if group := state.options.Group; group != nil {
		group.mu.Lock()
		owners = append(owners, group.members...)
		group.mu.Unlock()
	}
	return owners
}

func (s *State) openKVMWindow(session *Session) {
	if !s.kvmHost(session) || !s.remoteToolsOffered(session) || s.options.Post == nil {
		return
	}
	for _, owner := range kvmWindowOwners(s) {
		for _, w := range owner.kvmWindows {
			if w.conn == session.conn {
				w.bind(s, session)
				if w.window != nil {
					w.window.Show()
				}
				return
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &kvmWindow{owner: s, group: s.options.Group, conn: session.conn, subtitle: session.Title + " · " + session.Address, ctx: ctx, cancel: cancel}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: fmt.Sprintf("kvm-%d", kvmWindowSeq.Add(1)), Theme: &s.theme, EditMenu: &s.editMenu, View: w.declare})
	title := s.messages.KVM.Title
	width, height, origin := s.kvmWindowBounds()
	cfg := desktop.Configure(page, app.Config{
		Title: title + " · " + w.subtitle, Icon: s.WindowIcon(), Width: width, Height: height, Origin: origin,
		MinWidth: kvmWindowMinWidth, MinHeight: kvmWindowMinHeight,
		WindowMode: app.WindowCustomTitlebar, TitlebarHeight: standaloneTitlebarHeight, WindowControls: s.WindowControlsStyle,
		ClearColor: windowClearColor(s.pal.workspace), OnClosed: w.dispose, OnCloseRequest: w.requestClose,
		OnFrameChange: func(frame gfx.Rect) {
			if w.owner != nil {
				w.owner.rememberKVMWindowFrame(frame)
			}
		},
	})
	window, err := s.options.OpenContentWindow(cfg, nil)
	if err != nil {
		page.Close()
		cancel()
		s.fileNotices.show(title, err.Error(), components.ToastError)
		return
	}
	if window.Closed() {
		cancel()
		return
	}
	w.window = window
	s.kvmWindows = append(s.kvmWindows, w)
	window.Show()
	w.refresh()
}

func validateKVMWindowFrame(frame gfx.Rect) (gfx.Rect, bool) {
	if !finiteFloat32(frame.X) || !finiteFloat32(frame.Y) || !finiteFloat32(frame.Width) || !finiteFloat32(frame.Height) {
		return gfx.Rect{}, false
	}
	if frame.Width < kvmWindowMinWidth || frame.Height < kvmWindowMinHeight ||
		frame.Width > moduleFrameMaxSize || frame.Height > moduleFrameMaxSize {
		return gfx.Rect{}, false
	}
	if frame.X < -moduleFrameMaxCoord || frame.X > moduleFrameMaxCoord ||
		frame.Y < -moduleFrameMaxCoord || frame.Y > moduleFrameMaxCoord {
		return gfx.Rect{}, false
	}
	return frame, true
}

func (state *State) rememberKVMWindowFrame(frame gfx.Rect) {
	if state == nil || state.closed {
		return
	}
	frame, ok := validateKVMWindowFrame(frame)
	if !ok {
		return
	}
	if state.moduleWindows.hasKVMFrame && state.moduleWindows.kvmFrame == frame {
		return
	}
	state.moduleWindows.kvmFrame = frame
	state.moduleWindows.hasKVMFrame = true
	state.scheduleWindowFrameSave()
}

// kvmWindowBounds returns the saved KVM window size and position, falling back
// to the default size when no usable frame was stored.
func (state *State) kvmWindowBounds() (width, height int, origin *gfx.Point) {
	width, height = kvmWindowDefaultWidth, kvmWindowDefaultHeight
	if state == nil || !state.moduleWindows.hasKVMFrame {
		return width, height, nil
	}
	saved, ok := validateKVMWindowFrame(state.moduleWindows.kvmFrame)
	if !ok {
		return width, height, nil
	}
	width, height = int(saved.Width+0.5), int(saved.Height+0.5)
	point := gfx.Point{X: saved.X, Y: saved.Y}
	if state.frame != nil {
		if mainFrame, ok := state.frame(); ok && mainFrame.Width > 0 && mainFrame.Height > 0 {
			const maxSpan = float32(4096)
			if point.X < mainFrame.X-maxSpan || point.X > mainFrame.Right()+maxSpan ||
				point.Y < mainFrame.Y-maxSpan || point.Y > mainFrame.Bottom()+maxSpan {
				point = gfx.Point{X: mainFrame.X + 40, Y: mainFrame.Y + 40}
			}
		}
	}
	return width, height, &point
}

func (w *kvmWindow) requestClose(allow func()) {
	if w.writing {
		return
	}
	allow()
}

func (w *kvmWindow) dispose() {
	if w.cancel != nil {
		w.cancel()
	}
	if w.owner != nil {
		w.owner.kvmWindows = slices.DeleteFunc(w.owner.kvmWindows, func(x *kvmWindow) bool { return x == w })
	}
}

func (w *kvmWindow) bind(owner *State, session *Session) {
	if owner == nil {
		return
	}
	if w.owner != owner {
		if w.owner != nil {
			w.owner.kvmWindows = slices.DeleteFunc(w.owner.kvmWindows, func(x *kvmWindow) bool { return x == w })
		}
		if !slices.Contains(owner.kvmWindows, w) {
			owner.kvmWindows = append(owner.kvmWindows, w)
		}
		w.owner = owner
	}
	if session != nil {
		w.subtitle = session.Title + " · " + session.Address
	}
}

func (w *kvmWindow) source() (*State, *Session, bool) {
	find := func(owner *State) (*Session, bool) {
		if owner == nil || owner.closed {
			return nil, false
		}
		for i := range owner.sessions {
			if owner.sessions[i].conn == w.conn {
				return &owner.sessions[i], true
			}
		}
		return nil, false
	}
	if session, ok := find(w.owner); ok {
		w.bind(w.owner, session)
		return w.owner, session, true
	}
	group := w.group
	if group == nil && w.owner != nil {
		group = w.owner.options.Group
	}
	if group != nil {
		group.mu.Lock()
		members := append([]*State(nil), group.members...)
		group.mu.Unlock()
		for _, owner := range members {
			if session, ok := find(owner); ok {
				w.bind(owner, session)
				return owner, session, true
			}
		}
	}
	return nil, nil, false
}

func (w *kvmWindow) connected() bool {
	owner, session, ok := w.source()
	return ok && owner.remoteToolsOffered(session)
}

func (s *State) syncKVMWindows() {
	for i := len(s.kvmWindows) - 1; i >= 0; i-- {
		w := s.kvmWindows[i]
		if !w.connected() {
			w.dispose()
			if w.window != nil {
				w.window.Close()
			}
		}
	}
}

func (s *State) closeKVMWindows() {
	for len(s.kvmWindows) > 0 {
		w := s.kvmWindows[0]
		if owner, _, ok := w.source(); ok && owner != s {
			continue
		}
		w.dispose()
		if w.window != nil {
			w.window.Close()
		}
	}
}

const (
	kvmRequestTimeout = 20 * time.Second
	kvmRebootTimeout  = 2 * time.Minute
)

func kvmPowerTimeout(action kvm.Action) time.Duration {
	if action == kvm.Reboot {
		return kvmRebootTimeout
	}
	return kvmRequestTimeout
}

// One outstanding request per window. The completion is delivered on the
// application thread even if the user switches terminals during the read.
func (w *kvmWindow) run(write bool, work func(context.Context) (func(), error)) {
	w.runTimeout(write, kvmRequestTimeout, work)
}

func (w *kvmWindow) runTimeout(write bool, timeout time.Duration, work func(context.Context) (func(), error)) {
	if w.busy || w.ctx.Err() != nil || !w.connected() {
		return
	}
	w.busy, w.writing, w.err = true, write, nil
	post := w.owner.options.Post
	w.window.Invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, timeout)
		defer cancel()
		apply, err := work(ctx)
		post(func() {
			if w.ctx.Err() != nil {
				return
			}
			w.busy, w.writing, w.err = false, false, err
			if !w.connected() {
				w.window.Invalidate()
				return
			}
			if err == nil {
				apply()
			} else {
				log.Printf("motty: KVM request failed (write=%t): %v", write, err)
			}
			w.window.Invalidate()
		})
	}()
}

func (w *kvmWindow) refresh() {
	conn := w.conn
	w.run(false, func(ctx context.Context) (func(), error) {
		rows, err := kvm.List(ctx, conn)
		if err != nil {
			return nil, err
		}
		rows, info, err := collectKVMRows(ctx, conn, rows)
		if err != nil {
			return nil, err
		}
		return func() { w.applyRefresh(rows, info) }, nil
	})
}

// applyRefresh updates the inventory while preserving dirty drafts. A draft
// keeps the baseline captured when editing began so external changes still
// trigger conflict detection when it is saved. Clean rows are rebuilt from the
// refreshed baseline. The selected guest stays selected when it still exists.
func (w *kvmWindow) applyRefresh(rows []kvm.VM, info map[string]kvmRowInfo) {
	nextResources := make(map[string]*kvmListResources)
	nextInfo := info
	if nextInfo == nil {
		nextInfo = make(map[string]kvmRowInfo)
	}
	for _, vm := range rows {
		key := kvmRowKey(vm)
		r := w.resources[key]
		if r == nil || !r.dirty() {
			continue
		}
		nextResources[key] = r
		if old, ok := w.info[key]; ok && old.baseline.VM.ID != "" {
			if fresh, ok := nextInfo[key]; ok {
				fresh.baseline = old.baseline
				nextInfo[key] = fresh
			} else {
				nextInfo[key] = old
			}
		}
	}
	selectedKey := ""
	if w.selected != nil {
		selectedKey = kvmRowKey(*w.selected)
	}
	w.rows = rows
	w.info = nextInfo
	w.resources = nextResources
	w.selected = nil
	w.list.Select(-1)
	if selectedKey != "" {
		w.filterRows()
		for i := range w.filtered {
			if kvmRowKey(w.filtered[i]) == selectedKey {
				w.list.Select(i)
				break
			}
		}
	}
}

// collectKVMRows reads each guest's persistent definition and runtime details.
// A systematic read failure is returned so the window can show its reason
// instead of silently painting every row empty.
func collectKVMRows(ctx context.Context, r kvm.Runner, rows []kvm.VM) ([]kvm.VM, map[string]kvmRowInfo, error) {
	info := make(map[string]kvmRowInfo, len(rows))
	runtime := kvm.RuntimeReader{Runner: r}
	var failure error
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		c, inspectErr := kvm.Inspect(ctx, r, rows[i])
		if inspectErr != nil {
			if failure == nil || errors.Is(inspectErr, kvm.ErrPermission) {
				failure = inspectErr
			}
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			continue
		}
		rows[i] = c.VM
		base := c
		c = runtime.Read(ctx, c)
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		info[kvmRowKey(rows[i])] = kvmRowInfo{Networks: c.Networks, Disks: c.Disks, baseline: base}
	}
	if failure != nil && (len(info) == 0 || errors.Is(failure, kvm.ErrPermission)) {
		return nil, nil, failure
	}
	return rows, info, nil
}

func (w *kvmWindow) powerVM(vm kvm.VM, a kvm.Action) {
	conn := w.conn
	w.runTimeout(true, kvmPowerTimeout(a), func(ctx context.Context) (func(), error) {
		c, err := kvm.Inspect(ctx, conn, vm)
		if err != nil {
			return nil, err
		}
		if err := kvm.Power(ctx, conn, c, a); err != nil {
			return nil, err
		}
		return func() { w.notice = w.owner.messages.KVM.Requested; w.refresh() }, nil
	})
}

func (w *kvmWindow) baseline(vm kvm.VM) (kvm.Config, bool) {
	info, ok := w.info[kvmRowKey(vm)]
	return info.baseline, ok && info.baseline.VM.ID != ""
}

func (w *kvmWindow) saveListResources(vm kvm.VM, cpuText, memoryText, noteText string) {
	r := w.listResources(vm)
	if !r.dirty() {
		w.window.Invalidate()
		return
	}
	if err := r.validate(); err != nil {
		w.err = err
		w.notice = ""
		w.window.Invalidate()
		return
	}
	r.syncInvalid()
	originalCPU, originalMemory, originalNote := r.originalCPU, r.originalMemory, r.originalNote
	baseline, hasBaseline := w.baseline(vm)
	conn := w.conn
	w.notice = ""
	w.run(true, func(ctx context.Context) (func(), error) {
		if !hasBaseline {
			var err error
			baseline, err = kvm.Inspect(ctx, conn, vm)
			if err != nil {
				return nil, err
			}
		}
		settings, changed, err := kvmListSettings(baseline, originalCPU, originalMemory, originalNote, cpuText, memoryText, noteText)
		if err != nil {
			return nil, err
		}
		if !changed {
			return func() {}, nil
		}
		saved, err := kvm.Save(ctx, conn, baseline, settings)
		if err != nil {
			return nil, err
		}
		return func() {
			notice := w.owner.messages.KVM.Saved
			if saved.State == "running" {
				notice = w.owner.messages.KVM.SavedRestart
			}
			w.notice = notice
			w.applySaved(saved)
		}, nil
	})
}

// applySaved refreshes the saved row and its baseline while leaving drafts for
// other guests untouched. A row whose earlier Inspect failed has no info entry
// yet, so the entry is created from the verified saved configuration.
func (w *kvmWindow) applySaved(saved kvm.Config) {
	key := kvmRowKey(saved.VM)
	if w.resources != nil {
		delete(w.resources, key)
	}
	for i := range w.rows {
		if w.rows[i].ID == saved.ID && w.rows[i].Source == saved.Source {
			w.rows[i] = saved.VM
			break
		}
	}
	if w.info == nil {
		w.info = make(map[string]kvmRowInfo)
	}
	info := w.info[key]
	info.baseline = saved
	if len(info.Networks) == 0 {
		info.Networks = append([]kvm.Network(nil), saved.Networks...)
	}
	if len(info.Disks) == 0 {
		info.Disks = append([]kvm.Disk(nil), saved.Disks...)
	}
	w.info[key] = info
}

func (w *kvmWindow) failure() string {
	message := w.failureMessage()
	var e *kvm.CommandError
	if errors.As(w.err, &e) {
		message += " · " + e.Error()
	}
	return message
}

func (w *kvmWindow) failureMessage() string {
	m := w.owner.messages.KVM
	switch {
	case errors.Is(w.err, kvm.ErrCPURequired):
		return m.CPURequired
	case errors.Is(w.err, kvm.ErrCPUInteger):
		return m.CPUInteger
	case errors.Is(w.err, kvm.ErrCPURange):
		return m.CPURange
	case errors.Is(w.err, kvm.ErrCPUTopology):
		return m.CPUTopology
	case errors.Is(w.err, kvm.ErrMemoryRequired):
		return m.MemoryRequired
	case errors.Is(w.err, kvm.ErrMemoryNumber):
		return m.MemoryNumber
	case errors.Is(w.err, kvm.ErrMemoryRange):
		return m.MemoryRange
	case errors.Is(w.err, kvm.ErrInvalidCPU):
		return m.BadCPU
	case errors.Is(w.err, kvm.ErrInvalidMemory):
		return m.BadMemory
	case errors.Is(w.err, kvm.ErrInvalidName):
		return m.BadName
	case errors.Is(w.err, kvm.ErrNoteTooLong):
		return m.NoteTooLong
	case errors.Is(w.err, kvm.ErrInvalidNotes):
		return m.BadNotes
	case errors.Is(w.err, kvm.ErrInvalidModel):
		return m.BadCPU
	case errors.Is(w.err, kvm.ErrInvalid):
		return m.InvalidConfiguration
	case errors.Is(w.err, kvm.ErrUnavailable):
		return m.ReadOnly
	case errors.Is(w.err, kvm.ErrUnsupported):
		return m.Missing
	case errors.Is(w.err, kvm.ErrPermission):
		return m.Permission
	case errors.Is(w.err, kvm.ErrMalformed):
		return m.Malformed
	case errors.Is(w.err, kvm.ErrChanged):
		return m.Conflict
	case errors.Is(w.err, kvm.ErrVerify):
		return m.Verify
	case errors.Is(w.err, kvm.ErrPartial):
		return m.Partial
	case errors.Is(w.err, context.DeadlineExceeded):
		return m.Timeout
	}
	return m.Failed
}
