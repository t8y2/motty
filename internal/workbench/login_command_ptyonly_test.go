package workbench

import (
	"testing"
	"time"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// A bastion that refuses the auxiliary command session the uploaded integration
// needs gets the pty-only directory hook instead. That hook reports the folder
// with OSC 7 but never the OSC 133 prompt markers, so a login command must not
// wait out the prompt-reporting grace for a prompt it will never send: it runs
// at the ordinary quiet deadline, as it did before the pty fallback existed.
func TestLoginCommandRunsAtTheQuietDeadlineOnAPtyOnlyIntegration(t *testing.T) {
	state, shell, now := loginCommandSession(t, "echo hi")
	session := &state.sessions[0]
	t0 := session.term
	token := t0.folderToken
	marker := sshconn.IntegrationReadyMarker(token)

	// Model the pty-only directory hook settling: hidden window, then its ready
	// marker, in a shell whose prompt markers are absent by design.
	t0.injection = terminalInjection{
		phase:  injectionSuppressing,
		marker: marker,
		token:  token,
		probe:  shellProbe{kind: shellkind.POSIX, directoryOnly: true},
	}
	if _, applied := state.applyInjection(session, []byte(marker)); !applied {
		t.Fatal("the pty-only ready marker was not recognized")
	}

	// The shell draws its prompt and stays quiet; nothing reports OSC 133.
	shell.say("$ ")
	state.Wake()

	// One quiet interval (not the multi-second prompt grace) is enough to type.
	*now += loginCommandQuiet + 20*time.Millisecond
	state.Wake()
	if got := shell.typed(); got != "echo hi\r" {
		t.Fatalf("login command after %v = %q, want it typed at the quiet deadline rather than waiting the %v prompt grace", loginCommandQuiet, got, loginCommandGrace)
	}
}
