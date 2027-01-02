package tailscale

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

const sampleStatus = `{
  "Version": "1.80.0",
  "BackendState": "Running",
  "Self": {
    "HostName": "laptop",
    "DNSName": "laptop.tailnet-abc.ts.net.",
    "OS": "macOS",
    "TailscaleIPs": ["100.101.102.103", "fd7a:115c:a1e0::1"]
  },
  "Peer": {
    "nodekey:aaa": {
      "HostName": "nas",
      "DNSName": "nas.tailnet-abc.ts.net.",
      "OS": "linux",
      "TailscaleIPs": ["100.64.0.1", "fd7a:115c:a1e0::2"],
      "Online": true
    },
    "nodekey:bbb": {
      "HostName": "",
      "DNSName": "workstation.tailnet-abc.ts.net.",
      "OS": "windows",
      "TailscaleIPs": ["fd7a:115c:a1e0::3"],
      "Online": false
    },
    "nodekey:ccc": {
      "HostName": "a-router",
      "DNSName": "a-router.tailnet-abc.ts.net.",
      "OS": "linux",
      "TailscaleIPs": ["100.64.0.2"],
      "Online": true
    },
    "nodekey:ddd": {
      "HostName": "addressless",
      "Online": true
    }
  }
}`

func TestParseStatusReadsPeersOrderedOnlineFirstByName(t *testing.T) {
	status, err := ParseStatus([]byte(sampleStatus))
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running() || status.BackendState != "Running" {
		t.Fatalf("BackendState = %q", status.BackendState)
	}
	if status.Self.HostName != "laptop" || status.Self.Address() != "100.101.102.103" {
		t.Fatalf("Self = %+v", status.Self)
	}
	if len(status.Peers) != 3 {
		t.Fatalf("peers = %+v, want 3 usable peers", status.Peers)
	}
	got := make([]string, len(status.Peers))
	for index, peer := range status.Peers {
		got[index] = peer.Name()
	}
	want := []string{"a-router", "nas", "workstation"}
	if !slices.Equal(got, want) {
		t.Fatalf("peer order = %v, want %v", got, want)
	}
	nas := status.Peers[1]
	if nas.Address() != "100.64.0.1" || nas.OS != "linux" || !nas.Online || nas.MagicDNS() != "nas.tailnet-abc.ts.net" {
		t.Fatalf("nas = %+v", nas)
	}
	workstation := status.Peers[2]
	if workstation.Address() != "fd7a:115c:a1e0::3" || workstation.Online {
		t.Fatalf("workstation = %+v", workstation)
	}
}

