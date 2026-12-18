package x11fwd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// remoteConn presents a fixed remote address to the listener, so a test can
// look like a client from another computer without leaving the machine.
type remoteConn struct {
	net.Conn
	remote net.Addr
}

func (c remoteConn) RemoteAddr() net.Addr { return c.remote }

var testCookie = [16]byte{1, 2, 3, 4}

func tcpTestListener(serve func([]byte, io.ReadWriteCloser), authorize func(net.IP) bool) *TCPListener {
	return &TCPListener{
		display: 0, cookie: testCookie,
		authorize: authorize, serve: serve,
		slots: make(chan struct{}, MaxTCPClients), closed: make(chan struct{}),
	}
}

func TestTCPListenerRequiresTheCookieFromThisComputer(t *testing.T) {
	served := make(chan Setup, 1)
	l := tcpTestListener(func(setupBytes []byte, conn io.ReadWriteCloser) {
		got, err := ReadSetup(bytes.NewReader(setupBytes))
		if err != nil {
			t.Errorf("builtin setup: %v", err)
		}
		served <- got
		conn.Write([]byte("ok"))
		conn.Close()
	}, nil)
	loopback := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}

	for name, setup := range map[string]Setup{
		"wrong cookie": {Order: 'l', Major: 11, AuthName: cookieProtocol, AuthData: []byte{9, 9, 9, 9}},
		"no cookie":    {Order: 'l', Major: 11},
		"wrong name":   {Order: 'l', Major: 11, AuthName: "XDM-AUTHORIZATION-1", AuthData: []byte{1, 2, 3, 4}},
		"short data":   {Order: 'l', Major: 11, AuthName: cookieProtocol, AuthData: []byte{1, 2, 3}},
	} {
		serverSide, clientSide := net.Pipe()
		done := make(chan struct{})
		go func() {
			l.handle(remoteConn{Conn: serverSide, remote: loopback})
			close(done)
		}()
		_, _ = clientSide.Write(setup.Marshal())
		reply := make([]byte, 64)
		_ = clientSide.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := clientSide.Read(reply)
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("%s: read reply: %v", name, err)
		}
		clientSide.Close()
		<-done
		if n < 8 || reply[0] != 0 {
			t.Fatalf("%s: reply = % x, want setup failure", name, reply[:n])
		}
		if got := reply[8 : 8+int(reply[1])]; string(got) != "Invalid MIT-MAGIC-COOKIE-1 key" {
			t.Fatalf("%s: reason = %q", name, got)
		}
		if binary.LittleEndian.Uint16(reply[2:]) != 11 {
			t.Fatalf("%s: protocol major = %d", name, binary.LittleEndian.Uint16(reply[2:]))
		}
	}
	select {
	case got := <-served:
		t.Fatalf("server received %+v", got)
	default:
	}
}

func TestTCPListenerPassesLocalClientWithCookie(t *testing.T) {
	served := make(chan Setup, 1)
	l := tcpTestListener(func(setupBytes []byte, conn io.ReadWriteCloser) {
		got, err := ReadSetup(bytes.NewReader(setupBytes))
		if err != nil {
			t.Errorf("builtin setup: %v", err)
		}
		served <- got
		conn.Write([]byte("ok"))
		conn.Close()
	}, func(net.IP) bool {
		t.Error("authorize called for a loopback client")
		return false
	})
	serverSide, clientSide := net.Pipe()
	go l.handle(remoteConn{Conn: serverSide, remote: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}})
	_, _ = clientSide.Write(Setup{Order: 'B', Major: 11, AuthName: cookieProtocol, AuthData: testCookie[:]}.Marshal())
	reply := make([]byte, 2)
	if _, err := io.ReadFull(clientSide, reply); err != nil || string(reply) != "ok" {
		t.Fatalf("reply %q err=%v", reply, err)
	}
	clientSide.Close()
	got := <-served
	if got.Order != 'B' || got.Major != 11 {
		t.Fatalf("setup = %+v", got)
	}
	if got.AuthName != "" || len(got.AuthData) != 0 {
		t.Fatalf("server received auth %q/%d bytes", got.AuthName, len(got.AuthData))
	}
}

