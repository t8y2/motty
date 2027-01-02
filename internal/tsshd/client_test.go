//go:build !js

package tsshd

import (
	"context"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientUDPShellResizeExecSubsystemForwarding(t *testing.T) {
	srv := startFakeServer(t, false)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Dial(ctx, Config{
		Address:          srv.addr,
		ServerInfo:       srv.info,
		ConnectTimeout:   5 * time.Second,
		HeartbeatTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	// 1. Interactive shell + resize + zstd decompression
	sess, err := client.OpenSession(ctx)
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	sess.RequestPty("xterm-256color", 24, 80)
	if err := sess.Shell(); err != nil {
		t.Fatalf("Shell failed: %v", err)
	}

	buf := make([]byte, 256)
	n, err := stdout.Read(buf)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	if !strings.Contains(string(buf[:n]), "welcome TERM=xterm-256color 80x24") {
		t.Fatalf("unexpected welcome: %q", string(buf[:n]))
	}

	if err := sess.WindowChange(40, 120); err != nil {
		t.Fatalf("WindowChange failed: %v", err)
	}
	if _, err := stdin.Write([]byte("hello\n")); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	n, err = stdout.Read(buf)
	if err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf[:n]) != "echo:hello\n" {
		t.Fatalf("unexpected echo: %q", string(buf[:n]))
	}

	// 2. Non-interactive command exec with stdout, stderr, and non-zero exit code
	cmdSess, err := client.OpenSession(ctx)
	if err != nil {
		t.Fatalf("OpenSession exec failed: %v", err)
	}
	cmdOut, err := cmdSess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmdErr, err := cmdSess.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmdSess.Start("fail:boom"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	outBytes, _ := io.ReadAll(cmdOut)
	errBytes, _ := io.ReadAll(cmdErr)
	if err := cmdSess.Wait(); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}
	if cmdSess.ExitCode() != 7 {
		t.Fatalf("ExitCode = %d, want 7", cmdSess.ExitCode())
	}
	if string(outBytes) != "out:fail:boom" || string(errBytes) != "err:fail:boom" {
		t.Fatalf("unexpected exec outputs stdout=%q stderr=%q", string(outBytes), string(errBytes))
	}

	// 3. Subsystem (SFTP-style)
	subSess, err := client.OpenSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	subIn, _ := subSess.StdinPipe()
	subOut, _ := subSess.StdoutPipe()
	if err := subSess.RequestSubsystem("sftp"); err != nil {
		t.Fatalf("RequestSubsystem failed: %v", err)
	}
	_, _ = subIn.Write([]byte("ping"))
	_ = subIn.Close()
	gotSub, _ := io.ReadAll(subOut)
	if err := subSess.Wait(); err != nil {
		t.Fatalf("subSess.Wait: %v", err)
	}
	if string(gotSub) != "sub:sftp:ping" {
		t.Fatalf("unexpected subsystem output: %q", string(gotSub))
	}

	// 4. Local port forwarding (DialContext)
	echoLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		c, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	fwdConn, err := client.DialContext(ctx, "tcp", echoLn.Addr().String())
	if err != nil {
		t.Fatalf("DialContext failed: %v", err)
	}
	_, _ = fwdConn.Write([]byte("forward-data"))
	reply := make([]byte, 12)
	if _, err := io.ReadFull(fwdConn, reply); err != nil {
		t.Fatalf("read forwarded reply: %v", err)
	}
	if string(reply) != "forward-data" {
		t.Fatalf("forwarded reply = %q", string(reply))
	}
	_ = fwdConn.Close()

	// 5. Remote port forwarding (Listen + Accept)
	remLn, err := client.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	_ = remLn.Close()

	// 6. Clean shell exit and graceful bus close
	_, _ = stdin.Write([]byte("exit\n"))
	_, _ = io.ReadAll(stdout)
	if err := sess.Wait(); err != nil {
		t.Fatalf("shell Wait: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.resizes) == 0 || srv.resizes[0].Cols != 120 || srv.resizes[0].Rows != 40 {
		t.Fatalf("expected resize 120x40, got %+v", srv.resizes)
	}
	if !srv.closedByBus {
		t.Fatalf("expected graceful close command on bus")
	}
}

func TestClientTCPProxyMode(t *testing.T) {
	srv := startFakeServer(t, true)
	var dialed atomic.Int32

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Dial(ctx, Config{
		Address:    srv.addr,
		ServerInfo: srv.info,
		DialTCP: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		},
		ConnectTimeout:   5 * time.Second,
		HeartbeatTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial TCP failed: %v", err)
	}
	defer client.Close()

	if dialed.Load() == 0 {
		t.Fatal("expected custom DialTCP to be used")
	}

	sess, err := client.OpenSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := sess.StdoutPipe()
	if err := sess.Start("hello-tcp"); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(out)
	if err := sess.Wait(); err != nil {
		t.Fatal(err)
	}
	if string(got) != "cmd:hello-tcp" {
		t.Fatalf("got %q, want cmd:hello-tcp", string(got))
	}
}

func TestClientRoamingReconnectsOverNewUDPPath(t *testing.T) {
	srv := startFakeServer(t, false)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Dial(ctx, Config{
		Address:          srv.addr,
		ServerInfo:       srv.info,
		ConnectTimeout:   3 * time.Second,
		HeartbeatTimeout: 400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	sess, err := client.OpenSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stdin, _ := sess.StdinPipe()
	stdout, _ := sess.StdoutPipe()
	sess.RequestPty("xterm-256color", 24, 80)
	if err := sess.Shell(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	if _, err := stdout.Read(buf); err != nil {
		t.Fatal(err)
	}

	initialAuths := srv.authCount.Load()

	// Simulate a real NAT/network switch: blackhole the old client UDP address
	// permanently so recovery is only possible by opening and authenticating a
	// new UDP socket via renewTransportPath.
	srv.proxyPipe.mu.Lock()
	oldAddr := srv.proxyPipe.clientAddr.String()
	srv.proxyPipe.mu.Unlock()
	srv.blockedAddr.Store(&oldAddr)

	deadline := time.Now().Add(3 * time.Second)
	for !client.Lost() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !client.Lost() {
		t.Fatal("expected client to report Lost during UDP outage")
	}

	// Wait for the client to renew its UDP path on a new local port and recover.
	deadline = time.Now().Add(5 * time.Second)
	for client.Lost() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if client.Lost() {
		t.Fatal("expected client to recover after UDP path renewal")
	}
	if srv.authCount.Load() <= initialAuths {
		t.Fatalf("expected path renewal auth packet, count stayed at %d", srv.authCount.Load())
	}

	// Existing shell must still work seamlessly after roaming.
	if _, err := stdin.Write([]byte("after-roam\n")); err != nil {
		t.Fatalf("write after roam: %v", err)
	}
	n, err := stdout.Read(buf)
	if err != nil {
		t.Fatalf("read after roam: %v", err)
	}
	if string(buf[:n]) != "echo:after-roam\n" {
		t.Fatalf("got %q, want echo:after-roam\\n", string(buf[:n]))
	}
}
