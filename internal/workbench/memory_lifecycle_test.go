//go:build darwin || linux || windows

package workbench

import (
	"errors"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

// A system icon can arrive after the user closed the listing, even while
// the window is idle. Hold its reply until the old view has been collected.
func TestFileIconReplyDoesNotRetainListing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bundle bool
		err    error
	}{
		{name: "type"},
		{name: "missing", err: errors.New("no icon")},
		{name: "unsupported", err: app.ErrUnsupported},
		{name: "bundle", bundle: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &State{}
			posted := make(chan func(), 1)
			state.SetPost(func(fn func()) { posted <- fn })
			state.options.FileIcon = func(string, int) (gfx.Bitmap, error) {
				return gfx.Bitmap{Width: 1}, tc.err
			}
			view := &sftpView{}
			ref := weak.Make(view)
			slot := &fileIconSlot{path: "test"}
			if tc.bundle {
				state.loadAppIcons(view, nil, []sftpRow{{appIcon: slot}})
			} else {
				slot.loading = true
				state.loadTypeIconSlots(view, []*fileIconSlot{slot})
			}
			select {
			case reply := <-posted:
				runtime.GC()
				if ref.Value() != nil {
					t.Error("pending icon reply kept the listing alive")
				}
				reply()
				if slot.loading || slot.failed != (tc.err != nil) || slot.ready() != (tc.err == nil) {
					t.Errorf("icon cache did not settle: %+v", slot)
				}
			case <-time.After(waitBudget()):
				t.Fatal("no icon reply")
			}
		})
	}
}

func TestFileIconReplyRefreshesDetachedListing(t *testing.T) {
	state := &State{}
	posted := make(chan func(), 1)
	state.SetPost(func(fn func()) { posted <- fn })
	state.options.FileIcon = func(string, int) (gfx.Bitmap, error) {
		return gfx.Bitmap{Width: 1}, nil
	}
	wakes := 0
	view := &sftpView{detached: &sftpWindow{owner: state, wakeMain: func() { wakes++ }}}
	state.loadTypeIconSlots(view, []*fileIconSlot{{path: "test", loading: true}})
	select {
	case reply := <-posted:
		runtime.GC()
		reply()
		runtime.KeepAlive(view)
		if wakes != 1 {
			t.Errorf("open window got %d refreshes, want one", wakes)
		}
	case <-time.After(waitBudget()):
		t.Fatal("no icon reply")
	}
}

func TestClosedFilesPanelReleasesLastListing(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	preview := openSFTPColumnPreview(t, state)
	if state.chrome.sftpPanel.view.Value() != session.files {
		t.Fatal("fixture did not draw the active listing")
	}
	ref := weak.Make(session.files)
	state.closeSession(session.ID)
	// A direct model action does not deliver an input event to the driver.
	// Paint the replacement page before testing what its scratch keeps.
	if err := preview.Resize(1399, 900); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		runtime.GC()
		if ref.Value() == nil {
			return
		}
	}
	runtime.KeepAlive(state)
	t.Fatal("the last directory is still reachable after the tab closed")
}

func TestClosedTerminalJobReleasesScreenAndExpires(t *testing.T) {
	w := newIntegratedExecWorld(t, "ops$ ")
	state := w.state
	id := state.sessions[0].ID
	status, err := state.startJob("owner", tools.TerminalExecArgs{Session: sessionHandle(id), Command: "echo hello"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := weak.Make(w.term.screen)
	w.term = nil
	state.closeSession(id)
	job, err := state.job("owner", status.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := job.status(0, 1024); got.State != gate.JobDisconnected || got.Terminal != gate.TerminalClosed {
		t.Fatalf("closed job=%+v", got)
	}
	if _, err := state.job("someone else", status.ID); err != gate.ErrNoJob {
		t.Fatal("result accessible to another owner")
	}
	for range 5 {
		runtime.GC()
		if ref.Value() == nil {
			break
		}
	}
	if ref.Value() != nil {
		t.Fatal("pollable result retained a closed terminal")
	}
	deadline := job.finished.Add(jobTTL)
	if next := state.expireJobs(deadline.Add(-time.Nanosecond)); !next.Equal(deadline) {
		t.Fatal("result lost before expiry")
	}
	if next := state.expireJobs(deadline); !next.IsZero() || len(state.ai.jobs) != 0 {
		t.Fatal("expired result kept until the next command")
	}
}

func TestJobExpiryWakesWithoutNewCommand(t *testing.T) {
	state := &State{}
	state.initAI()
	defer state.closeAI()
	state.ai.jobs = map[string]*aiJob{"expired": {state: gate.JobCompleted, finished: time.Now().Add(-jobTTL)}, "running": {state: gate.JobRunning}}
	woke := make(chan struct{}, 1)
	state.options.Invalidate = func() { woke <- struct{}{} }
	state.scheduleJobExpiry(time.Now())
	select {
	case <-woke:
	case <-time.After(waitBudget()):
		t.Fatal("expiry did not wake the window")
	}
	state.drainAI()
	if state.ai.jobs["expired"] != nil || state.ai.jobs["running"] == nil || state.ai.jobExpiry != nil {
		t.Fatal("expiry lost running job, kept stale output or left timer armed")
	}
}
