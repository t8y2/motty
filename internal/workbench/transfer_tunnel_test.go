package workbench

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/zmodem"
)

// tszOverFakeShell runs the real tsz with its terminal wired to the session's
// fake shell, so the session sees the announcement and whatever tsz writes.
func tszOverFakeShell(t *testing.T, shell *fakeShell, dir string, names ...string) {
	t.Helper()
	remoteOverFakeShell(t, shell, dir, "tsz", names...)
}

// remoteOverFakeShell runs the real program with its terminal wired to the
// session's fake shell.
func remoteOverFakeShell(t *testing.T, shell *fakeShell, dir, program string, args ...string) {
	t.Helper()
	path, err := exec.LookPath(program)
	if err != nil {
		t.Skip(program + " is not installed")
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var mu sync.Mutex
	shell.onWrite = func(p []byte) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = stdin.Write(p)
	}
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				shell.say(string(buf[:n]))
			}
			if err != nil {
				return
			}
		}
	}()
}

// An SSH session opens trzsz's tunnel beside the shell: the file arrives whole
// and no protocol byte goes through the terminal.
func TestATrzszDownloadUsesTheTunnelOverSSH(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	remote, local := t.TempDir(), t.TempDir()
	payload := bytes.Repeat([]byte("tunnel payload\x00\x1b\xff"), 200000)
	if err := os.WriteFile(filepath.Join(remote, "big.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	var dialed []string
	fake.mu.Lock()
	fake.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = append(dialed, address)
		var d net.Dialer
		return d.DialContext(ctx, network, address)
	}
	fake.mu.Unlock()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return local, nil }
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	tszOverFakeShell(t, shell, remote, "big.bin")
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	before := len(shell.typed())
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the download", func() bool {
		got, err := os.ReadFile(filepath.Join(local, "big.bin"))
		return err == nil && bytes.Equal(got, payload) && session.transfer.phase == transferNone
	})
	if len(dialed) != 1 || !isLoopbackPort(dialed[0]) {
		t.Fatalf("dialed %v, want one loopback port", dialed)
	}
	if typed := shell.typed()[before:]; bytes.Contains([]byte(typed), []byte("#")) {
		t.Fatalf("protocol bytes went through the terminal: %q", typed)
	}
}

// An upload goes through the tunnel the same way.
func TestATrzszUploadUsesTheTunnelOverSSH(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	source, remote := t.TempDir(), t.TempDir()
	payload := bytes.Repeat([]byte("upload over a tunnel\x00\x1b\xff"), 200000)
	path := filepath.Join(source, "up.bin")
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	var dialed []string
	fake.mu.Lock()
	fake.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = append(dialed, address)
		var d net.Dialer
		return d.DialContext(ctx, network, address)
	}
	fake.mu.Unlock()
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	remoteOverFakeShell(t, shell, remote, "trz")
	waitUntil(t, state, "the upload", func() bool {
		got, err := os.ReadFile(filepath.Join(remote, "up.bin"))
		return err == nil && bytes.Equal(got, payload) && session.transfer.phase == transferNone
	})
	if len(dialed) != 1 || !isLoopbackPort(dialed[0]) {
		t.Fatalf("dialed %v, want one loopback port", dialed)
	}
}

// A shell that drops in the middle of a transfer ends it: the card closes and
// the half-written file goes, on the next wake, with nothing calling abandon
// by hand.
func TestADroppedShellEndsARunningTransfer(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := make([]byte, 400000)
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "big.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload)}}, zmodem.SendOptions{Window: 2048})
	answers := 0
	shell.onWrite = func(p []byte) {
		if answers < 3 {
			answers++
			sender.Feed(p)
			shell.say(string(sender.TakeOutput(nil)))
		}
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the transfer to run", func() bool {
		return session.transfer.phase == transferRunning && session.transfer.progress.Name == "big.bin"
	})
	shell.mu.Lock()
	shell.onWrite = nil // the loop reads it on its own goroutine
	shell.mu.Unlock()
	state.closeDisconnectedShell(session)
	waitUntil(t, state, "the transfer to end", func() bool { return session.transfer.phase == transferNone })
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("the dropped transfer left %v", entries)
	}
}

