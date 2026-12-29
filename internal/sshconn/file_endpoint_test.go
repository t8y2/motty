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
	baseWrite := conn.ShellWriteGen()

	// Primary-backed endpoint hits while (primary, client, inputGen, writeGen) match.
	conn.CacheFileEndpoint(primary, primary, base, baseWrite, true, "host-a", "boot-a")
	id, bootID, usedPrimary, ok := conn.CachedFileEndpoint(primary, primary, base, baseWrite)
	if !ok || !usedPrimary || id != "host-a" || bootID != "boot-a" {
		t.Fatalf("expected cache hit for primary, got id=%q bootID=%q usedPrimary=%v ok=%v", id, bootID, usedPrimary, ok)
	}

	// Mismatched client or primary misses.
	if _, _, _, ok := conn.CachedFileEndpoint(primary, other, base, baseWrite); ok {
		t.Fatal("expected cache miss for different client")
	}
	if _, _, _, ok := conn.CachedFileEndpoint(other, primary, base, baseWrite); ok {
		t.Fatal("expected cache miss for different primary")
	}

	// Single-key input without CR/LF does not bump ShellInputGen, but must bump
	// ShellWriteGen and invalidate the endpoint cache (bastion shortcut safety).
	if !shell.Write([]byte("2")) {
		t.Fatal("Write failed")
	}
	if conn.ShellInputGen() != base {
		t.Fatalf("single-key write unexpectedly bumped ShellInputGen: got %d, want %d", conn.ShellInputGen(), base)
	}
	if conn.ShellWriteGen() == baseWrite {
		t.Fatal("single-key write did not bump ShellWriteGen")
	}
	if _, _, _, ok := conn.CachedFileEndpoint(primary, primary, conn.ShellInputGen(), conn.ShellWriteGen()); ok {
		t.Fatal("expected cache miss after single-key shell write without Enter")
	}
	// Even passing the pre-write snapshot must miss because CachedFileEndpoint
	// validates against the live generations.
	if _, _, _, ok := conn.CachedFileEndpoint(primary, primary, base, baseWrite); ok {
		t.Fatal("expected cache miss when caller passes stale generation snapshot after shell write")
	}

	// Submit input bumps both inputGen and writeGen and misses.
	genBeforeSubmit := conn.ShellInputGen()
	writeBeforeSubmit := conn.ShellWriteGen()
	conn.CacheFileEndpoint(primary, primary, genBeforeSubmit, writeBeforeSubmit, true, "host-a", "boot-a")
	if !shell.Write([]byte("cd /tmp\r")) {
		t.Fatal("Write failed")
	}
	if _, _, _, ok := conn.CachedFileEndpoint(primary, primary, conn.ShellInputGen(), conn.ShellWriteGen()); ok {
		t.Fatal("expected cache miss after shell submit bumped inputGen/writeGen")
	}

	// RejectDedicatedFileClient clears the cache.
	gen := conn.ShellInputGen()
	writeGen := conn.ShellWriteGen()
	conn.CacheFileEndpoint(primary, primary, gen, writeGen, true, "host-b", "boot-b")
	conn.RejectDedicatedFileClient(other)
	if _, _, _, ok := conn.CachedFileEndpoint(primary, primary, gen, writeGen); ok {
		t.Fatal("expected cache cleared after RejectDedicatedFileClient")
	}

	// Connections with uncertain endpoint continuity (proxy jumps, relays,
	// gateway banners) must never cache.
	proxied := &Conn{config: Config{ProxyJumps: []Endpoint{{Host: "bastion"}}}}
	proxied.CacheFileEndpoint(primary, primary, 0, 0, true, "host-p", "boot-p")
	if _, _, _, ok := proxied.CachedFileEndpoint(primary, primary, 0, 0); ok {
		t.Fatal("expected proxied connection to skip endpoint caching")
	}
	relayed := &Conn{config: Config{Relays: map[Endpoint]Relay{{Host: "relay"}: {}}}}
	relayed.CacheFileEndpoint(primary, primary, 0, 0, true, "host-r", "boot-r")
	if _, _, _, ok := relayed.CachedFileEndpoint(primary, primary, 0, 0); ok {
		t.Fatal("expected relayed connection to skip endpoint caching")
	}
	gateway := &Conn{}
	gateway.status.ServerVersion = "SSH-2.0-JumpServer_KoKo"
	gateway.CacheFileEndpoint(primary, primary, 0, 0, true, "host-g", "boot-g")
	if _, _, _, ok := gateway.CachedFileEndpoint(primary, primary, 0, 0); ok {
		t.Fatal("expected gateway banner connection to skip endpoint caching")
	}
}
