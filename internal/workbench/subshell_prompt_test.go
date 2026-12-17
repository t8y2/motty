package workbench

import (
	"testing"

	"motty/internal/sshconn"
)

// A login command such as sudo -s leaves the parent shell's OSC 133 C open
// while the subshell takes over. The subshell's re-injected integration uses
// the same token, so its first OSC 133 D arrives while that command still looks
// running. The first prompt is about to redraw itself over the initial prompt;
// breaking the row first leaves the old prompt behind and shows two rows.
func TestSubshellReinjectionRedrawsOnePromptRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	term := newTerminal(40, 12)
	term.shell = &fakeShell{}
	term.screen.SetPromptToken("t")
	term.screen.Write([]byte("\x1b]133;A;motty=t\x07$ \x1b]133;B;motty=t\x07"))
	term.screen.Write([]byte("sudo -s\r\n\x1b]133;C;motty=t\x07root@host:~# "))
	session := &Session{ID: 1, term: term}
	marker := sshconn.IntegrationReadyMarker("t")
	term.injection = terminalInjection{
		phase:          injectionSuppressing,
		token:          "t",
		marker:         marker,
		subshellActive: true,
	}
	if _, applied := state.applyInjection(session, append([]byte("activation echoed"), marker...)); !applied {
		t.Fatal("the integration ready marker did not end the hidden activation")
	}
	term.screen.Write([]byte("\x1b]133;D;0;motty=t\x07\x1b]133;A;motty=t\x07\r\x1b[2Kroot@host:~# \x1b]133;B;motty=t\x07"))

	const want = "$ sudo -s\nroot@host:~#"
	if got := term.screen.Text(); got != want {
		t.Fatalf("rows after subshell re-injection:\n got %q\nwant %q", got, want)
	}
}
