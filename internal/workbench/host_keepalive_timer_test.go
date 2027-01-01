package workbench

import (
	"testing"
	"time"
)

func idleKeepAliveTimerSession(t *testing.T, interval time.Duration) (*State, *Session, *fakeShell) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	shell := &fakeShell{done: make(chan struct{})}
	tr := newTerminal(80, 24)
	tr.shell = shell
	tr.screen.Write([]byte("alice@host:~$ "))
	session := Session{ID: 1, HostID: 1, host: Host{Protocol: protocolSSH, IdleKeepAlive: interval}, term: tr}
	tr.configureIdleKeepAlive(&session)
	state.sessions = append(state.sessions, session)
	return state, &state.sessions[len(state.sessions)-1], shell
}

// A one-shot PostAfter wake that fires slightly before its recorded deadline
// must still be replaced; otherwise the background keepalive chain stops until
// an unrelated repaint arrives.
func TestArmIdleKeepAliveReArmsAfterEarlyOneShotWake(t *testing.T) {
	state, session, shell := idleKeepAliveTimerSession(t, time.Minute)
	now := time.Duration(0)
	state.options.Now = func() time.Duration { return now }
	type scheduled struct {
		delay time.Duration
		fn    func()
	}
	var wakes []scheduled
	state.options.PostAfter = func(d time.Duration, fn func()) func() {
		wakes = append(wakes, scheduled{delay: d, fn: fn})
		return func() {}
	}
	state.armIdleKeepAlive(session, time.Minute, now)
	if len(wakes) != 1 || wakes[0].delay != time.Minute {
		t.Fatalf("initial wakes = %d, want one 1m wake", len(wakes))
	}

	now = time.Minute - time.Millisecond
	wakes[0].fn()
	if len(wakes) != 2 || wakes[1].delay != time.Millisecond {
		t.Fatalf("after early wake got %d wakes (last %v), want replacement 1ms wake", len(wakes), wakes[len(wakes)-1].delay)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("typed %q before the interval elapsed", got)
	}

	now = time.Minute
	wakes[1].fn()
	if got := shell.typed(); got != "\x00" {
		t.Fatalf("typed %q at deadline, want the NUL probe", got)
	}
	if len(wakes) != 3 || wakes[2].delay != time.Minute {
		t.Fatalf("after probe got %d wakes (last %v), want next 1m wake", len(wakes), wakes[len(wakes)-1].delay)
	}
}

// An unrelated Wake while the scheduled timer is still genuinely pending must
// reuse that wake rather than cancel and re-arm it.
func TestArmIdleKeepAliveKeepsPendingWakeAcrossUnrelatedWake(t *testing.T) {
	state, session, _ := idleKeepAliveTimerSession(t, time.Minute)
	now := time.Duration(0)
	state.options.Now = func() time.Duration { return now }
	scheduledCount, stoppedCount := 0, 0
	state.options.PostAfter = func(d time.Duration, fn func()) func() {
		scheduledCount++
		return func() { stoppedCount++ }
	}
	state.armIdleKeepAlive(session, time.Minute, now)
	now = 30 * time.Second
	session.term.idleLastInput = now
	state.runIdleKeepAlive(session, now)
	if scheduledCount != 1 || stoppedCount != 0 {
		t.Fatalf("scheduled=%d stopped=%d, want 1 and 0", scheduledCount, stoppedCount)
	}
}

// A stale callback from a canceled or replaced wake must neither clear the new
// wake nor run another Wake pass.
func TestArmIdleKeepAliveIgnoresStaleCanceledCallback(t *testing.T) {
	state, session, shell := idleKeepAliveTimerSession(t, time.Minute)
	now := time.Duration(0)
	state.options.Now = func() time.Duration { return now }
	var wakes []func()
	state.options.PostAfter = func(d time.Duration, fn func()) func() {
		wakes = append(wakes, fn)
		return func() {}
	}
	state.armIdleKeepAlive(session, time.Minute, now)
	state.armIdleKeepAlive(session, 30*time.Second, now)
	if len(wakes) != 2 {
		t.Fatalf("scheduled %d wakes, want 2", len(wakes))
	}

	// Fire the superseded first wake after the interval would have elapsed.
	now = time.Minute
	wakes[0]()
	if got := shell.typed(); got != "" {
		t.Fatalf("stale canceled callback probed the shell with %q", got)
	}
	if session.term.idleStop == nil || session.term.idleTimerAt != 30*time.Second {
		t.Fatalf("stale callback disturbed replacement timer: set=%v at=%v", session.term.idleStop != nil, session.term.idleTimerAt)
	}

	// Canceling the active wake ignores its late callback too.
	session.term.stopIdleKeepAlive()
	wakes[1]()
	if got := shell.typed(); got != "" {
		t.Fatalf("stopped wake probed the shell with %q", got)
	}
}

// If PostAfter invokes its callback synchronously before returning, the
// follow-up timer armed during that callback must not be overwritten.
func TestArmIdleKeepAliveHandlesSynchronousWakeCallback(t *testing.T) {
	state, session, _ := idleKeepAliveTimerSession(t, time.Minute)
	now := time.Duration(0)
	state.options.Now = func() time.Duration { return now }
	calls := 0
	state.options.PostAfter = func(d time.Duration, fn func()) func() {
		calls++
		if calls == 1 {
			now = time.Minute - time.Millisecond
			fn()
			return func() {}
		}
		return func() {}
	}
	state.armIdleKeepAlive(session, time.Minute, now)
	if calls != 2 {
		t.Fatalf("PostAfter calls = %d, want 2 (initial + synchronous re-arm)", calls)
	}
	if session.term.idleStop == nil || session.term.idleTimerAt != time.Minute {
		t.Fatalf("synchronous callback clobbered follow-up timer: set=%v at=%v", session.term.idleStop != nil, session.term.idleTimerAt)
	}
}