func TestTCPListenerAsksBeforeAllowingAnotherComputer(t *testing.T) {
	remote := net.IPv4(192, 0, 2, 10)
	asked := make(chan net.IP, 1)
	allow := make(chan bool, 1)
	l := tcpTestListener(func(setupBytes []byte, conn io.ReadWriteCloser) {
		got, _ := ReadSetup(bytes.NewReader(setupBytes))
		if got.AuthName != "" || len(got.AuthData) != 0 {
			t.Errorf("server received auth %q", got.AuthName)
		}
		conn.Write([]byte("ok"))
		conn.Close()
	}, func(ip net.IP) bool {
		asked <- ip
		return <-allow
	})
	remoteAddr := &net.TCPAddr{IP: remote, Port: 40000}

	// Allowed: the client's own cookie is ignored and the connection reaches
	// the server.
	serverSide, clientSide := net.Pipe()
	go l.handle(remoteConn{Conn: serverSide, remote: remoteAddr})
	_, _ = clientSide.Write(Setup{Order: 'l', Major: 11, AuthName: "whatever", AuthData: []byte{7}}.Marshal())
	if ip := <-asked; !ip.Equal(remote) {
		t.Fatalf("authorize asked about %v", ip)
	}
	allow <- true
	reply := make([]byte, 2)
	if _, err := io.ReadFull(clientSide, reply); err != nil || string(reply) != "ok" {
		t.Fatalf("allowed client reply %q err=%v", reply, err)
	}
	clientSide.Close()

	// Denied: setup failure naming the reason.
	serverSide, clientSide = net.Pipe()
	go l.handle(remoteConn{Conn: serverSide, remote: remoteAddr})
	_, _ = clientSide.Write(Setup{Order: 'l', Major: 11}.Marshal())
	<-asked
	allow <- false
	data := make([]byte, 64)
	_ = clientSide.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _ := clientSide.Read(data)
	clientSide.Close()
	if n < 8 || data[0] != 0 || string(data[8:8+int(data[1])]) != "Access denied" {
		t.Fatalf("denied reply = % x", data[:n])
	}
}

func TestTCPListenerWithoutAuthorizeRefusesOtherComputers(t *testing.T) {
	l := tcpTestListener(func([]byte, io.ReadWriteCloser) {
		t.Error("server received a client that was never authorized")
	}, nil)
	serverSide, clientSide := net.Pipe()
	go l.handle(remoteConn{Conn: serverSide, remote: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 20), Port: 1}})
	_, _ = clientSide.Write(Setup{Order: 'l', Major: 11, AuthName: cookieProtocol, AuthData: []byte{1, 2, 3, 4}}.Marshal())
	header := make([]byte, 8)
	if _, err := io.ReadFull(clientSide, header); err != nil || header[0] != 0 {
		t.Fatalf("reply % x err=%v", header, err)
	}
	clientSide.Close()
}

