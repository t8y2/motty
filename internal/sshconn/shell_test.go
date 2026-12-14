package sshconn

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/buildinfo"
	"motty/internal/termsize"
)

// connect dials a test server and waits for the connection to be usable.
func connect(t *testing.T, server *testServer) *harness {
	t.Helper()
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	return h
}

// shellOutput collects a shell's output until want is present or time runs out.
type shellWatcher struct {
	t       *testing.T
	shell   *Shell
	wakes   chan struct{}
	buffer  []byte
	scratch []byte
}

func openShell(t *testing.T, h *harness, cols, rows int) *shellWatcher {
	t.Helper()
	return openShellWith(t, h, ShellConfig{Cols: cols, Rows: rows})
}

func openShellWith(t *testing.T, h *harness, config ShellConfig) *shellWatcher {
	t.Helper()
	watcher := &shellWatcher{t: t, wakes: make(chan struct{}, 1)}
	config.Notify = func() {
		select {
		case watcher.wakes <- struct{}{}:
		default:
		}
	}
	shell, err := h.conn.OpenShell(config)
	if err != nil {
		t.Fatal(err)
	}
	watcher.shell = shell
	t.Cleanup(shell.Close)
	return watcher
}

func (w *shellWatcher) until(description string, ready func(output string) bool) string {
	w.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		w.buffer = w.shell.Drain(w.buffer)
		if ready(string(w.buffer)) {
			return string(w.buffer)
		}
		select {
		case <-w.wakes:
		case <-deadline:
			w.t.Fatalf("timed out waiting for %s; output so far %q", description, w.buffer)
		}
	}
}

func (w *shellWatcher) waitDone() {
	w.t.Helper()
	select {
	case <-w.shell.Done():
	case <-time.After(10 * time.Second):
		w.t.Fatal("the shell did not end")
	}
}

// echoShell greets, then echoes input in upper case until it reads "exit\r".
func echoShell(shell *fakeShell) {
	shell.Channel.Write([]byte("welcome\r\n$ "))
	buffer := make([]byte, 256)
	for {
		n, err := shell.Channel.Read(buffer)
		if err != nil {
			return
		}
		text := string(buffer[:n])
		if strings.Contains(text, "exit\r") {
			shell.exit(0)
			return
		}
		shell.Channel.Write([]byte(strings.ToUpper(text)))
	}
}

func passwordServer(t *testing.T, shell func(*fakeShell)) *testServer {
	return startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = shell
	})
}

// A restricted gateway ends the connection when it is asked for a second
// channel, so neither the system probe nor the shell-integration probe may
// run on one.
func TestARestrictedGatewayIsAskedForNoChannelBeyondItsShell(t *testing.T) {
	for _, banner := range []string{"SSH-2.0-BHostSSH_7.0", "SSH-2.0-SSHD_0.7.6"} {
		t.Run(banner, func(t *testing.T) {
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.version = banner
				server.oneChannel = true
				server.shell = echoShell
			})
			h := connect(t, server)
			w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
			w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
			if system := h.conn.Status().System; system != SystemUnknown {
				t.Fatalf("the gateway was probed for its system anyway: %v", system)
			}
			if !w.shell.Write([]byte("exit\r")) {
				t.Fatal("writing to the shell failed")
			}
			w.waitDone()
		})
	}
}

// A gateway with a menu of its own may end the connection on an env request it
// does not implement, before the shell starts. An unrecognized banner must be
// sent only the pty and shell requests that Xshell and ssh send.
func TestAGatewayThatRejectsLocaleRequestsStillStartsAShell(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-Erlang"
		server.envFatal = true
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	_, _, _, env, _ := fakeShellState(server)
	if locale, ok := env["LANG"]; ok {
		t.Fatalf("the gateway was sent LANG=%q", locale)
	}
	if value, ok := env["COLORTERM"]; ok {
		t.Fatalf("the gateway was sent COLORTERM=%q", value)
	}
	if value, ok := env["TERM_PROGRAM"]; ok {
		t.Fatalf("the gateway was sent TERM_PROGRAM=%q", value)
	}
	if !w.shell.Write([]byte("exit\r")) {
		t.Fatal("writing to the shell failed")
	}
	w.waitDone()
}

