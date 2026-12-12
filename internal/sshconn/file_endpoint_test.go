package sshconn

import (
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

func newTestShell(conn *Conn) *Shell {
	s := &Shell{transport: conn}
	s.input.ready = sync.NewCond(&s.input.mu)
	return s
}

func TestShellWriteOnlyBumpsInputGenOnSubmit(t *testing.T) {
	conn := &Conn{}
	shell := newTestShell(conn)
	base := conn.ShellInputGen()
	sub := conn.NewFileSubsystem(&ssh.Client{}, base, false, true, "host-a")

	for _, key := range [][]byte{[]byte("l"), []byte("s"), []byte(" "), []byte("\x1b[A"), []byte("\t")} {
		if !shell.Write(key) {
			t.Fatalf("Write(%q) returned false", key)
		}
		if got := conn.ShellInputGen(); got != base {
			t.Fatalf("ordinary input %q bumped ShellInputGen from %d to %d", key, base, got)
		}
		if sub.NeedsReverify(true) {
			t.Fatalf("ordinary input %q unexpectedly triggered NeedsReverify(true)", key)
		}
	}

	if !shell.Write([]byte("\r")) {
		t.Fatal("Write(\\r) returned false")
	}
	if got := conn.ShellInputGen(); got != base+1 {
		t.Fatalf("submit input did not bump ShellInputGen: got %d, want %d", got, base+1)
	}
	if !sub.NeedsReverify(true) {
		t.Fatal("expected NeedsReverify(true) after submit input at initial home")
	}
	if sub.NeedsReverify(false) {
		t.Fatal("did not expect NeedsReverify(false) outside initial home on primary")
	}
}

func TestMultipleFileSubsystemsTrackReverifyIndependently(t *testing.T) {
	conn := &Conn{}
	shell := newTestShell(conn)

	first := conn.NewFileSubsystem(&ssh.Client{}, conn.ShellInputGen(), false, true, "host-a")
	if !shell.Write([]byte("1\r")) {
		t.Fatal("Write failed")
	}
	second := conn.NewFileSubsystem(&ssh.Client{}, conn.ShellInputGen(), false, true, "host-b")

	if !first.NeedsReverify(true) {
		t.Fatal("older subsystem should still need reverify after newer subsystem opened")
	}
	if second.NeedsReverify(true) {
		t.Fatal("newer subsystem opened after input should not need reverify")
	}
}
