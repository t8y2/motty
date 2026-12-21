package x11fwd

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
)

func TestServerBuiltinForcesTheBuiltinServer(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "org.xquartz:0")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("no unix sockets: %v", err)
	}
	defer listener.Close()
	hub := NewHub()
	builtin := &fakeBuiltin{display: Display{Number: 0}, served: make(chan Setup, 1)}
	hub.SetBuiltin(builtin)
	// Even an explicit DISPLAY naming a reachable external server loses to
	// ServerBuiltin.
	grant, err := hub.Register(Environ{Display: socket, GOOS: "darwin", ExplicitDisplay: true, Server: ServerBuiltin})
	if err != nil || !grant.internal {
		t.Fatalf("builtin-only grant=%+v err=%v", grant, err)
	}
	if _, err := NewHub().Register(Environ{GOOS: "linux", Server: ServerBuiltin}); !errors.Is(err, ErrNoBuiltin) {
		t.Fatalf("builtin-only without a builtin: %v", err)
	}
}

func TestServerExternalNeverFallsBackToBuiltin(t *testing.T) {
	hub := NewHub()
	builtin := &fakeBuiltin{display: Display{Number: 0}, served: make(chan Setup, 1)}
	hub.SetBuiltin(builtin)
	// No external display at all.
	if _, err := hub.Register(Environ{GOOS: "linux", Server: ServerExternal}); !errors.Is(err, ErrNoDisplay) {
		t.Fatalf("external-only without a display: %v", err)
	}
	// An unreachable external display fails instead of using the builtin.
	socket := filepath.Join(t.TempDir(), "missing:0")
	if _, err := hub.Register(Environ{Display: socket, GOOS: "darwin", Server: ServerExternal}); err == nil {
		t.Fatal("external-only fell back to the builtin server")
	}
	// A reachable external display is used.
	reachable := filepath.Join(t.TempDir(), "org.xquartz:0")
	listener, err := net.Listen("unix", reachable)
	if err != nil {
		t.Skipf("no unix sockets: %v", err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	grant, err := hub.Register(Environ{Display: reachable, GOOS: "darwin", Server: ServerExternal})
	if err != nil || grant.internal {
		t.Fatalf("external-only reachable grant=%+v err=%v", grant, err)
	}
}

func TestServerModeStrings(t *testing.T) {
	for text, want := range map[string]ServerMode{"": ServerAuto, "auto": ServerAuto, "builtin": ServerBuiltin, "external": ServerExternal, "other": ServerAuto} {
		if got := ParseServerMode(text); got != want {
			t.Errorf("ParseServerMode(%q) = %v, want %v", text, got, want)
		}
	}
	for mode, text := range map[ServerMode]string{ServerAuto: "auto", ServerBuiltin: "builtin", ServerExternal: "external"} {
		if got := mode.String(); got != text {
			t.Errorf("%v.String() = %q, want %q", mode, got, text)
		}
	}
}