// A gateway may advertise an OpenSSH banner and still permit only an
// interactive login. The probe that makes it end the connection is then the
// only sign that the probes were what it refused, and the connection must say
// so: the host can only be reached again without them.
func TestAGatewayThatLooksLikeOpenSSHIsRecognizedByItsProbeRefusal(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.execFatal = true
		server.shell = echoShell
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	status := h.phase(PhaseClosed)
	if !status.ProbeRefused {
		t.Fatalf("the refused probe was not reported: %+v", status)
	}
	if !errors.Is(status.Err, ErrDisconnected) {
		t.Fatalf("close error = %v, want a disconnect", status.Err)
	}
}

// A host confined to the interactive session is sent the pty and shell requests
// only, as Xshell and ssh are, even when its banner names an implementation the
// probes usually trust.
func TestAnInteractiveOnlyHostGetsOnlyPtyAndShell(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.execFatal = true
		server.shell = echoShell
	})
	h := dial(t, server, func(config *Config) { config.InteractiveOnly = true })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	if system := h.conn.Status().System; system != SystemUnknown {
		t.Fatalf("an interactive-only host was probed for its system: %v", system)
	}
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	_, _, _, env, _ := fakeShellState(server)
	if locale, ok := env["LANG"]; ok {
		t.Fatalf("an interactive-only host was sent LANG=%q", locale)
	}
	if value, ok := env["COLORTERM"]; ok {
		t.Fatalf("an interactive-only host was sent COLORTERM=%q", value)
	}
	if !w.shell.Write([]byte("exit\r")) {
		t.Fatal("writing to the shell failed")
	}
	w.waitDone()
}

// A connection that carries one service of its own — a file transport, say —
// sends no system probe beside it: where a server allows only the session the
// connection is for, a probe could take its place.
func TestANoProbesConnectionIsNotProbedForItsSystem(t *testing.T) {
	probed := make(chan struct{}, 1)
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.execChannel = func(ssh.Channel) { probed <- struct{}{} }
	})
	h := dial(t, server, func(config *Config) { config.NoProbes = true })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	select {
	case <-probed:
		t.Fatal("a no-probes connection was sent a system probe")
	case <-time.After(200 * time.Millisecond):
	}
	if system := h.conn.Status().System; system != SystemUnknown {
		t.Fatalf("a no-probes connection was probed for its system: %v", system)
	}
}

func TestShellRunsOnAPtyAndCarriesDataBothWays(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShell(t, h, 80, 24)

	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	term, cols, rows, env, _ := fakeShellState(server)
	if term != "xterm-256color" || cols != 80 || rows != 24 {
		t.Errorf("pty = %q %dx%d, want xterm-256color 80x24", term, cols, rows)
	}
	if !strings.Contains(strings.ToLower(env["LANG"]), "utf") {
		t.Errorf("LANG = %q, want a UTF-8 locale", env["LANG"])
	}
	if env["COLORTERM"] != "truecolor" {
		t.Errorf("COLORTERM = %q, want truecolor", env["COLORTERM"])
	}
	if env["TERM_PROGRAM"] != buildinfo.TerminalProgram || env["TERM_PROGRAM_VERSION"] != buildinfo.Version {
		t.Errorf("TERM_PROGRAM = %q %q, want %q %q",
			env["TERM_PROGRAM"], env["TERM_PROGRAM_VERSION"], buildinfo.TerminalProgram, buildinfo.Version)
	}

	if !w.shell.Write([]byte("ls\r")) {
		t.Fatal("Write refused")
	}
	w.until("the echo", func(output string) bool { return strings.HasSuffix(output, "LS\r") })

	w.shell.Resize(termsize.Size{Cols: 132, Rows: 43, PixelWidth: 1320, PixelHeight: 731})
	w.shell.Resize(termsize.Size{Cols: 100, Rows: 30, PixelWidth: 1000, PixelHeight: 510}) // queued behind the first: only the last needs to arrive
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, _, _, _, resizes := fakeShellState(server)
		if len(resizes) > 0 && resizes[len(resizes)-1] == [4]int{100, 30, 1000, 510} {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("window changes = %v, want ending in 100x30 cells and 1000x510 pixels", resizes)
		}
		time.Sleep(5 * time.Millisecond)
	}

	w.shell.Write([]byte("exit\r"))
	w.waitDone()
	if err := w.shell.Err(); err != nil {
		t.Errorf("clean exit reported %v", err)
	}
	if w.shell.Write([]byte("x")) {
		t.Error("Write succeeded after the shell ended")
	}
}

