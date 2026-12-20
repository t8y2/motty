package workbench

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

type heldLatencyConn struct {
	Connection
	entered chan struct{}
	answer  chan error
}

func (conn *heldLatencyConn) Ping(context.Context) (time.Duration, error) {
	conn.entered <- struct{}{}
	return 15 * time.Millisecond, <-conn.answer
}

func TestLatencyProbeWaitsWithoutRequestingFrames(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.terminalShowLatency = true
	conn := &heldLatencyConn{entered: make(chan struct{}, 1), answer: make(chan error, 1)}
	session := &Session{ID: 1, conn: conn, phase: sshconn.PhaseConnected}
	wakes := make(chan int32, 1)
	state.options.Invalidate = func() { wakes <- atomic.LoadInt32(&session.rttMeasuring) }
	state.maybeProbeLatency(session)
	<-conn.entered
	t.Cleanup(func() {
		select {
		case conn.answer <- nil:
		default:
		}
	})
	// A slow probe has passed the normal sampling interval but is still in flight.
	session.rttLastPing = time.Now().Add(-latencyProbeInterval - time.Second)
	var canvas gfx.Canvas
	canvas.BeginFrame()
	state.wantLatencyProbe(session, &canvas)
	canvas.EndFrame()
	if delay, ok := canvas.NextFrame(); ok {
		t.Errorf("in-flight probe requested another frame after %v", delay)
	}
	if len(state.latencyProbe) != 0 {
		t.Error("in-flight probe was queued again")
	}
	conn.answer <- nil
	select {
	case measuring := <-wakes:
		if measuring != 0 {
			t.Fatal("probe woke paint before releasing its slot")
		}
	case <-time.After(time.Second):
		t.Fatal("completed probe did not wake paint")
	}
}

func TestLatencyProbeCompletionWakesEveryOutcome(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		broken bool
	}{
		{"success", nil, false}, {"timeout", context.DeadlineExceeded, false},
		{"pending", sshconn.ErrPingPending, false}, {"failure", errors.New("closed"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.terminalShowLatency = true
			conn := &heldLatencyConn{entered: make(chan struct{}, 1), answer: make(chan error, 1)}
			session := &Session{ID: 1, conn: conn, phase: sshconn.PhaseConnected}
			wakes := make(chan int32, 2)
			state.options.Invalidate = func() { wakes <- atomic.LoadInt32(&session.rttMeasuring) }
			state.maybeProbeLatency(session)
			<-conn.entered
			conn.answer <- tc.err
			select {
			case measuring := <-wakes:
				if measuring != 0 {
					t.Fatal("wake preceded probe completion")
				}
			case <-time.After(time.Second):
				t.Fatal("probe outcome did not wake paint")
			}
			if (atomic.LoadInt32(&session.rttBroken) != 0) != tc.broken {
				t.Fatal("incorrect broken state")
			}
			var canvas gfx.Canvas
			canvas.BeginFrame()
			state.wantLatencyProbe(session, &canvas)
			canvas.EndFrame()
			delay, scheduled := canvas.NextFrame()
			if tc.broken {
				if scheduled {
					t.Fatal("broken connection kept scheduling")
				}
			} else if !scheduled || delay <= 0 || delay > latencyProbeInterval {
				t.Fatalf("next probe: delay=%v scheduled=%t", delay, scheduled)
			}
		})
	}
}

func TestLatencyOldGenerationDoesNotWakeTheNewConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := &State{terminalShowLatency: true}
		conn := &heldLatencyConn{entered: make(chan struct{}, 1), answer: make(chan error, 1)}
		session := &Session{ID: 1, conn: conn, phase: sshconn.PhaseConnected}
		var wakes atomic.Int32
		state.options.Invalidate = func() { wakes.Add(1) }
		state.maybeProbeLatency(session)
		<-conn.entered
		session.resetLatency()
		conn.answer <- nil
		synctest.Wait()
		if atomic.LoadInt32(&session.rttMeasuring) != 0 || atomic.LoadInt32(&session.rttAvailable) != 0 || wakes.Load() != 0 {
			t.Fatal("retired probe affected the new connection")
		}
	})
}

func TestLatencySlowProbeDoesNotKeepTheWorkbenchPainting(t *testing.T) {
	rig := newTypingRig(t)
	if err := rig.driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	session := &rig.state.sessions[0]
	conn := &heldLatencyConn{Connection: session.conn, entered: make(chan struct{}, 1), answer: make(chan error, 1)}
	session.conn = conn
	rig.state.terminalShowLatency = true
	rig.state.maybeProbeLatency(session)
	<-conn.entered
	t.Cleanup(func() { conn.answer <- nil })
	session.rttLastPing = time.Now().Add(-latencyProbeInterval - time.Second)
	rig.state.options.Invalidate()
	if err := rig.driver.Pump(); err != nil {
		t.Fatal(err)
	}
	before := rig.frames
	if err := rig.driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	t.Logf("frames while RTT probe is pending: %d per virtual second", rig.frames-before)
	if frames := rig.frames - before; frames > 4 {
		t.Fatalf("slow RTT probe painted %d frames in one second", frames)
	}
}
