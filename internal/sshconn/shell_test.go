package sshconn

import (
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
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

func TestOpenShellLangLocale(t *testing.T) {
	newServer := func(version, probeOutput string) *testServer {
		return startServer(t, func(server *testServer) {
			server.version = version
			server.password = "secret"
			server.shell = echoShell
			// A standard OpenSSH server answers the system probe; refusing it
			// would mark command sessions refused and drop the env request.
			server.exec = func(string) (string, uint32) { return probeOutput, 0 }
		})
	}
	server := newServer("SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13", "kernel=Linux\ncutf8=1\n")

	t.Run("omits LANG and sends LC_CTYPE=C.UTF-8 on Ubuntu banner without local UTF-8 locale", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		w := openShell(t, connect(t, server), 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if value, ok := env["LANG"]; ok {
			t.Fatalf("OpenShell sent LANG=%q without a local UTF-8 locale; want omitted so server keeps its default locale", value)
		}
		if got := env["LC_CTYPE"]; got != "C.UTF-8" {
			t.Fatalf("OpenShell sent LC_CTYPE=%q on Ubuntu banner without a local UTF-8 locale; want C.UTF-8", got)
		}
	})

	t.Run("primary shell on generic banner with cutf8=0 omits fallback LC_CTYPE", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		legacy := newServer("SSH-2.0-OpenSSH_7.4", "kernel=Linux\ncutf8=0\n")
		h := dial(t, legacy, func(config *Config) {
			config.PrimaryShell = true
		})
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		h.phase(PhasePasswordPrompt)
		h.conn.SubmitPassword("secret")
		h.phase(PhaseConnected)
		w := openShell(t, h, 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(legacy)
		if value, ok := env["LANG"]; ok {
			t.Fatalf("primary shell sent LANG=%q on cutf8=0 host; want omitted", value)
		}
		if value, ok := env["LC_CTYPE"]; ok {
			t.Fatalf("primary shell sent LC_CTYPE=%q on generic banner with cutf8=0; want omitted", value)
		}
	})

	t.Run("cached cutf8=0 suppresses fallback LC_CTYPE even on Ubuntu banner", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		h := connect(t, server)
		h.conn.setCUTF8Support(false)
		w := openShell(t, h, 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if value, ok := env["LC_CTYPE"]; ok {
			t.Fatalf("OpenShell sent LC_CTYPE=%q when cached probe reported cutf8=0; want omitted", value)
		}
	})

	t.Run("cached cutf8=1 allows fallback LC_CTYPE on generic banner", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		generic := newServer("SSH-2.0-OpenSSH_9.0", "kernel=Linux\ncutf8=1\n")
		h := connect(t, generic)
		h.conn.setCUTF8Support(true)
		w := openShell(t, h, 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(generic)
		if got := env["LC_CTYPE"]; got != "C.UTF-8" {
			t.Fatalf("OpenShell sent LC_CTYPE=%q when cached probe reported cutf8=1; want C.UTF-8", got)
		}
	})

	t.Run("Windows banner suppresses fallback LC_CTYPE", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		win := newServer("SSH-2.0-OpenSSH_for_Windows_9.5", "kernel=Windows\n")
		w := openShell(t, connect(t, win), 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(win)
		if value, ok := env["LC_CTYPE"]; ok {
			t.Fatalf("OpenShell sent LC_CTYPE=%q for Windows OpenSSH banner; want omitted", value)
		}
	})

	t.Run("allowsFallbackCUTF8 matches cached probe and banner whitelist", func(t *testing.T) {
		unknown := newAuxiliaryProbes()
		confirmed := newAuxiliaryProbes()
		confirmed.cUTF8Known, confirmed.cUTF8Supported = true, true
		denied := newAuxiliaryProbes()
		denied.cUTF8Known, denied.cUTF8Supported = true, false

		for _, tc := range []struct {
			name   string
			probes *auxiliaryProbes
			banner string
			want   bool
		}{
			{"generic unprobed", unknown, "SSH-2.0-OpenSSH_7.4", false},
			{"nil probes generic", nil, "SSH-2.0-OpenSSH_9.0", false},
			{"ubuntu unprobed", unknown, "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13", true},
			{"debian unprobed", unknown, "SSH-2.0-OpenSSH_9.2p1 Debian-2+deb12u2", true},
			{"windows unprobed", unknown, "SSH-2.0-OpenSSH_for_Windows_9.5", false},
			{"darwin unprobed", unknown, "SSH-2.0-OpenSSH_9.8 macOS", false},
			{"freebsd unprobed", unknown, "SSH-2.0-OpenSSH_9.5 FreeBSD-20231004", false},
			{"cached allow overrides generic", confirmed, "SSH-2.0-OpenSSH_9.0", true},
			{"cached deny overrides ubuntu", denied, "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13", false},
		} {
			if got := allowsFallbackCUTF8(tc.probes, tc.banner); got != tc.want {
				t.Fatalf("%s: allowsFallbackCUTF8() = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("remoteSystemProbe treats missing locale as cutf8=0", func(t *testing.T) {
		probe := remoteSystemProbe()
		if !strings.Contains(probe, "else echo cutf8=0; fi") {
			t.Fatalf("remoteSystemProbe should emit cutf8=0 when locale is missing, got %q", probe)
		}
		if strings.Contains(probe, "else echo cutf8=1; fi") {
			t.Fatalf("remoteSystemProbe must not emit cutf8=1 when locale is missing, got %q", probe)
		}
	})

	t.Run("parseCUTF8Probe", func(t *testing.T) {
		for _, tc := range []struct {
			out       string
			supported bool
			ok        bool
		}{
			{"kernel=Linux\ncutf8=1\n", true, true},
			{"kernel=Linux\ncutf8=0\n", false, true},
			{"kernel=Linux\n", false, false},
		} {
			got, ok := parseCUTF8Probe(tc.out)
			if got != tc.supported || ok != tc.ok {
				t.Fatalf("parseCUTF8Probe(%q) = (%v, %v), want (%v, %v)", tc.out, got, ok, tc.supported, tc.ok)
			}
		}
	})

	t.Run("forwards local UTF-8 locale", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "zh_CN.UTF-8")
		w := openShell(t, connect(t, server), 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if got := env["LANG"]; got != "zh_CN.UTF-8" {
			t.Fatalf("OpenShell sent LANG=%q, want zh_CN.UTF-8", got)
		}
		if value, ok := env["LC_CTYPE"]; ok {
			t.Fatalf("OpenShell sent LC_CTYPE=%q when local LANG is UTF-8; want omitted", value)
		}
	})

	t.Run("SetEnv overrides LANG", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "en_US.UTF-8")
		w := openShellWith(t, connect(t, server), ShellConfig{
			Cols:   80,
			Rows:   24,
			SetEnv: map[string]string{"LANG": "zh_CN.UTF-8"},
		})
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if got := env["LANG"]; got != "zh_CN.UTF-8" {
			t.Fatalf("OpenShell sent LANG=%q, want zh_CN.UTF-8 from SetEnv", got)
		}
	})

	t.Run("SetEnv locale suppresses fallback LC_CTYPE", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		for _, tc := range []struct {
			name string
			env  map[string]string
		}{
			{name: "LANG", env: map[string]string{"LANG": "zh_CN.UTF-8"}},
			{name: "LC_ALL", env: map[string]string{"LC_ALL": "C"}},
			{name: "LC_CTYPE", env: map[string]string{"LC_CTYPE": "POSIX"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := openShellWith(t, connect(t, server), ShellConfig{
					Cols:   80,
					Rows:   24,
					SetEnv: tc.env,
				})
				w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
				_, _, _, env, _ := fakeShellState(server)
				for key, want := range tc.env {
					if got := env[key]; got != want {
						t.Fatalf("OpenShell sent %s=%q, want %q", key, got, want)
					}
				}
				if _, explicitlySet := tc.env["LC_CTYPE"]; !explicitlySet {
					if value, ok := env["LC_CTYPE"]; ok {
						t.Fatalf("OpenShell sent fallback LC_CTYPE=%q when SetEnv specifies %s", value, tc.name)
					}
				}
			})
		}
	})

	t.Run("SkipUTF8Locale omits LANG and LC_CTYPE", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		w := openShellWith(t, connect(t, server), ShellConfig{
			Cols:           80,
			Rows:           24,
			SkipUTF8Locale: true,
		})
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if value, ok := env["LANG"]; ok {
			t.Fatalf("SkipUTF8Locale shell sent LANG=%q", value)
		}
		if value, ok := env["LC_CTYPE"]; ok {
			t.Fatalf("SkipUTF8Locale shell sent LC_CTYPE=%q", value)
		}
	})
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

var _ = io.EOF