// A host with a remote charset keeps the server's own locale, but the color
// depth belongs to this terminal, not to the charset: COLORTERM still reaches
// the shell.
func TestARemoteCharsetHostStillGetsTheColorDepth(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, SkipUTF8Locale: true})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	_, _, _, env, _ := fakeShellState(server)
	if locale, ok := env["LANG"]; ok {
		t.Fatalf("a remote-charset host was sent LANG=%q", locale)
	}
	if env["COLORTERM"] != "truecolor" {
		t.Fatalf("COLORTERM = %q, want truecolor", env["COLORTERM"])
	}
	if env["TERM_PROGRAM"] != buildinfo.TerminalProgram {
		t.Fatalf("TERM_PROGRAM = %q, want %q", env["TERM_PROGRAM"], buildinfo.TerminalProgram)
	}
	if !w.shell.Write([]byte("exit\r")) {
		t.Fatal("writing to the shell failed")
	}
	w.waitDone()
}

func TestCommandShellUsesItsOwnPTYAndCarriesInteractiveInput(t *testing.T) {
	const command = "docker exec -it 0f1e2d3c4b5a /bin/sh"
	seen := make(chan string, 1)
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
	})
	server.command = func(got string, channel ssh.Channel) {
		seen <- got
		_, _ = channel.Write([]byte("inside$ "))
		buffer := make([]byte, 64)
		n, _ := channel.Read(buffer)
		_, _ = channel.Write(buffer[:n])
		_ = channel.Close()
	}
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 92, Rows: 30, Command: command})
	w.until("container prompt", func(output string) bool { return strings.Contains(output, "inside$ ") })
	if got := <-seen; got != command {
		t.Fatalf("executed %q, want %q", got, command)
	}
	term, cols, rows, env, _ := fakeShellState(server)
	if term != "xterm-256color" || cols != 92 || rows != 30 || !strings.Contains(strings.ToLower(env["LANG"]), "utf") {
		t.Fatalf("PTY=%s %dx%d environment=%v", term, cols, rows, env)
	}
	if !w.shell.Write([]byte("echo ok\r")) {
		t.Fatal("command PTY rejected input")
	}
	w.until("interactive echo", func(output string) bool { return strings.Contains(output, "echo ok\r") })
}

// A server whose terminals erase with Control+H by default, AIX for one, echoes
// Backspace as ^? unless the pty request says which byte erases.
func TestPtyRequestNamesTheByteBackspaceSends(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	w := openShell(t, connect(t, server), 80, 24)
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if erase := ptyErase(server); erase != 0x7f {
		t.Fatalf("pty erase = %#x, want the DEL that Backspace sends", erase)
	}
}

// A host whose Backspace key sends Ctrl+H asks for that byte as the pty's erase
// character too, so the server's line editor and the key agree.
func TestPtyRequestNamesTheEraseByteAHostChose(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
	})
	w := openShellWith(t, connect(t, server), ShellConfig{Cols: 80, Rows: 24, Erase: 0x08})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if erase := ptyErase(server); erase != 0x08 {
		t.Fatalf("pty erase = %#x, want the Ctrl+H the host chose", erase)
	}
}

// ptyMode reads the value of opcode from the server's most recent pty-req.
func ptyMode(server *testServer, opcode uint8) (uint32, bool) {
	server.mu.Lock()
	shell := server.lastShell
	server.mu.Unlock()
	shell.mu.Lock()
	modes := []byte(shell.modes)
	shell.mu.Unlock()
	for ; len(modes) >= 5 && modes[0] != 0; modes = modes[5:] {
		if modes[0] == opcode {
			return binary.BigEndian.Uint32(modes[1:5]), true
		}
	}
	return 0, false
}

// ptyErase reads the erase character the pty request named for the server's
// shell session.
func ptyErase(server *testServer) uint32 {
	erase, _ := ptyMode(server, ssh.VERASE)
	return erase
}

