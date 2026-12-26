package workbench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/kvm"
	"motty/internal/sshconn"
)

var kvmWindowSeq atomic.Uint32

// All presentation state belongs to the UI thread. Workers borrow only the
// original connection, never the current tab or an address into sessions.
type kvmWindow struct {
	owner         *State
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
}

func kvmRowKey(vm kvm.VM) string { return vm.Source + ":" + vm.ID }

func (s *State) kvmHost(session *Session) bool {
	return s.options.OpenContentWindow != nil && session != nil && session.hasServer() && !session.interactiveOnlySession() && !session.unprobedGateway() && commandSystem(session) != sshconn.SystemWindows
}

func (s *State) openKVMWindow(session *Session) {
	if !s.kvmHost(session) || !s.remoteToolsOffered(session) || s.options.Post == nil {
		return
	}
	for _, w := range s.kvmWindows {
		if w.conn == session.conn {
			w.window.Show()
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &kvmWindow{owner: s, conn: session.conn, subtitle: session.Title + " · " + session.Address, ctx: ctx, cancel: cancel}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: fmt.Sprintf("kvm-%d", kvmWindowSeq.Add(1)), Theme: &s.theme, EditMenu: &s.editMenu, View: w.declare})
	title := s.messages.KVM.Title
	cfg := desktop.Configure(page, app.Config{
		Title: title + " · " + w.subtitle, Icon: s.WindowIcon(), Width: 920, Height: 660, MinWidth: 740, MinHeight: 510,
		WindowMode: app.WindowCustomTitlebar, TitlebarHeight: standaloneTitlebarHeight, WindowControls: s.WindowControlsStyle,
		ClearColor: windowClearColor(s.pal.workspace), OnClosed: w.dispose, OnCloseRequest: w.requestClose,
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

func (w *kvmWindow) requestClose(allow func()) {
	if w.writing {
		return
	}
	allow()
}

func (w *kvmWindow) dispose() {
	w.cancel()
	w.owner.kvmWindows = slices.DeleteFunc(w.owner.kvmWindows, func(x *kvmWindow) bool { return x == w })
}

func (w *kvmWindow) connected() bool {
	for i := range w.owner.sessions {
		s := &w.owner.sessions[i]
		if s.conn == w.conn {
			return w.owner.remoteToolsOffered(s)
		}
	}
	return false
}

func (s *State) syncKVMWindows() {
	for i := len(s.kvmWindows) - 1; i >= 0; i-- {
		w := s.kvmWindows[i]
		if !w.connected() {
			w.dispose()
			w.window.Close()
		}
	}
}

func (s *State) closeKVMWindows() {
	for len(s.kvmWindows) > 0 {
		w := s.kvmWindows[0]
		w.dispose()
		w.window.Close()
	}
}

// One outstanding request per window. The completion is delivered on the
// application thread even if the user switches terminals during the read.
func (w *kvmWindow) run(write bool, work func(context.Context) (func(), error)) {
	if w.busy || w.ctx.Err() != nil || !w.connected() {
		return
	}
	w.busy, w.writing, w.err = true, write, nil
	post := w.owner.options.Post
	w.window.Invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, 20*time.Second)
		defer cancel()
		apply, err := work(ctx)
		post(func() {
			if w.ctx.Err() != nil || !w.connected() {
				return
			}
			w.busy, w.writing, w.err = false, false, err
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
		return func() {
			w.rows = rows
			w.info = info
			w.list.Select(-1)
			w.selected = nil
			w.resources = make(map[string]*kvmListResources)
		}, nil
	})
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
		c = runtime.Read(ctx, c)
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		info[kvmRowKey(rows[i])] = kvmRowInfo{Networks: c.Networks, Disks: c.Disks}
	}
	if failure != nil && (len(info) == 0 || errors.Is(failure, kvm.ErrPermission)) {
		return nil, nil, failure
	}
	return rows, info, nil
}

func (w *kvmWindow) powerVM(vm kvm.VM, a kvm.Action) {
	conn := w.conn
	w.run(true, func(ctx context.Context) (func(), error) {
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

func (w *kvmWindow) saveListResources(vm kvm.VM, cpuText, memoryText string) {
	cpu, cpuErr := strconv.Atoi(strings.TrimSpace(cpuText))
	memoryMiB, memoryErr := strconv.ParseFloat(strings.TrimSpace(memoryText), 64)
	if cpuErr != nil || cpu < 1 || memoryErr != nil || memoryMiB <= 0 || memoryMiB >= 1<<34 || float64(uint64(memoryMiB*1024)) != memoryMiB*1024 {
		w.err = kvm.ErrInvalid
		return
	}
	conn := w.conn
	w.notice = ""
	w.run(true, func(ctx context.Context) (func(), error) {
		config, err := kvm.Inspect(ctx, conn, vm)
		if err != nil {
			return nil, err
		}
		settings := config.Settings
		settings.VCPU = cpu
		settings.MemoryKiB = uint64(memoryMiB * 1024)
		settings.MaxMemoryKiB = settings.MemoryKiB
		saved, err := kvm.Save(ctx, conn, config, settings)
		return func() {
			w.notice = w.owner.messages.KVM.Saved
			w.resources = nil
			for i := range w.rows {
				if w.rows[i].ID == saved.ID && w.rows[i].Source == saved.Source {
					w.rows[i] = saved.VM
					break
				}
			}
		}, err
	})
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
