package workbench

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/desktop/rdp"
	"motty/internal/i18n"
	"motty/internal/rfb"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func reconnectingSession(t testing.TB, policy reconnectPolicy) (*State, *world, *fakeConn, *time.Duration) {
	t.Helper()
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = policy
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	return state, world, connection, &now
}

func disconnectEstablished(connection *fakeConn, state *State) {
	connection.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network lost"))
	})
	state.Wake()
}

func TestReconnectUsesReloadedHostSixelPreference(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		name := "manual"
		if automatic {
			name = "automatic"
		}
		t.Run(name, func(t *testing.T) {
			world, options := newWorld(t)
			now := 10 * time.Second
			options.Now = func() time.Duration { return now }
			state := newTestState(t, options)
			connection := connect(t, state, world)
			connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			state.Wake()
			session := &state.sessions[0]
			terminal := session.term
			var reply bytes.Buffer
			probe := func(want string) {
				t.Helper()
				reply.Reset()
				terminal.screen.SetReply(func(data []byte) { reply.Write(data) })
				terminal.screen.Write([]byte("\x1b[c"))
				if got := reply.String(); got != want {
					t.Fatalf("DA1 = %q, want %q", got, want)
				}
			}
			probe("\x1b[?62;4;22c")

			other := newTestState(t, options)
			original := other.hosts[0]
			updated := original
			updated.Address, updated.SixelMode = "new-address.example.com", hostSixelOff
			if err := other.saveEditedHost(updated, original, true); err != nil {
				t.Fatal(err)
			}
			if err := state.reloadSettings(); err != nil {
				t.Fatal(err)
			}
			if state.hosts[0].Address != updated.Address || state.hosts[0].SixelMode != hostSixelOff {
				t.Fatal("host edit was not loaded")
			}
			probe("\x1b[?62;4;22c")

			if automatic {
				state.setReconnectPolicy(reconnectThree)
			}
			disconnectEstablished(connection, state)
			if automatic {
				now += time.Second
				state.Wake()
			} else {
				state.reconnect(session)
			}
			if len(world.configs) != 2 || world.configs[1].Host != original.Address || session.term != terminal {
				t.Fatal("reconnect did not keep the original destination and terminal")
			}
			probe("\x1b[?62;22c")
		})
	}
}

func TestAutomaticReconnectOnlyStartsForEstablishedUnexpectedDisconnects(t *testing.T) {
	t.Run("default off", func(t *testing.T) {
		state, _, connection, _ := reconnectingSession(t, reconnectOff)
		disconnectEstablished(connection, state)
		if state.sessions[0].reconnectPending {
			t.Fatal("default policy scheduled a reconnect")
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if _, scheduled := canvas.NextFrame(); scheduled {
			t.Fatal("disabled reconnect scheduled a frame")
		}
	})

	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	connection := connect(t, state, world)

	connection.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()
	if state.sessions[0].reconnectPending || len(world.conns) != 1 {
		t.Fatal("a connection that never established scheduled a retry")
	}

	state, world, connection, clock := reconnectingSession(t, reconnectThree)
	disconnectEstablished(connection, state)
	session := &state.sessions[0]
	if !session.reconnectPending || session.reconnectAttempt != 1 || session.reconnectDue != *clock+time.Second {
		t.Fatalf("reconnect = pending %v attempt %d due %v", session.reconnectPending, session.reconnectAttempt, session.reconnectDue)
	}
	if state.reconnectWaiters != 1 {
		t.Fatalf("reconnect waiters = %d, want 1", state.reconnectWaiters)
	}
	*clock += time.Second - time.Millisecond
	state.Wake()
	if len(world.conns) != 1 {
		t.Fatal("reconnect started before its deadline")
	}
	*clock += time.Millisecond
	state.Wake()
	if len(world.conns) != 2 || session.reconnectPending || session.reconnectAttempt != 1 {
		t.Fatalf("at deadline conns=%d pending=%v attempt=%d", len(world.conns), session.reconnectPending, session.reconnectAttempt)
	}
	if state.reconnectWaiters != 0 {
		t.Fatalf("reconnect waiters = %d after dial", state.reconnectWaiters)
	}
}

func TestAutomaticReconnectUsesBoundedBackoffAndAttemptLimit(t *testing.T) {
	state, world, connection, clock := reconnectingSession(t, reconnectThree)
	disconnectEstablished(connection, state)
	session := &state.sessions[0]

	for attempt, delay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		if session.reconnectAttempt != attempt+1 || session.reconnectDue != *clock+delay {
			t.Fatalf("attempt %d due=%v at now=%v", session.reconnectAttempt, session.reconnectDue, *clock)
		}
		*clock += delay
		state.Wake()
		current := world.conns[len(world.conns)-1]
		current.set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseFailed
			status.Err = errors.New("temporary network failure")
		})
		state.Wake()
	}
	if len(world.conns) != 4 || session.reconnectPending || !session.reconnectExhausted || session.reconnectAttempt != 3 {
		t.Fatalf("conns=%d pending=%v exhausted=%v attempt=%d", len(world.conns), session.reconnectPending, session.reconnectExhausted, session.reconnectAttempt)
	}
	if reconnectDelay(99) != 30*time.Second || !reconnectForever.permits(1_000_000) {
		t.Fatal("forever policy is not delay-bounded")
	}
}

