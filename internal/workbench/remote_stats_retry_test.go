package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/sshconn"
)

// A sampler that fails transiently is restarted on its own: the monitor keeps
// showing the failure until a reading arrives, backing off between attempts,
// and recovers without the user pressing retry.
func TestMonitorRestartsTransientSamplerFailure(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	var clock atomic.Int64
	options.Now = func() time.Duration { return time.Duration(clock.Load()) }
	var lastDelay atomic.Int64
	options.PostAfter = func(d time.Duration, _ func()) func() {
		lastDelay.Store(int64(d))
		return func() {}
	}
	state := newTestState(t, options)
	turnOnMonitorAutoOpen(t, state)

	fake := connect(t, state, world)
	var calls atomic.Int32
	fake.mu.Lock()
	fake.streamCommand = func(ctx context.Context, command string, _ int, line func([]byte) bool) error {
		if !strings.Contains(command, "motty-stats-v2") {
			return errors.New("unexpected stream command")
		}
		switch calls.Add(1) {
		case 1, 2:
			return errors.New("stream broke")
		}
		for _, text := range []string{statsReading(10), statsReading(11)} {
			if !line([]byte(text)) {
				return nil
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	fake.mu.Unlock()

	connectStatus(fake, sshconn.PhaseConnected)
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if session == nil || session.stats == nil {
		t.Fatal("the monitor did not start sampling")
	}
	defer state.stopRemoteStats(session)

	pumpUntil(t, state, "first sampler failure", func() bool {
		return session.stats.state == remoteStatsFailed && session.stats.retryAt > 0
	})
	if got := lastDelay.Load(); got != int64(statsRetryFirst) {
		t.Fatalf("first retry delay = %v, want %v", time.Duration(got), statsRetryFirst)
	}

	clock.Add(int64(statsRetryFirst))
	state.Wake()
	pumpUntil(t, state, "second sampler failure", func() bool {
		return calls.Load() >= 2 && session.stats.state == remoteStatsFailed && lastDelay.Load() == int64(2*statsRetryFirst)
	})

	clock.Add(int64(2 * statsRetryFirst))
	state.Wake()
	pumpUntil(t, state, "recovered sample", func() bool {
		return session.stats.state == remoteStatsReady && session.stats.text != ""
	})
	if session.stats.worker == nil {
		t.Fatal("the monitor has a reading but no sampler worker")
	}
}

// Refused and unsupported hosts are terminal: another command cannot succeed,
// so the monitor shows the reason and does not schedule a restart.
func TestMonitorDoesNotRetryRefusedSampler(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	var clock atomic.Int64
	options.Now = func() time.Duration { return time.Duration(clock.Load()) }
	scheduled := atomic.Int64{}
	options.PostAfter = func(d time.Duration, _ func()) func() {
		scheduled.Add(int64(d))
		return func() {}
	}
	state := newTestState(t, options)
	turnOnMonitorAutoOpen(t, state)

	fake := connect(t, state, world)
	var calls atomic.Int32
	fake.mu.Lock()
	fake.streamCommand = func(_ context.Context, command string, _ int, _ func([]byte) bool) error {
		if !strings.Contains(command, "motty-stats-v2") {
			return errors.New("unexpected stream command")
		}
		calls.Add(1)
		return sshconn.ErrCommandRefused
	}
	fake.mu.Unlock()

	connectStatus(fake, sshconn.PhaseConnected)
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if session == nil || session.stats == nil {
		t.Fatal("the monitor did not start sampling")
	}
	defer state.stopRemoteStats(session)

	pumpUntil(t, state, "refused sampler", func() bool {
		return session.stats.state == remoteStatsCommandRefused
	})
	if session.stats.retryAt != 0 || session.stats.retryStop != nil || session.stats.retryOnLink || scheduled.Load() != 0 {
		t.Fatalf("a refused sampler scheduled a retry: %+v", *session.stats)
	}
	clock.Add(int64(10 * time.Second))
	state.Wake()
	if calls.Load() != 1 {
		t.Fatalf("a refused sampler ran %d times, want one", calls.Load())
	}
}

func statsReading(second int) string {
	return fmt.Sprintf("gop-stats-v2 %d %d %d %d 8388608 5242880 %d.00\n",
		375*second, 1000*second, 131072*second, 65536*second, second)
}
