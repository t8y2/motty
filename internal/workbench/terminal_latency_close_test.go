package workbench

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

type tabLatencyConn struct {
	fakeConn
	reply   chan time.Duration
	pingErr error
}

func (c *tabLatencyConn) Ping(ctx context.Context) (time.Duration, error) {
	select {
	case rtt := <-c.reply:
		return rtt, nil
	case <-ctx.Done():
		c.pingErr = ctx.Err()
		return 0, ctx.Err()
	}
}

func TestLatencyClosingFirstTabKeepsSecondProbe(t *testing.T) {
	for _, name := range []string{"answered", "pending"} {
		t.Run(name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			tab, active := addConnectedTestSession(t, state, 1, "First", "one.test")
			shell := &fakeShell{}
			active.term = newTerminal(80, 24)
			active.term.shell = shell
			addConnectedTestSession(t, state, 2, "Second", "two.test")
			state.terminalShowLatency = true
			synctest.Test(t, func(t *testing.T) {
				a := &tabLatencyConn{reply: make(chan time.Duration, 1)}
				b := &tabLatencyConn{reply: make(chan time.Duration, 1)}
				state.sessions[0].conn, state.sessions[1].conn = a, b
				state.maybeProbeLatency(&state.sessions[0])
				state.maybeProbeLatency(&state.sessions[1])
				synctest.Wait()
				if name == "answered" {
					a.reply <- 12 * time.Millisecond
					synctest.Wait()
					if text, _, _ := state.latencyInfo(&state.sessions[0]); text != "RTT 12ms" {
						t.Fatalf("first tab's sample = %q", text)
					}
				} else {
					time.Sleep(latencyProbeInterval + 100*time.Millisecond)
				}

				state.Click(hitTabCloseList.At(int(tab)))
				if state.modal != modalCloseTabs || a.canceled != 0 {
					t.Fatal("running session was not protected by confirmation")
				}
				state.Click(hitTabsCloseConfirm)
				synctest.Wait()
				if len(state.sessions) != 1 || state.sessions[0].conn != b || !shell.closed || a.canceled != 1 || b.canceled != 0 {
					t.Fatal("closing the first tab did not release just its shell and connection")
				}
				if name == "pending" {
					if a.pingErr != context.Canceled {
						t.Errorf("closed tab's ping error = %v, want cancellation", a.pingErr)
					}
					a.reply <- 3200 * time.Millisecond
					synctest.Wait()
				}

				// Closing A moved B into A's old slot while B was measuring.
				// Its reply must reach B and free the slot for its next probe.
				survivor := &state.sessions[0]
				if text, _, ok := state.latencyInfo(survivor); ok {
					t.Errorf("closed tab's sample appeared on the second tab: %s", text)
				}
				b.reply <- 24 * time.Millisecond
				synctest.Wait()
				if text, _, _ := state.latencyInfo(survivor); text != "RTT 24ms" {
					t.Errorf("second tab's pending sample = %q", text)
				}
				time.Sleep(latencyProbeInterval)
				b.reply <- 35 * time.Millisecond
				state.maybeProbeLatency(survivor)
				synctest.Wait()
				if text, _, _ := state.latencyInfo(survivor); text != "RTT 35ms" {
					t.Errorf("second tab's next sample = %q", text)
				}
			})
		})
	}
}