// A first attempt that never reached the server is still an attempt the policy
// covers. Without that, a change of network path — which makes the first retry
// fail — spends the budget before the new path is ready.
func TestAFirstDialFailureIsRetriedUnderThePolicy(t *testing.T) {
	for _, test := range []struct {
		name    string
		policy  reconnectPolicy
		pending bool
	}{
		{name: "three", policy: reconnectThree, pending: true},
		{name: "forever", policy: reconnectForever, pending: true},
		{name: "off", policy: reconnectOff, pending: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, world, connection, _ := reconnectingSession(t, test.policy)
			connection.set(func(status *sshconn.Status) {
				status.Phase = sshconn.PhaseFailed
				status.Err = errors.New("dial tcp: i/o timeout")
			})
			state.Wake()
			session := &state.sessions[0]
			if session.reconnectPending != test.pending {
				t.Fatalf("pending = %v, want %v", session.reconnectPending, test.pending)
			}
			if test.pending && session.reconnectAttempt != 1 {
				t.Fatalf("attempt = %d, want 1", session.reconnectAttempt)
			}
			if len(world.conns) != 1 {
				t.Fatalf("conns = %d, want the failed attempt alone", len(world.conns))
			}
			if test.policy == reconnectOff {

				for _, event := range session.connectionStory {
					if event.kind == connectionEventReconnectStopped || event.kind == connectionEventReconnectWaiting {
						t.Fatalf("off policy recorded %v after a dial failure", event.kind)
					}
				}
			}
		})
	}
}

func TestAutomaticReconnectStopsForCredentialAndHostKeyErrors(t *testing.T) {
	for name, terminalError := range map[string]error{
		"authentication":           sshconn.ErrAuthFailed,
		"changed host key":         sshconn.ErrHostKeyChanged,
		"rejected host key":        sshconn.ErrHostKeyRejected,
		"unsupported VNC security": &rfb.UnsupportedSecurityError{Types: []uint32{30}},
	} {
		t.Run(name, func(t *testing.T) {
			state, world, connection, clock := reconnectingSession(t, reconnectForever)
			disconnectEstablished(connection, state)
			*clock += time.Second
			state.Wake()
			retry := world.conns[len(world.conns)-1]
			retry.set(func(status *sshconn.Status) {
				status.Phase = sshconn.PhaseFailed
				status.Err = terminalError
			})
			state.Wake()
			session := &state.sessions[0]
			if session.reconnectPending || session.reconnectAttempt != 0 {
				t.Fatalf("terminal error left reconnect %+v", session)
			}
		})
	}
}