func TestListenTCPBindsTheDisplayPortAndStopsAccepting(t *testing.T) {
	for _, test := range []struct {
		loopback bool
		address  string
	}{
		{true, "127.0.0.1:6000"},
		{false, ":6000"},
	} {
		requested := make(chan string, 1)
		served := make(chan struct{}, 1)
		l, err := ListenTCP(TCPConfig{
			Display: 0, LoopbackOnly: test.loopback, Cookie: testCookie,
			Serve: func([]byte, io.ReadWriteCloser) { served <- struct{}{} },
			Listen: func(network, address string) (net.Listener, error) {
				requested <- address
				return net.Listen("tcp", "127.0.0.1:0")
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := <-requested; got != test.address {
			t.Errorf("address = %q, want %q", got, test.address)
		}
		conn, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = conn.Write(Setup{Order: 'l', Major: 11, AuthName: cookieProtocol, AuthData: testCookie[:]}.Marshal())
		select {
		case <-served:
		case <-time.After(3 * time.Second):
			t.Fatal("accepted client did not reach Serve")
		}
		conn.Close()
		if err := l.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			c, err := net.DialTimeout("tcp", l.Addr().String(), 100*time.Millisecond)
			if err != nil {
				break
			}
			c.Close()
			if time.Now().After(deadline) {
				t.Fatal("listener still accepts after Close")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestListenTCPReportsDisplayOutOfRange(t *testing.T) {
	if _, err := ListenTCP(TCPConfig{Display: -1}); err == nil {
		t.Fatal("negative display accepted")
	}
	if _, err := ListenTCP(TCPConfig{Display: 59536}); err == nil {
		t.Fatal("display past the port range accepted")
	}
}

func TestWriteXauthorityIsReadBackForLocalDisplays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "x11.xauthority")
	cookie := [16]byte{0xaa, 0xbb, 0xcc, 0xdd, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if err := WriteXauthority(path, CookieEntries(3, cookie, "workstation")); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("file mode = %o, want private", perm)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ParseXauthority(data)
	if err != nil || len(entries) == 0 {
		t.Fatalf("parse: %d entries, err=%v", len(entries), err)
	}
	for name, display := range map[string]Display{
		"unix":       {Network: "unix", Address: "/tmp/.X11-unix/X3", Number: 3},
		"localhost":  {Network: "tcp", Address: "127.0.0.1:6003", Host: "localhost", Number: 3},
		"loopback":   {Network: "tcp", Address: "127.0.0.1:6003", Host: "127.0.0.1", Number: 3},
		"loopback6":  {Network: "tcp", Address: "[::1]:6003", Host: "::1", Number: 3},
		"host-entry": {Network: "tcp", Address: "localhost:6003", Host: "localhost", Number: 3},
	} {
		auth, ok := Lookup(entries, display, "workstation")
		if !ok || auth.Name != cookieProtocol || !bytes.Equal(auth.Data, cookie[:]) {
			t.Errorf("%s lookup = %+v ok=%v", name, auth, ok)
		}
	}
	if _, ok := Lookup(entries, Display{Number: 4}, "workstation"); ok {
		t.Error("lookup found a cookie for another display")
	}
}

func TestWriteXauthorityRewritesInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x11.xauthority")
	first := [16]byte{1}
	second := [16]byte{2}
	if err := WriteXauthority(path, CookieEntries(0, first, "")); err != nil {
		t.Fatal(err)
	}
	if err := WriteXauthority(path, CookieEntries(0, second, "")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := ParseXauthority(data)
	auth, ok := Lookup(entries, Display{Network: "tcp", Host: "localhost", Number: 0}, "")
	if !ok || !bytes.Equal(auth.Data, second[:]) || strings.Count(string(data), "MIT-MAGIC") != 3 {
		t.Fatalf("rewritten file holds %d entries, auth=%v ok=%v", len(entries), auth.Data, ok)
	}
}

func TestRefuseSetupEncodesAdditionalDataLengthInWords(t *testing.T) {
	l := tcpTestListener(func([]byte, io.ReadWriteCloser) {
		t.Error("unexpected serve call on refused setup")
	}, nil)
	loopback := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}

	for _, tc := range []struct {
		name  string
		mark  byte
		order binary.ByteOrder
	}{
		{name: "little-endian", mark: 'l', order: binary.LittleEndian},
		{name: "big-endian", mark: 'B', order: binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			serverSide, clientSide := net.Pipe()
			done := make(chan struct{})
			go func() {
				l.handle(remoteConn{Conn: serverSide, remote: loopback})
				close(done)
			}()
			_, _ = clientSide.Write(Setup{Order: tc.mark, Major: 11}.Marshal())
			_ = clientSide.SetReadDeadline(time.Now().Add(2 * time.Second))
			var prefix [8]byte
			if _, err := io.ReadFull(clientSide, prefix[:]); err != nil {
				t.Fatalf("read prefix: %v", err)
			}
			if prefix[0] != 0 {
				t.Fatalf("status = %d, want 0", prefix[0])
			}
			const wantReason = "Invalid MIT-MAGIC-COOKIE-1 key"
			if int(prefix[1]) != len(wantReason) {
				t.Fatalf("reason length = %d, want %d", prefix[1], len(wantReason))
			}
			wantWords := pad4(len(wantReason)) / 4
			gotWords := int(tc.order.Uint16(prefix[6:8]))
			if gotWords != wantWords {
				clientSide.Close()
				<-done
				t.Fatalf("additional data length = %d words, want %d", gotWords, wantWords)
			}
			body := make([]byte, gotWords*4)
			if _, err := io.ReadFull(clientSide, body); err != nil {
				t.Fatalf("read reason body: %v", err)
			}
			clientSide.Close()
			<-done
			if got := string(body[:prefix[1]]); got != wantReason {
				t.Fatalf("reason = %q, want %q", got, wantReason)
			}
		})
	}
}