func TestPeerNameAndAddressFallbacks(t *testing.T) {
	tests := []struct {
		name  string
		peer  Peer
		label string
		addr  string
		magic string
	}{
		{name: "host name", peer: Peer{HostName: "nas", DNSName: "nas.tailnet.ts.net."}, label: "nas", magic: "nas.tailnet.ts.net"},
		{name: "dns label", peer: Peer{DNSName: "workstation.tailnet.ts.net."}, label: "workstation", magic: "workstation.tailnet.ts.net"},
		{name: "address", peer: Peer{Addresses: []string{"100.64.0.9"}}, label: "100.64.0.9", addr: "100.64.0.9"},
		{name: "ipv4 preferred", peer: Peer{Addresses: []string{"fd7a::1", "100.64.0.2"}}, label: "100.64.0.2", addr: "100.64.0.2"},
		{name: "zone dropped", peer: Peer{Addresses: []string{"fe80::1%en0", "100.64.0.3"}}, label: "100.64.0.3", addr: "100.64.0.3"},
		{name: "unusable", peer: Peer{Addresses: []string{"not-an-address", "fe80::1%en0"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.peer.Address(); got != test.addr {
				t.Errorf("Address() = %q, want %q", got, test.addr)
			}
			if got := test.peer.Name(); got != test.label {
				t.Errorf("Name() = %q, want %q", got, test.label)
			}
			if got := test.peer.MagicDNS(); got != test.magic {
				t.Errorf("MagicDNS() = %q, want %q", got, test.magic)
			}
		})
	}
}

func TestParseStatusRejectsBrokenJSON(t *testing.T) {
	if _, err := ParseStatus([]byte("not json")); err == nil {
		t.Fatal("ParseStatus accepted invalid JSON")
	}
}

func TestParseStatusStoppedBackendHasNoRunningState(t *testing.T) {
	status, err := ParseStatus([]byte(`{"BackendState":"Stopped","Peer":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if status.Running() {
		t.Fatal("Stopped backend reported as running")
	}
	if len(status.Peers) != 0 {
		t.Fatalf("peers = %+v", status.Peers)
	}
}

func TestStatusRunErrorReportsDisconnectedDaemon(t *testing.T) {
	for _, stderr := range []string{
		"failed to connect to local tailscaled; it doesn't appear to be running (X11? $XDG_RUNTIME_DIR?)",
		"Tailscale is not running",
		"needs login",
	} {
		err := statusRunError(errors.New("exit status 1"), stderr)
		if !errors.Is(err, ErrNotConnected) {
			t.Errorf("statusRunError(%q) = %v, want ErrNotConnected", stderr, err)
		}
	}
	err := statusRunError(errors.New("exit status 1"), "permission denied")
	if err == nil || errors.Is(err, ErrNotConnected) {
		t.Fatalf("unexpected error for unknown failure: %v", err)
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("error dropped the diagnostic text: %v", err)
	}
	if err := statusRunError(context.DeadlineExceeded, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline error = %v", err)
	}
	if err := statusRunError(context.Canceled, "Tailscale is not running"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotConnected) {
		t.Fatalf("canceled error = %v", err)
	}
}

func TestFallbackPathsPerPlatform(t *testing.T) {
	darwin := fallbackPaths("darwin", func(string) string { return "" }, "/Users/me")
	for _, want := range []string{
		"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
		"/usr/local/bin/tailscale",
		"/opt/homebrew/bin/tailscale",
		"/Users/me/bin/tailscale",
	} {
		if !slices.Contains(darwin, want) {
			t.Errorf("darwin paths %v lack %q", darwin, want)
		}
	}
	windows := fallbackPaths("windows", func(key string) string {
		return map[string]string{"ProgramFiles": `C:\Program Files\`, "LocalAppData": `C:\Users\me\AppData\Local`}[key]
	}, `C:\Users\me`)
	if !slices.Contains(windows, `C:\Program Files\Tailscale\tailscale.exe`) {
		t.Errorf("windows paths %v lack the Program Files install", windows)
	}
	if !slices.Contains(windows, `C:\Users\me\AppData\Local\Tailscale\tailscale.exe`) {
		t.Errorf("windows paths %v lack the user install", windows)
	}
	linux := fallbackPaths("linux", func(string) string { return "" }, "/home/me")
	if !slices.Contains(linux, "/usr/bin/tailscale") || !slices.Contains(linux, "/home/me/.local/bin/tailscale") {
		t.Errorf("linux paths = %v", linux)
	}
}

func TestCappedBufferKeepsTheFirstLimitAndFlagsOverflow(t *testing.T) {
	buffer := &cappedBuffer{limit: 4}
	if n, err := buffer.Write([]byte("abcdef")); n != 6 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if buffer.buf.String() != "abcd" || !buffer.overflow {
		t.Fatalf("buffer = %q overflow=%v", buffer.buf.String(), buffer.overflow)
	}
}

func TestRunStatusHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runStatus(ctx, "tailscale"); !errors.Is(err, context.Canceled) {
		t.Fatalf("runStatus(canceled) = %v, want context.Canceled", err)
	}
}

func TestCappedBufferLimitsStreamCopies(t *testing.T) {
	buffer := &cappedBuffer{limit: 4}
	for _, chunk := range []string{"abcd", "ef"} {
		// As with a command pipe, let io.Copy choose the destination's fast path.
		source := io.LimitReader(strings.NewReader(chunk), int64(len(chunk)))
		if n, err := io.Copy(buffer, source); err != nil || n != int64(len(chunk)) {
			t.Fatalf("Copy = %d, %v", n, err)
		}
		if buffer.buf.String() != "abcd" || buffer.overflow != (chunk == "ef") {
			t.Fatalf("after %q: buffer = %q overflow=%v", chunk, buffer.buf.String(), buffer.overflow)
		}
	}
}
