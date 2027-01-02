package trzsz

import (
	"bytes"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The announcement carries the id and the loopback port the remote program
// listens on; both are kept for the tunnel.
func TestMatchTriggerKeepsTheTunnelPort(t *testing.T) {
	_, _, trigger, ok, _ := MatchTrigger([]byte("\x1b[s::TRZSZ:TRANSFER:S:1.2.2:9878547669100:37543\r\n"))
	if !ok {
		t.Fatal("the announcement was not recognised")
	}
	if trigger.ID != "9878547669100" || trigger.Port != 37543 {
		t.Fatalf("trigger id %q port %d, want 9878547669100 and 37543", trigger.ID, trigger.Port)
	}
	_, _, old, ok, _ := MatchTrigger([]byte("\x1b7::TRZSZ:TRANSFER:R:1.0.0\r\n"))
	if !ok || old.Port != 0 {
		t.Fatalf("an announcement without a port gave %+v", old)
	}
}

// OpenTunnel says hello the way the reference programs expect, and refuses a
// listener that answers for another transfer.
func TestOpenTunnelRefusesAnotherTransfersAnswer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 100)
		n, _ := conn.Read(buf)
		if string(buf[:n]) == "::TRZSZ::CLIENT::HELLO::98785476691:"+strconv.Itoa(port) {
			conn.Write([]byte("::TRZSZ::SERVER::HELLO::11111111111:" + strconv.Itoa(port)))
		}
		io.Copy(io.Discard, conn)
	}()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	trigger := Trigger{Mode: 'S', ID: "9878547669100", Port: port}
	if err := OpenTunnel(conn, trigger, time.Now().Add(time.Second)); err == nil {
		t.Fatal("a tunnel that answered for another transfer was accepted")
	}
}

// Over a tunnel the reference programs send raw bytes; the file arrives whole
// and nothing but the announcement uses the terminal.
func TestInteropReceivesOverATunnel(t *testing.T) {
	remote := t.TempDir()
	writeFile(t, filepath.Join(remote, "big.bin"), randomBytes(t, 6<<20))
	writeFile(t, filepath.Join(remote, "text.txt"), bytes.Repeat([]byte("compressible line\n"), 200000))
	writeFile(t, filepath.Join(remote, "empty.txt"), nil)
	local := t.TempDir()
	p := startPeer(t, remote, "tsz", "big.bin", "text.txt", "empty.txt")
	trigger, _ := p.trigger(t)
	conn := dialTunnel(t, trigger)
	engine, err := NewReceiveOverTunnel(local, trigger)
	if err != nil {
		t.Fatal(err)
	}
	p.pumpTunnel(t, engine, conn)
	if !engine.binary {
		t.Fatal("the transfer did not switch to raw bytes over the tunnel")
	}
	compareTree(t, remote, local)
}

func TestInteropSendsOverATunnel(t *testing.T) {
	source := t.TempDir()
	writeFile(t, filepath.Join(source, "big.bin"), randomBytes(t, 6<<20))
	writeFile(t, filepath.Join(source, "text.txt"), bytes.Repeat([]byte("compressible line\n"), 200000))
	writeFile(t, filepath.Join(source, "empty.txt"), nil)
	remote := t.TempDir()
	p := startPeer(t, remote, "trz")
	trigger, _ := p.trigger(t)
	conn := dialTunnel(t, trigger)
	engine, err := NewSendOverTunnel(sendFiles(t, source, "big.bin", "text.txt", "empty.txt"), trigger)
	if err != nil {
		t.Fatal(err)
	}
	p.pumpTunnel(t, engine, conn)
	if !engine.binary {
		t.Fatal("the transfer did not switch to raw bytes over the tunnel")
	}
	compareTree(t, source, remote)
}

// An SSH direct-tcpip channel has no deadlines, so the hello must not need
// them: it still succeeds, and still gives up on a remote that does not answer.
func TestOpenTunnelWorksWithoutDeadlines(t *testing.T) {
	trigger := Trigger{Mode: 'S', ID: "9878547669100", Port: 4242}
	client, server := net.Pipe()
	go func() {
		buf := make([]byte, 100)
		n, _ := server.Read(buf)
		if string(buf[:n]) == "::TRZSZ::CLIENT::HELLO::98785476691:4242" {
			server.Write([]byte("::TRZSZ::SERVER::HELLO::98785476691:4242"))
		}
	}()
	if err := OpenTunnel(noDeadlines{client}, trigger, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("the hello failed on a stream without deadlines: %v", err)
	}
	silent, quiet := net.Pipe()
	defer quiet.Close()
	go io.Copy(io.Discard, quiet)
	start := time.Now()
	if err := OpenTunnel(noDeadlines{silent}, trigger, time.Now().Add(200*time.Millisecond)); err == nil {
		t.Fatal("a remote that never answered was taken for the tunnel")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("giving up on a silent remote took %v", took)
	}
}

// noDeadlines is a stream like an SSH channel, whose deadlines are refused.
type noDeadlines struct{ net.Conn }

func (noDeadlines) SetDeadline(time.Time) error      { return errors.New("deadline not supported") }
func (noDeadlines) SetReadDeadline(time.Time) error  { return errors.New("deadline not supported") }
func (noDeadlines) SetWriteDeadline(time.Time) error { return errors.New("deadline not supported") }

func dialTunnel(t *testing.T, trigger Trigger) net.Conn {
	t.Helper()
	if trigger.Port == 0 {
		t.Fatal("the reference program announced no tunnel port")
	}
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(trigger.Port)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := OpenTunnel(conn, trigger, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn
}

// pumpTunnel drives a tunnel transfer: every byte goes through conn, and the
// terminal must stay quiet.
func (p *peer) pumpTunnel(t *testing.T, engine *Transfer, conn net.Conn) {
	t.Helper()
	chunks := make(chan []byte, 64)
	go func() {
		defer close(chunks)
		buffer := make([]byte, 64<<10)
		for {
			n, err := conn.Read(buffer)
			if n > 0 {
				chunks <- append([]byte(nil), buffer[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	flush := func() {
		if out := engine.TakeOutput(nil); len(out) > 0 {
			if _, err := conn.Write(out); err != nil {
				t.Fatalf("writing to the tunnel: %v", err)
			}
		}
	}
	flush()
	deadline := time.After(90 * time.Second)
	for !engine.Finished() {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				t.Fatalf("the tunnel closed early: %v (stderr: %s)", engine.Err(), p.stderr.String())
			}
			engine.Feed(chunk)
			flush()
		case chunk := <-p.chunks:
			if len(bytes.TrimSpace(chunk)) > 0 && bytes.Contains(chunk, []byte("#")) {
				t.Fatalf("protocol bytes came over the terminal during a tunnel transfer: %q", chunk)
			}
		case <-deadline:
			t.Fatalf("transfer timed out: %v", engine.Err())
		}
	}
	flush()
	if err := engine.Err(); err != nil {
		t.Fatalf("transfer failed: %v (stderr: %s)", err, p.stderr.String())
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("the peer did not exit: %s", p.stderr.String())
	}
}
