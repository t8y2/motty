package workbench

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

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

func (stalledShellProbe) UploadIntegration(context.Context, string, string, string) (string, error) {
	panic("cannot upload without a shell path")
}

func (stalledShellProbe) PtyShellIntegration(string, string) (string, bool) {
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
