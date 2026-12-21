package workbench

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// The interactive shell answers, but its SSH server never answers the
// separate exec request that asks which shell it is.
type stalledShellProbe struct {
	Connection
	release chan struct{}
}

func (p stalledShellProbe) ProbeShellResult(ctx context.Context) (string, shellkind.Kind, error) {
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	return "", shellkind.Unknown, ctx.Err()
}

func (stalledShellProbe) UploadIntegration(context.Context, string, string, string, sshconn.IntegrationOptions) (string, error) {
	panic("cannot upload without a shell path")
}

func (stalledShellProbe) PtyShellIntegration(string, string, sshconn.IntegrationOptions) (string, bool) {
	return "install\r", true
}

func TestSplitPaneTypingDoesNotWaitForStalledShellProbe(t *testing.T) {
	state, left, right := twoLivePanes(t)
	session := &state.sessions[1]
	tr := session.term
	tr.integrated = true
	tr.shell = kindShell{fakeShell: right}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		session.conn = stalledShellProbe{session.conn, release}
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		state.startInjection(session, tr.shell)
		state.applyOutput(session, []byte("\r\nuser@host:~$ "))
		synctest.Wait()
		var canvas gfx.Canvas
		state.requestInjectionFrames(&canvas)
		if _, ok := canvas.NextFrame(); ok {
			t.Fatal("an idle probe should wake the window itself")
		}
		state.typed(session, []byte("a"))
		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		state.typed(session, []byte("b"))
		state.requestInjectionFrames(&canvas)
		if delay, ok := canvas.NextFrame(); !ok || delay != injectionQuiet {
			t.Errorf("next wake in %v, want the end of the quiet period", delay)
		}
		state.advanceInjection(session, now+injectionQuiet-time.Millisecond)
		synctest.Wait()
		if len(tr.injection.result) != 0 || right.typed() != "" || left.typed() != "b" {
			t.Fatalf("before the prompt settles: left %q, right %q", left.typed(), right.typed())
		}

		now += injectionQuiet
		state.advanceInjection(session, now)
		synctest.Wait()
		state.advanceInjection(session, now)
		if got := right.typed(); got != "install\r" {
			t.Fatalf("at the quiet prompt wrote %q, want the fallback without waiting for the probe deadline", got)
		}
		state.applyOutput(session, sshconn.IntegrationReadyMarker(tr.folderToken))
		if right.typed() != "install\rab" || left.typed() != "b" || state.activeSessionID != session.ID {
			t.Fatalf("after release: left %q, right %q, focus %d", left.typed(), right.typed(), state.activeSessionID)
		}
	})
}

// Typing held behind the stalled probe must ask the window for a frame itself:
// otherwise the quiet-deadline wake only rides on an unrelated repaint such as
// the cursor blink, and a steady cursor leaves the keystroke stuck until the
// probe's multi-second timeout.
func TestTypingBehindStalledProbeWakesTheWindow(t *testing.T) {
	state, left, right := twoLivePanes(t)
	session := &state.sessions[1]
	tr := session.term
	tr.integrated = true
	tr.shell = kindShell{fakeShell: right}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		session.conn = stalledShellProbe{session.conn, release}
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		wakes := 0
		state.options.Invalidate = func() { wakes++ }
		state.startInjection(session, tr.shell)
		state.applyOutput(session, []byte("\r\nuser@host:~$ "))
		synctest.Wait()
		wakes = 0

		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "a"})
		if wakes == 0 {
			t.Fatal("text typed behind the stalled probe did not wake the window")
		}
		wakes = 0
		state.terminalKey(session, gfx.KeyEvent{Key: gfx.KeyEnter})
		if wakes == 0 {
			t.Fatal("key typed behind the stalled probe did not wake the window")
		}

		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		wakes = 0
		other := &state.sessions[0]
		state.terminalText(other.ID, app.TextEvent{Kind: app.TextInsert, Text: "b"})
		if wakes == 0 {
			t.Fatal("typing broadcast to a pane behind the stalled probe did not wake the window")
		}
		if left.typed() != "b" || right.typed() != "" {
			t.Fatalf("while the probe is stalled: left %q, right %q", left.typed(), right.typed())
		}
	})
}
