//go:build darwin || linux || windows

package workbench

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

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
