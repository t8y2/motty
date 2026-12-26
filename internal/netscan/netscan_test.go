package netscan

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseTargets(t *testing.T) {
	t.Run("single IP", func(t *testing.T) {
		got, err := ParseTargets("192.168.1.42")
		if err != nil {
			t.Fatalf("ParseTargets failed: %v", err)
		}
		if len(got) != 1 || got[0].String() != "192.168.1.42" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("last octet range", func(t *testing.T) {
		got, err := ParseTargets("192.168.1.1-5")
		if err != nil {
			t.Fatalf("ParseTargets failed: %v", err)
		}
		if len(got) != 5 || got[0].String() != "192.168.1.1" || got[4].String() != "192.168.1.5" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("full IP range across octets", func(t *testing.T) {
		got, err := ParseTargets("192.168.1.254-192.168.2.2")
		if err != nil {
			t.Fatalf("ParseTargets failed: %v", err)
		}
		want := []string{"192.168.1.254", "192.168.1.255", "192.168.2.0", "192.168.2.1", "192.168.2.2"}
		if len(got) != len(want) {
			t.Fatalf("len=%d, want %d (%v)", len(got), len(want), got)
		}
		for i, w := range want {
			if got[i].String() != w {
				t.Fatalf("got[%d]=%s, want %s", i, got[i], w)
			}
		}
	})

	t.Run("CIDR /30 skips network and broadcast", func(t *testing.T) {
		got, err := ParseTargets("10.0.0.0/30")
		if err != nil {
			t.Fatalf("ParseTargets failed: %v", err)
		}
		if len(got) != 2 || got[0].String() != "10.0.0.1" || got[1].String() != "10.0.0.2" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("CIDR /32 includes single host", func(t *testing.T) {
		got, err := ParseTargets("10.0.0.7/32")
		if err != nil {
			t.Fatalf("ParseTargets failed: %v", err)
		}
		if len(got) != 1 || got[0].String() != "10.0.0.7" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("combined deduplicated sorted", func(t *testing.T) {
		got, err := ParseTargets("192.168.1.5, 192.168.1.1-3, 192.168.1.2")
		if err != nil {
			t.Fatalf("ParseTargets failed: %v", err)
		}
		want := []string{"192.168.1.1", "192.168.1.2", "192.168.1.3", "192.168.1.5"}
		if len(got) != len(want) {
			t.Fatalf("got %v", got)
		}
		for i, w := range want {
			if got[i].String() != w {
				t.Fatalf("got[%d]=%s, want %s", i, got[i], w)
			}
		}
	})

	t.Run("errors", func(t *testing.T) {
		if _, err := ParseTargets("   "); !errors.Is(err, ErrEmptyTarget) {
			t.Fatalf("empty: got %v", err)
		}
		if _, err := ParseTargets("192.168.1.10-5"); !errors.Is(err, ErrInvalidTarget) {
			t.Fatalf("reversed range: got %v", err)
		}
		if _, err := ParseTargets("10.0.0.0/8"); !errors.Is(err, ErrTooManyHosts) {
			t.Fatalf("too many hosts: got %v", err)
		}
		if _, err := ParseTargets("not-an-ip"); !errors.Is(err, ErrInvalidTarget) {
			t.Fatalf("invalid: got %v", err)
		}
		if _, err := ParseTargets("::ffff:192.168.1.0/120"); !errors.Is(err, ErrInvalidTarget) {
			t.Fatalf("IPv4-mapped IPv6 CIDR: got %v", err)
		}
		gotMapped, err := ParseTargets("::ffff:192.168.1.1/128")
		if err != nil || len(gotMapped) != 1 || gotMapped[0].String() != "192.168.1.1" {
			t.Fatalf("IPv4-mapped /128: got %v err=%v", gotMapped, err)
		}
	})
}

func TestParsePorts(t *testing.T) {
	got, err := ParsePorts("443, 22, 80-82, 22")
	if err != nil {
		t.Fatalf("ParsePorts failed: %v", err)
	}
	want := []uint16{22, 80, 81, 82, 443}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%d, want %d", i, got[i], want[i])
		}
	}

	if _, err := ParsePorts(""); !errors.Is(err, ErrEmptyPorts) {
		t.Fatalf("empty: got %v", err)
	}
	if _, err := ParsePorts("0"); !errors.Is(err, ErrInvalidPort) {
		t.Fatalf("port 0: got %v", err)
	}
	if _, err := ParsePorts("70000"); !errors.Is(err, ErrInvalidPort) {
		t.Fatalf("port 70000: got %v", err)
	}
	if _, err := ParsePorts("100-50"); !errors.Is(err, ErrInvalidPort) {
		t.Fatalf("reversed port range: got %v", err)
	}
	if ports, err := ParsePorts(PresetCommonPorts); err != nil || len(ports) < 20 {
		t.Fatalf("PresetCommonPorts invalid: len=%d err=%v", len(ports), err)
	}
}

func TestServiceAndProtocolDetection(t *testing.T) {
	if got := ServiceName(22); got != "SSH" {
		t.Fatalf("ServiceName(22)=%q", got)
	}
	if got := ServiceName(3389); got != "RDP" {
		t.Fatalf("ServiceName(3389)=%q", got)
	}
	if got := ServiceName(5900); got != "VNC" {
		t.Fatalf("ServiceName(5900)=%q", got)
	}
	if got := DetectProtocol(2222, "SSH-2.0-OpenSSH_9.6"); got != ProtocolSSH {
		t.Fatalf("DetectProtocol(2222, SSH banner)=%v", got)
	}
	if got := ServiceLabel(2222, "SSH-2.0-OpenSSH_9.6"); got != "SSH" {
		t.Fatalf("ServiceLabel(2222, SSH banner)=%q", got)
	}
	if got := DetectProtocol(5999, "RFB 003.008"); got != ProtocolVNC {
		t.Fatalf("DetectProtocol(5999, RFB banner)=%v", got)
	}
	if !ProtocolSSH.Connectable() || !ProtocolRDP.Connectable() || !ProtocolVNC.Connectable() {
		t.Fatal("SSH/RDP/VNC must be connectable")
	}
	if ProtocolHTTP.Connectable() {
		t.Fatal("HTTP should not be marked directly terminal/desktop connectable")
	}
}

func TestARPParsing(t *testing.T) {
	procContent := `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.1      0x1         0x2         aa:bb:cc:dd:ee:01     *        eth0
192.168.1.2      0x1         0x0         00:00:00:00:00:00     *        eth0
192.168.1.255    0x1         0x2         ff:ff:ff:ff:ff:ff     *        eth0
`
	m := parseProcNetARP(procContent)
	if len(m) != 1 || m[netip.MustParseAddr("192.168.1.1")] != "AA:BB:CC:DD:EE:01" {
		t.Fatalf("parseProcNetARP=%v", m)
	}

	macOutput := `? (192.168.1.1) at 0:1a:2b:3c:4d:5e on en0 ifscope [ethernet]
? (192.168.1.9) at (incomplete) on en0 ifscope [ethernet]
? (192.168.1.255) at ff:ff:ff:ff:ff:ff on en0 ifscope [ethernet]
`
	m = parseARPOutput(macOutput)
	if len(m) != 1 || m[netip.MustParseAddr("192.168.1.1")] != "00:1A:2B:3C:4D:5E" {
		t.Fatalf("parseARPOutput(unix)=%v", m)
	}

	winOutput := `
Interface: 192.168.1.10 --- 0x4
  Internet Address      Physical Address      Type
  192.168.1.1           10-20-30-40-50-60     dynamic
  192.168.1.255         ff-ff-ff-ff-ff-ff     static
`
	m = parseARPOutput(winOutput)
	if len(m) != 1 || m[netip.MustParseAddr("192.168.1.1")] != "10:20:30:40:50:60" {
		t.Fatalf("parseARPOutput(win)=%v", m)
	}
}

func TestScanPortsLocalListeners(t *testing.T) {
	// Start two real loopback TCP listeners: one speaking an SSH banner, one
	// speaking an RFB banner.
	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh: %v", err)
	}
	defer sshLn.Close()
	go func() {
		for {
			c, err := sshLn.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-OpenSSH_Test\r\n"))
			_ = c.Close()
		}
	}()

	vncLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen vnc: %v", err)
	}
	defer vncLn.Close()
	go func() {
		for {
			c, err := vncLn.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("RFB 003.008\n"))
			_ = c.Close()
		}
	}()

	// Reserve a closed port by closing its listener immediately.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen closed: %v", err)
	}
	closedPort := uint16(closedLn.Addr().(*net.TCPAddr).Port)
	_ = closedLn.Close()

	sshPort := uint16(sshLn.Addr().(*net.TCPAddr).Port)
	vncPort := uint16(vncLn.Addr().(*net.TCPAddr).Port)

	ports := []uint16{sshPort, vncPort, closedPort}
	var streamed []PortResult
	var lastDone, lastTotal int

	resolved, results, err := ScanPorts(
		context.Background(),
		"127.0.0.1",
		ports,
		PortScanOptions{Timeout: time.Second, BannerTimeout: 300 * time.Millisecond, Concurrency: 4},
		func(done, total int) { lastDone, lastTotal = done, total },
		func(p PortResult) { streamed = append(streamed, p) },
	)
	if err != nil {
		t.Fatalf("ScanPorts error: %v", err)
	}
	if resolved != "127.0.0.1" {
		t.Fatalf("resolved=%q", resolved)
	}
	if lastDone != 3 || lastTotal != 3 {
		t.Fatalf("progress=%d/%d", lastDone, lastTotal)
	}
	if len(results) != 2 || len(streamed) != 2 {
		t.Fatalf("results=%+v streamed=%+v", results, streamed)
	}
	byPort := map[uint16]PortResult{}
	for _, r := range results {
		byPort[r.Port] = r
	}
	if got := byPort[sshPort]; got.Protocol != ProtocolSSH || got.Service != "SSH" || !strings.HasPrefix(got.Banner, "SSH-2.0-OpenSSH_Test") {
		t.Fatalf("ssh result=%+v", got)
	}
	if got := byPort[vncPort]; got.Protocol != ProtocolVNC || got.Service != "VNC" || got.Banner != "RFB 003.008" {
		t.Fatalf("vnc result=%+v", got)
	}
}

func TestScanNetworkDiscoveryAndARPEnrichment(t *testing.T) {
	ip1 := netip.MustParseAddr("192.168.10.1")
	ip2 := netip.MustParseAddr("192.168.10.2")
	ip3 := netip.MustParseAddr("192.168.10.3")
	ip4 := netip.MustParseAddr("192.168.10.4")

	fakeDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, portStr, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(portStr)
		switch {
		case host == ip1.String() && (port == 22 || port == 80):
			c1, c2 := net.Pipe()
			go func() {
				if port == 22 {
					_, _ = c2.Write([]byte("SSH-2.0-OpenSSH_9.0\r\n"))
				}
				_ = c2.Close()
			}()
			return c1, nil
		case host == ip2.String() && port == 3389:
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		default:
			return nil, context.DeadlineExceeded
		}
	}

	var mu sync.Mutex
	seenCallbacks := map[netip.Addr]HostResult{}
	hosts, err := ScanNetwork(
		context.Background(),
		[]netip.Addr{ip1, ip2, ip3, ip4},
		NetworkScanOptions{
			ProbePorts:       []uint16{22, 80, 3389},
			Timeout:          100 * time.Millisecond,
			BannerTimeout:    100 * time.Millisecond,
			Concurrency:      4,
			ResolveHostnames: true,
			LookupMAC:        true,
			DialContext:      fakeDial,
			LookupAddr: func(ctx context.Context, addr string) ([]string, error) {
				switch addr {
				case ip1.String():
					return []string{"router.lan."}, nil
				case ip2.String():
					return []string{"win-box.lan."}, nil
				case ip3.String():
					return []string{"stealth-nas.lan."}, nil
				default:
					return nil, errors.New("not found")
				}
			},
			ReadARP: func(ctx context.Context) map[netip.Addr]string {
				return map[netip.Addr]string{
					ip1: "AA:BB:CC:00:00:01",
					ip3: "AA:BB:CC:00:00:03",
				}
			},
			LocalInfo: func() (map[netip.Addr]string, []netip.Prefix) {
				return nil, []netip.Prefix{netip.MustParsePrefix("192.168.10.0/24")}
			},
		},
		nil,
		func(h HostResult) {
			mu.Lock()
			seenCallbacks[h.IP] = h
			mu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("ScanNetwork error: %v", err)
	}
	if len(hosts) != 3 {
		t.Fatalf("len(hosts)=%d, want 3: %+v", len(hosts), hosts)
	}
	if hosts[0].IP != ip1 || hosts[0].Hostname != "router.lan" || hosts[0].MAC != "AA:BB:CC:00:00:01" || len(hosts[0].OpenPorts) != 2 {
		t.Fatalf("host[0]=%+v", hosts[0])
	}
	if p, ok := hosts[0].PrimaryPort(ProtocolSSH); !ok || p.Port != 22 {
		t.Fatalf("host[0] SSH=%+v ok=%v", p, ok)
	}
	if hosts[1].IP != ip2 || hosts[1].Hostname != "win-box.lan" || len(hosts[1].OpenPorts) != 1 || hosts[1].OpenPorts[0].Protocol != ProtocolRDP {
		t.Fatalf("host[1]=%+v", hosts[1])
	}
	if hosts[2].IP != ip3 || hosts[2].Hostname != "stealth-nas.lan" || hosts[2].MAC != "AA:BB:CC:00:00:03" {
		t.Fatalf("host[2]=%+v", hosts[2])
	}
	if seenCallbacks[ip1].MAC != "AA:BB:CC:00:00:01" {
		t.Fatalf("callback did not receive ARP-enriched MAC: %+v", seenCallbacks[ip1])
	}
}

func TestScanCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	targets, _ := ParseTargets("192.168.1.1-10")
	_, err := ScanNetwork(ctx, targets, NetworkScanOptions{
		ProbePorts: []uint16{22},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return nil, ctx.Err()
		},
		LocalInfo: func() (map[netip.Addr]string, []netip.Prefix) { return nil, nil },
	}, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Canceling while probeHost is blocked on a full sockSem must exit cleanly
	// without launching a goroutine that deadlocks on semaphore release.
	ctx2, cancel2 := context.WithCancel(context.Background())
	dialEntered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, scanErr := ScanNetwork(ctx2, []netip.Addr{netip.MustParseAddr("192.168.1.1")}, NetworkScanOptions{
			ProbePorts:  []uint16{22, 80, 443},
			MaxSockets:  1,
			Concurrency: 1,
			Timeout:     5 * time.Second,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				select {
				case dialEntered <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
			LocalInfo: func() (map[netip.Addr]string, []netip.Prefix) { return nil, nil },
		}, nil, nil)
		done <- scanErr
	}()
	select {
	case <-dialEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for dial to enter")
	}
	cancel2()
	select {
	case scanErr := <-done:
		if !errors.Is(scanErr, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", scanErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ScanNetwork deadlocked after cancel with saturated sockSem")
	}
}