// Default SSH shells request RFC 8160 IUTF8 so canonical-mode line editing
// erases multibyte UTF-8 characters atomically; hosts with SkipUTF8Locale
// omit it.
func TestPtyRequestEnablesIUTF8ByDefaultAndSkipsForLegacyCharset(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
	})
	w := openShell(t, connect(t, server), 80, 24)
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if value, ok := ptyMode(server, ttyOpIUTF8); !ok || value != 1 {
		t.Fatalf("default SSH shell pty IUTF8 = (%d, %v), want (1, true)", value, ok)
	}

	legacy := openShellWith(t, connect(t, server), ShellConfig{Cols: 80, Rows: 24, SkipUTF8Locale: true})
	legacy.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if value, ok := ptyMode(server, ttyOpIUTF8); ok {
		t.Fatalf("SkipUTF8Locale shell should not send IUTF8, got (%d, true)", value)
	}
}

// fakeShellState reads the single shell session the server is running.
func fakeShellState(server *testServer) (term string, cols, rows int, env map[string]string, resizes [][4]int) {
	server.mu.Lock()
	shell := server.lastShell
	server.mu.Unlock()
	if shell == nil {
		return "", 0, 0, nil, nil
	}
	return shell.state()
}

// The pty request names the text area in pixels. Left to ssh.Session's own
// RequestPty the server would see eight pixels per cell, and a program that
// lays images out by the character cell, as the kitty graphics protocol does,
// would size them to that placeholder.
func TestPtyRequestCarriesTheTextAreaPixels(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, PixelWidth: 800, PixelHeight: 408})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	server.mu.Lock()
	shell := server.lastShell
	server.mu.Unlock()
	if shell == nil {
		t.Fatal("no shell was opened")
	}
	if width, height := shell.ptyPixels(); width != 800 || height != 408 {
		t.Fatalf("pty pixels = %dx%d, want the text area's 800x408", width, height)
	}
	w.shell.Write([]byte("exit\r"))
	w.waitDone()
}

func TestShellReportsTheExitStatus(t *testing.T) {
	server := passwordServer(t, func(shell *fakeShell) {
		shell.Channel.Write([]byte("bye\r\n"))
		shell.exit(3)
	})
	h := connect(t, server)
	w := openShell(t, h, 80, 24)
	w.waitDone()
	var exit *ssh.ExitError
	if err := w.shell.Err(); !errors.As(err, &exit) || exit.ExitStatus() != 3 {
		t.Fatalf("Err = %v, want exit status 3", err)
	}
	if output := w.until("the farewell", func(output string) bool { return strings.Contains(output, "bye") }); !strings.Contains(output, "bye\r\n") {
		t.Fatalf("output lost at exit: %q", output)
	}
}

func TestShellOutputIsBoundedAndNothingIsLost(t *testing.T) {
	const total = 8 << 20
	server := passwordServer(t, func(shell *fakeShell) {
		chunk := bytes.Repeat([]byte("0123456789abcdef"), 1024) // 16 KiB
		for sent := 0; sent < total; sent += len(chunk) {
			if _, err := shell.Channel.Write(chunk); err != nil {
				return
			}
		}
		shell.exit(0)
	})
	h := connect(t, server)
	w := openShell(t, h, 80, 24)

	received, peak := 0, 0
	deadline := time.After(30 * time.Second)
	for received < total {
		if pending := w.shell.Pending(); pending > peak {
			peak = pending
		}
		w.scratch = w.shell.Drain(w.scratch[:0])
		received += len(w.scratch)
		if len(w.scratch) == 0 {
			select {
			case <-w.wakes:
			case <-deadline:
				t.Fatalf("stalled after %d of %d bytes", received, total)
			}
		}
		time.Sleep(time.Millisecond) // a slow consumer
	}
	if received != total {
		t.Fatalf("received %d bytes, want %d", received, total)
	}
	if peak > maxPendingOutput+64*1024 {
		t.Fatalf("buffered up to %d bytes with a slow reader; the limit is %d", peak, maxPendingOutput)
	}
}