// A tunnel write waits until the remote takes the bytes. A remote that stops
// reading must not hold up the window when the tab closes: ending the
// transfer closes the tunnel first, which frees the write.
func TestClosingATabDuringAStalledTunnelUploadDoesNotHang(t *testing.T) {
	state, session, _ := transferState(t)
	local, remote := net.Pipe() // a write blocks until the other end reads
	defer remote.Close()
	transfer := &session.transfer
	*transfer = fileTransfer{phase: transferOffered, sessionID: session.ID, sending: true, protocol: transferTrzsz}
	transfer.tunnel = newTunnelShell(local)
	transfer.engine = newStuckEngine()
	done := make(chan struct{})
	go func() {
		defer close(done)
		state.startTransfer(session, transfer.engine)
		time.Sleep(50 * time.Millisecond) // the loop is inside the blocked write
		state.abandonTransfer(session)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the window hung on a tunnel the remote stopped reading")
	}
}

// The cancel button ends a transfer whose tunnel the remote stopped reading.
func TestCancellingAStalledTunnelTransferEndsIt(t *testing.T) {
	state, session, _ := transferState(t)
	local, remote := net.Pipe()
	defer remote.Close()
	transfer := &session.transfer
	*transfer = fileTransfer{phase: transferOffered, sessionID: session.ID, sending: true, protocol: transferTrzsz}
	transfer.tunnel = newTunnelShell(local)
	transfer.engine = newStuckEngine()
	state.startTransfer(session, transfer.engine)
	time.Sleep(50 * time.Millisecond) // the loop is inside the blocked write
	state.cancelTransfer(session)
	waitUntil(t, state, "the cancelled transfer to end", func() bool { return session.transfer.phase == transferNone })
}

// stuckEngine always has bytes to send, like an upload whose window the
// remote never empties. It ends when it is aborted or cancelled, as a real
// engine does.
type stuckEngine struct {
	zmodem.Engine
	ended *atomic.Bool
}

func newStuckEngine() stuckEngine { return stuckEngine{ended: new(atomic.Bool)} }

func (stuckEngine) Feed([]byte) {}
func (e stuckEngine) TakeOutput(dst []byte) []byte {
	if e.ended.Load() {
		return dst
	}
	return append(dst, make([]byte, 64<<10)...)
}
func (e stuckEngine) Finished() bool          { return e.ended.Load() }
func (e stuckEngine) Settled() bool           { return e.ended.Load() }
func (stuckEngine) Err() error                { return nil }
func (stuckEngine) Progress() zmodem.Progress { return zmodem.Progress{} }
func (stuckEngine) Timeout()                  {}
func (e stuckEngine) Abort(error)             { e.ended.Store(true) }
func (e stuckEngine) Cancel()                 { e.ended.Store(true) }
func (stuckEngine) Leftover() []byte          { return nil }
func (stuckEngine) Close()                    {}

// When the tunnel cannot be opened, the transfer goes through the terminal as
// before.
func TestATrzszDownloadFallsBackWhenTheTunnelFails(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	remote, local := t.TempDir(), t.TempDir()
	payload := []byte("over the terminal\n")
	if err := os.WriteFile(filepath.Join(remote, "small.txt"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("administratively prohibited")
	}
	fake.mu.Unlock()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return local, nil }
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	tszOverFakeShell(t, shell, remote, "small.txt")
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the download", func() bool {
		got, err := os.ReadFile(filepath.Join(local, "small.txt"))
		return err == nil && bytes.Equal(got, payload) && session.transfer.phase == transferNone
	})
}

func isLoopbackPort(address string) bool {
	host, port, err := net.SplitHostPort(address)
	return err == nil && host == "127.0.0.1" && port != "" && port != "0"
}