// An RDP session the server ended on purpose (a logoff, or another connection
// taking the session, as when someone signs in at the computer) must not be
// redialed automatically: the retry would take the session back from whoever
// the server gave it to. A transport failure on the same connection still
// reconnects.
func TestAutomaticReconnectStopsForServerEndedRDPSession(t *testing.T) {
	serverEnded := fmt.Errorf("%w: %w", sshconn.ErrDisconnected, fmt.Errorf("rdp: %w", rdp.ErrSessionEnded))
	networkLost := fmt.Errorf("%w: %w", sshconn.ErrDisconnected, fmt.Errorf("rdp: %w", errors.New("read: connection reset by peer")))
	for _, test := range []struct {
		name    string
		phase   sshconn.Phase
		err     error
		pending bool
	}{
		{name: "the server ended the session", phase: sshconn.PhaseClosed, err: serverEnded},
		{name: "the server ended the dial", phase: sshconn.PhaseFailed, err: serverEnded},
		{name: "the network dropped", phase: sshconn.PhaseClosed, err: networkLost, pending: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, connection, _ := reconnectingSession(t, reconnectForever)
			connection.set(func(status *sshconn.Status) {
				status.Phase = test.phase
				status.Err = test.err
			})
			state.Wake()
			session := &state.sessions[0]
			if session.reconnectPending != test.pending {
				t.Fatalf("reconnect pending = %v, want %v", session.reconnectPending, test.pending)
			}
			if !test.pending && session.reconnectAttempt != 0 {
				t.Fatalf("reconnect attempt = %d, want none", session.reconnectAttempt)
			}
		})
	}
}

func TestCancelCloseAndManualReconnectCancelScheduledAttempt(t *testing.T) {
	t.Run("cancel button", func(t *testing.T) {
		state, _, connection, _ := reconnectingSession(t, reconnectThree)
		disconnectEstablished(connection, state)
		canvas, texts := paintedTexts(state)
		if !contains(texts, "Reconnect attempt 1") || !hasHit(canvas, hitConnCancelReconnect) {
			t.Fatalf("countdown page texts=%q hits=%v", texts, canvas.Hits())
		}
		state.Click(hitConnCancelReconnect)
		if state.sessions[0].reconnectPending || !state.sessions[0].showLog {
			t.Fatal("cancel did not stop the plan and reveal its result")
		}
	})

	t.Run("close tab", func(t *testing.T) {
		state, _, connection, _ := reconnectingSession(t, reconnectForever)
		disconnectEstablished(connection, state)
		state.closeSession(state.sessions[0].ID)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if _, scheduled := canvas.NextFrame(); scheduled {
			t.Fatal("closed reconnecting tab left a delayed frame")
		}
	})

	t.Run("manual reconnect", func(t *testing.T) {
		state, world, connection, _ := reconnectingSession(t, reconnectForever)
		disconnectEstablished(connection, state)
		session := &state.sessions[0]
		state.Click(hitConnCancelReconnect)
		result := state.Key(gfx.KeyEvent{Target: terminalHit(state, 0), Key: gfx.KeyEnter})
		if len(world.conns) != 2 || session.reconnectPending || session.reconnectAttempt != 0 {
			t.Fatalf("manual reconnect result=%+v conns=%d pending=%v attempt=%d", result, len(world.conns), session.reconnectPending, session.reconnectAttempt)
		}
	})
}

func TestTurningReconnectOffCancelsWaitingSessions(t *testing.T) {
	state, _, connection, _ := reconnectingSession(t, reconnectForever)
	disconnectEstablished(connection, state)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	clickSettingsChoiceInRow(t, state, state.messages.SettingsConnectionReconnect, state.settingsReconnectLabel(reconnectOff))
	if state.connectionReconnect != reconnectOff || state.sessions[0].reconnectPending {
		t.Fatalf("policy=%v pending=%v", state.connectionReconnect, state.sessions[0].reconnectPending)
	}
}

func TestTheReconnectCountdownNeverRunsUnderTheButtons(t *testing.T) {
	state, _, connection, _ := reconnectingSession(t, reconnectThree)
	disconnectEstablished(connection, state)
	for _, size := range []gfx.Size{{Width: 1400, Height: 900}, {Width: 360, Height: 420}} {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		var countdown gfx.Rect
		var values []string
		for _, text := range canvas.Texts() {
			values = append(values, text.Value)
			visible := strings.TrimSuffix(text.Value, "…")
			if visible != "" && strings.HasPrefix(state.sessions[0].reconnectText, visible) {
				countdown = text.Bounds
			}
		}
		if countdown.Width == 0 {
			t.Fatalf("%v: the countdown is not on the page: %q", size, values)
		}
		for _, id := range []gfx.ID{hitConnLog, hitConnExport, hitConnClose, hitConnCancelReconnect} {
			hit, ok := hitByID(&canvas, id)
			if !ok {
				t.Fatalf("%v: button %d is missing", size, id)
			}
			if countdown.X+countdown.Width > hit.Bounds.X+0.5 && hit.Bounds.X+hit.Bounds.Width > countdown.X {
				t.Errorf("%v: countdown %+v runs under button %d at %+v", size, countdown, id, hit.Bounds)
			}
		}
	}
}

