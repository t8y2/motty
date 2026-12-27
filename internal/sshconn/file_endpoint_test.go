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

func TestCachedFileEndpointLifecycle(t *testing.T) {
	conn := &Conn{}
	shell := newTestShell(conn)
	primary := &ssh.Client{}
	other := &ssh.Client{}
	base := conn.ShellInputGen()

	// Primary-backed endpoint hits while (primary, client, inputGen) match.
	conn.CacheFileEndpoint(primary, primary, base, true, "host-a")
	id, usedPrimary, ok := conn.CachedFileEndpoint(primary, primary, base)
	if !ok || !usedPrimary || id != "host-a" {
		t.Fatalf("expected cache hit for primary, got id=%q usedPrimary=%v ok=%v", id, usedPrimary, ok)
	}

	// Mismatched client or primary misses.
	if _, _, ok := conn.CachedFileEndpoint(primary, other, base); ok {
		t.Fatal("expected cache miss for different client")
	}
	if _, _, ok := conn.CachedFileEndpoint(other, primary, base); ok {
		t.Fatal("expected cache miss for different primary")
	}

	// Submit input bumps inputGen and misses.
	if !shell.Write([]byte("cd /tmp\r")) {
		t.Fatal("Write failed")
	}
	if _, _, ok := conn.CachedFileEndpoint(primary, primary, conn.ShellInputGen()); ok {
		t.Fatal("expected cache miss after shell submit bumped inputGen")
	}

	// RejectDedicatedFileClient clears the cache.
	gen := conn.ShellInputGen()
	conn.CacheFileEndpoint(primary, primary, gen, true, "host-b")
	conn.RejectDedicatedFileClient(other)
	if _, _, ok := conn.CachedFileEndpoint(primary, primary, gen); ok {
		t.Fatal("expected cache cleared after RejectDedicatedFileClient")
	}
}