func TestClosingAShellWhoseOutputIsNeverReadReleasesItsGoroutines(t *testing.T) {
	var written atomic.Int64
	server := passwordServer(t, func(shell *fakeShell) {
		chunk := bytes.Repeat([]byte("x"), 32*1024)
		for {
			n, err := shell.Channel.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	})
	h := connect(t, server)
	w := openShell(t, h, 80, 24)
	// Nobody drains: the reader fills the buffer and blocks.
	deadline := time.Now().Add(10 * time.Second)
	for w.shell.Pending() < maxPendingOutput {
		if time.Now().After(deadline) {
			t.Fatalf("the buffer only reached %d bytes", w.shell.Pending())
		}
		time.Sleep(time.Millisecond)
	}
	w.shell.Close()
	w.waitDone()
}

func TestInputQueueIsBoundedAndKeepsOrder(t *testing.T) {
	var queue inputQueue
	queue.init(nil)
	if !queue.put(inputItem{data: []byte("a")}) {
		t.Fatal("first put refused")
	}
	queue.putResize(termsize.Size{Cols: 10, Rows: 10, PixelWidth: 100, PixelHeight: 100})
	queue.putResize(termsize.Size{Cols: 20, Rows: 20, PixelWidth: 200, PixelHeight: 210})
	queue.put(inputItem{data: []byte("b")})
	items, ok := queue.take()
	if !ok || len(items) != 3 || string(items[0].data) != "a" || items[1].size.Cols != 20 || items[1].size.PixelHeight != 210 || string(items[2].data) != "b" {
		t.Fatalf("items = %+v ok=%v, want a, resize 20 cells at 200x210 pixels, b", items, ok)
	}
	if queue.put(inputItem{data: make([]byte, maxPendingInput+1)}) {
		t.Fatal("an input larger than the backlog limit was queued")
	}
	queue.close()
	if queue.put(inputItem{data: []byte("late")}) {
		t.Fatal("put succeeded on a closed queue")
	}
	if _, ok := queue.take(); ok {
		t.Fatal("take on a closed empty queue reported more")
	}
}

func TestShellWakesForRejectedFocusReportWhenInputDrains(t *testing.T) {
	wakes := make(chan struct{}, 1)
	shell := &Shell{notify: func() { wakes <- struct{}{} }}
	shell.input.init(shell.wake)
	if !shell.Write(make([]byte, maxPendingInput)) || shell.Write([]byte("\x1b[O")) {
		t.Fatal("the full input queue should refuse the focus report")
	}
	select {
	case <-wakes:
		t.Fatal("shell woke before the queue freed space")
	default:
	}
	if _, ok := shell.input.take(); !ok {
		t.Fatal("no input to drain")
	}
	select {
	case <-wakes:
	default:
		t.Fatal("no wake when the rejected input became writable")
	}
	if !shell.Write([]byte("\x1b[O")) {
		t.Fatal("focus report could not be retried")
	}
	items, _ := shell.input.take()
	if len(items) != 1 || string(items[0].data) != "\x1b[O" {
		t.Fatalf("retried input = %v", items)
	}
	select {
	case <-wakes:
		t.Fatal("a normal drain woke the shell again")
	default:
	}
}

type dispatchProbe struct {
	wrote chan struct{}
	done  chan struct{}
}

func (probe *dispatchProbe) Write(p []byte) (int, error) {
	probe.wrote <- struct{}{}
	return len(p), nil
}

func (probe *dispatchProbe) Close() error {
	close(probe.done)
	return nil
}

// BenchmarkShellInputDispatch measures the application-side asynchronous hop
// from accepting one typed byte until the SSH writer goroutine receives it.
// It deliberately excludes network RTT and remote PTY echo.
func BenchmarkShellInputDispatch(b *testing.B) {
	shell := &Shell{}
	shell.input.init(shell.wake)
	probe := &dispatchProbe{wrote: make(chan struct{}), done: make(chan struct{})}
	go shell.sendLoop(probe)
	b.Cleanup(func() {
		shell.input.close()
		<-probe.done
	})
	b.ReportAllocs()
	for b.Loop() {
		if !shell.Write([]byte{'x'}) {
			b.Fatal("input was refused")
		}
		<-probe.wrote
	}
}

func TestOpenShellNeedsAConnectedConn(t *testing.T) {
	server := passwordServer(t, echoShell)
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	if _, err := h.conn.OpenShell(ShellConfig{Cols: 80, Rows: 24}); err == nil {
		t.Fatal("OpenShell succeeded before the connection was ready")
	}
}

func TestKeepAliveTimeoutWhileProbeIsInFlightDoesNotReportProbeRefused(t *testing.T) {
	probeStarted := make(chan struct{}, 1)
	releaseProbe := make(chan struct{})
	t.Cleanup(func() { close(releaseProbe) })
	// Keepalives are answered until the probe is in flight, then go silent like
	// a link whose round trip exceeds the timeout. The timeout can therefore
	// only expire with the probe already running, however slow the runner is.
	var probing atomic.Bool
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.shell = echoShell
		server.exec = func(string) (string, uint32) { return "Linux\n", 0 }
		server.request = func(_ *ssh.ServerConn, request *ssh.Request) {
			if !probing.Load() {
				_ = request.Reply(true, nil)
			}
		}
		server.command = func(_ string, channel ssh.Channel) {
			probing.Store(true)
			select {
			case probeStarted <- struct{}{}:
			default:
			}
			<-releaseProbe
			_ = channel.Close()
		}
	})
	h := dial(t, server, func(config *Config) {
		config.KeepAlive = KeepAliveConfig{Interval: 10 * time.Millisecond, Timeout: 30 * time.Millisecond}
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)

	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		h.conn.ProbeShell(context.Background())
	}()
	select {
	case <-probeStarted:
	case <-time.After(time.Second):
		t.Fatal("ProbeShell did not start")
	}

	status := h.phase(PhaseClosed)
	<-probeDone
	if !errors.Is(status.Err, ErrKeepAliveTimeout) {
		t.Fatalf("close error = %v, want ErrKeepAliveTimeout", status.Err)
	}
	if status.ProbeRefused {
		t.Fatalf("keepalive timeout while probe was in flight falsely reported ProbeRefused: %+v", status)
	}
}