func TestReconnectCountdownIsFullyVisible(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.TraditionalChinese, i18n.English} {
		t.Run(language.String(), func(t *testing.T) {
			state, _, connection, _ := reconnectingSession(t, reconnectThree)
			state.setLanguage(language)
			disconnectEstablished(connection, state)

			size := gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			full := state.sessions[0].reconnectText
			var values []string
			var available float32
			for _, text := range canvas.Texts() {
				values = append(values, text.Value)
				visible := strings.TrimSuffix(text.Value, "…")
				if visible != "" && strings.HasPrefix(full, visible) {
					available = text.Bounds.Width
				}
				if text.Value != full {
					continue
				}
				if width := canvas.TextWidthWeight(text.Value, text.Style.Size, text.Style.Weight); width > text.Bounds.Width+0.5 {
					t.Fatalf("countdown %q is %.1f wide in a %.1f box", text.Value, width, text.Bounds.Width)
				}
				snapshot := app.Snapshot{Width: int(size.Width), Height: int(size.Height), Texts: canvas.Texts(), Hits: canvas.Hits()}
				for _, problem := range headless.CheckLayout(snapshot) {
					t.Errorf("%s %q %s at %+v", problem.Kind, problem.Text, problem.Detail, problem.Bounds)
				}
				return
			}
			t.Fatalf("full countdown %q is %.1f wide in a %.1f box: %q", full, canvas.TextWidthWeight(full, metrics.FontSizeS, gfx.WeightRegular), available, values)
		})
	}
}

// The armed wake runs on the window loop and actually redials, so a timer that
// only remembers a deadline cannot pass this test.
func TestBackgroundReconnectTimerDispatchesThroughPost(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	var wake func()
	options.PostAfter = func(d time.Duration, fn func()) func() {
		if d <= 0 {
			t.Fatalf("delay = %v, want the reconnect backoff", d)
		}
		wake = fn
		return func() { wake = nil }
	}
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	disconnectEstablished(connection, state)
	if !state.sessions[0].reconnectPending {
		t.Fatal("session is not pending reconnect")
	}
	if wake == nil || state.sessions[0].reconnectStop == nil {
		t.Fatal("reconnect wake was not scheduled")
	}

	dialed := len(world.conns)
	now += time.Hour
	wake()
	if state.sessions[0].reconnectPending {
		t.Fatal("the wake did not advance the reconnect")
	}
	if len(world.conns) != dialed+1 {
		t.Fatalf("the wake dialed %d connections, want one more", len(world.conns)-dialed)
	}
}

func TestCancelReconnectStopsTheScheduledWake(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	stopped := false
	options.PostAfter = func(time.Duration, func()) func() {
		return func() { stopped = true }
	}
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	disconnectEstablished(connection, state)

	state.cancelReconnect(&state.sessions[0])
	if !stopped || state.sessions[0].reconnectStop != nil {
		t.Fatalf("stopped=%v wake set=%v after cancelReconnect", stopped, state.sessions[0].reconnectStop != nil)
	}
}

// A desktop session that a redirection ended on a refused or missing password
// is not redialed: the next logon would be refused the same way.
func TestARefusedRedirectionPartwayIsNotRedialed(t *testing.T) {
	ended := fmt.Errorf("%w: %w", sshconn.ErrDisconnected, fmt.Errorf("%w: refused", rdp.ErrAuthFailed))
	if !reconnectTerminalError(ended) {
		t.Fatalf("%v is redialed", ended)
	}
	if dropped := fmt.Errorf("%w: reset", sshconn.ErrDisconnected); reconnectTerminalError(dropped) {
		t.Fatalf("%v is not redialed", dropped)
	}
}
