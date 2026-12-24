package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"
)

// A shell that drops and is reopened is a new shell: its login command asks for
// the host's login command password again, and Motty has to answer it again even
// though the prompt is the same line the old shell showed.
func TestSavedLoginCommandPasswordIsSentAgainAfterReconnect(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	state.hosts[0].LoginCommand = "su"
	host := state.hosts[0]
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(hostLoginPasswordName(host), "rootpw"); err != nil {
		t.Fatal(err)
	}

	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	first := connection.shell(t)
	answerLoginCommandPassword(t, state, first, &now, 0)

	disconnectEstablished(connection, state)
	now += time.Second
	state.Wake()
	if len(world.conns) != 2 {
		t.Fatalf("reconnect dialed %d connections, want 2", len(world.conns))
	}
	retry := world.conns[1]
	retry.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	second := retry.shell(t)
	if second == first {
		t.Fatal("reconnect reused the old shell")
	}
	answerLoginCommandPassword(t, state, second, &now, 1)
}

func answerLoginCommandPassword(t *testing.T, state *State, shell *fakeShell, now *time.Duration, shellIndex int) {
	t.Helper()
	shell.say("deploy@prod:~$ ")
	state.Wake()
	// The test connection has no shell integration prober, so the shell keeps
	// the grace period an integration that never reports is given.
	*now += loginCommandGrace + 100*time.Millisecond
	state.Wake()
	if got := shell.typed(); !strings.Contains(got, "su\r") {
		t.Fatalf("shell %d input = %q, want the login command line", shellIndex, got)
	}
	shell.say("su\r\nPassword: ")
	state.Wake()
	*now += 200 * time.Millisecond
	state.Wake()
	if got := shell.typed(); !strings.Contains(got, "rootpw\r") {
		t.Fatalf("shell %d input = %q, want the login command password", shellIndex, got)
	}
}