func TestTimedOutShellProbeBeforeNetworkDropDoesNotReportProbeRefused(t *testing.T) {
	probeStarted := make(chan struct{}, 1)
	releaseProbe := make(chan struct{})
	t.Cleanup(func() { close(releaseProbe) })
	var serverConn atomic.Pointer[ssh.ServerConn]
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.shell = echoShell
		server.exec = func(string) (string, uint32) { return "Linux\n", 0 }
		server.request = func(conn *ssh.ServerConn, request *ssh.Request) {
			serverConn.Store(conn)
			_ = request.Reply(true, nil)
		}
		server.command = func(_ string, channel ssh.Channel) {
			select {
			case probeStarted <- struct{}{}:
			default:
			}
			<-releaseProbe
			_ = channel.Close()
		}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	if _, err := h.conn.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	h.conn.ProbeShell(ctx)

	if conn := serverConn.Load(); conn != nil {
		_ = conn.Close()
	} else {
		t.Fatal("serverConn was not captured")
	}
	status := h.phase(PhaseClosed)
	if status.ProbeRefused {
		t.Fatalf("timed-out ProbeShell before disconnect falsely reported ProbeRefused: %+v", status)
	}
}

// A server that has run one probe permits them. A later probe that fails on a
// poor link, followed by the link dropping, is the network's doing and must not
// be reported as the server refusing probes.
func TestTransportEndingAfterAnAnsweredProbeDoesNotReportProbeRefused(t *testing.T) {
	var serverConn atomic.Pointer[ssh.ServerConn]
	var commands atomic.Int32
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.shell = echoShell
		server.request = func(conn *ssh.ServerConn, request *ssh.Request) {
			serverConn.Store(conn)
			_ = request.Reply(true, nil)
		}
		server.refuseCommand = func(command string) bool {
			return command != remoteSystemCommand && commands.Add(1) > 1
		}
		server.command = func(_ string, channel ssh.Channel) {
			_, _ = channel.Write([]byte("sh\n"))
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
			_ = channel.Close()
		}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	if _, err := h.conn.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	// The command ran and exited non-zero: still an answer.
	h.conn.ProbeShell(context.Background())
	if !h.conn.Status().ProbesAnswered {
		t.Fatal("a probe the server ran was not reported as answered")
	}
	// The next one fails, then the link goes.
	h.conn.ProbeShell(context.Background())
	if conn := serverConn.Load(); conn != nil {
		_ = conn.Close()
	} else {
		t.Fatal("serverConn was not captured")
	}
	status := h.phase(PhaseClosed)
	if status.ProbeRefused {
		t.Fatalf("a link that dropped after an answered probe was reported as a probe refusal: %+v", status)
	}
}

var _ = io.EOF
