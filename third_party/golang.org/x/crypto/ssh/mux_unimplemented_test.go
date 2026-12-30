// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type muxPipeConn struct {
	mu               sync.Mutex
	closed           bool
	in               chan []byte
	writeSeq         uint32
	lastGlobalReqSeq atomic.Uint32
	hasGlobalReqSeq  atomic.Bool
	onWrite          func(seq uint32, packet []byte)
}

func newMuxPipeConn(onWrite func(seq uint32, packet []byte)) *muxPipeConn {
	return &muxPipeConn{
		in:      make(chan []byte, 16),
		onWrite: onWrite,
	}
}

func (c *muxPipeConn) push(packet []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.in <- slices.Clone(packet)
}

func (c *muxPipeConn) writePacket(packet []byte) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return io.EOF
	}
	seq := c.writeSeq
	c.writeSeq++
	if isGlobalRequestWantReply(packet) {
		c.lastGlobalReqSeq.Store(seq)
		c.hasGlobalReqSeq.Store(true)
	}
	c.mu.Unlock()
	if c.onWrite != nil {
		c.onWrite(seq, slices.Clone(packet))
	}
	return nil
}

func (c *muxPipeConn) lastGlobalRequestSeq() (uint32, bool) {
	if !c.hasGlobalReqSeq.Load() {
		return 0, false
	}
	return c.lastGlobalReqSeq.Load(), true
}

func (c *muxPipeConn) readPacket() ([]byte, error) {
	p, ok := <-c.in
	if !ok {
		return nil, io.EOF
	}
	return p, nil
}

func (c *muxPipeConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		close(c.in)
	}
	return nil
}

func (c *muxPipeConn) getAlgorithms() NegotiatedAlgorithms { return NegotiatedAlgorithms{} }
func (c *muxPipeConn) getSessionID() []byte                { return []byte("session") }
func (c *muxPipeConn) waitSession() error                  { return nil }

func makeUnimplementedPacket(seq uint32) []byte {
	return Marshal(&unimplementedMsg{SeqNum: seq})
}

func TestClientSendIgnore(t *testing.T) {
	var packet []byte
	transport := newMuxPipeConn(func(_ uint32, p []byte) { packet = p })
	client := &Client{Conn: &connection{transport: transport}}
	if err := client.SendIgnore(); err != nil {
		t.Fatal(err)
	}
	// RFC 4253 section 11.2 requires a string, even when it is empty.
	if !slices.Equal(packet, []byte{2, 0, 0, 0, 0}) {
		t.Fatalf("invalid SSH_MSG_IGNORE: %x", packet)
	}
	if err := transport.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.SendIgnore(); !errors.Is(err, io.EOF) {
		t.Fatalf("lost transport write failure: %v", err)
	}
}

func TestMuxUnimplementedReplyToGlobalRequest(t *testing.T) {
	var conn *muxPipeConn
	conn = newMuxPipeConn(func(seq uint32, packet []byte) {
		if packet[0] != msgGlobalRequest {
			return
		}
		var req globalRequestMsg
		if err := Unmarshal(packet, &req); err != nil {
			t.Errorf("unmarshal global request: %v", err)
			return
		}
		switch req.Type {
		case "keepalive@openssh.com":
			// Restricted bastions (e.g. Aliyun Bastion) reply to unsupported
			// global requests with SSH_MSG_UNIMPLEMENTED instead of
			// SSH_MSG_REQUEST_FAILURE.
			conn.push(makeUnimplementedPacket(seq))
		case "follow-up":
			conn.push(Marshal(&globalRequestSuccessMsg{Data: []byte("ok")}))
		}
	})

	m := newMux(conn)
	defer func() {
		conn.Close()
		_ = m.Wait()
	}()

	done := make(chan struct{})
	var (
		ok   bool
		data []byte
		err  error
	)
	go func() {
		ok, data, err = m.SendRequest("keepalive@openssh.com", true, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		conn.Close()
		t.Fatal("SendRequest blocked after SSH_MSG_UNIMPLEMENTED")
	}
	if err != nil {
		t.Fatalf("SendRequest(keepalive) err = %v (mux.Wait = %v)", err, waitIfClosed(m, conn))
	}
	if ok || len(data) != 0 {
		t.Fatalf("SendRequest(keepalive) = (%v, %q), want (false, \"\")", ok, data)
	}

	ok, data, err = m.SendRequest("follow-up", true, nil)
	if err != nil {
		t.Fatalf("SendRequest(follow-up) err = %v", err)
	}
	if !ok || string(data) != "ok" {
		t.Fatalf("SendRequest(follow-up) = (%v, %q), want (true, \"ok\")", ok, data)
	}
}

func TestMuxUnsolicitedUnimplementedIgnored(t *testing.T) {
	var conn *muxPipeConn
	conn = newMuxPipeConn(func(seq uint32, packet []byte) {
		switch packet[0] {
		case msgChannelOpen:
			var open channelOpenMsg
			if err := Unmarshal(packet, &open); err != nil {
				t.Errorf("unmarshal channel open: %v", err)
				return
			}
			conn.push(Marshal(&channelOpenConfirmMsg{
				PeersID:       open.PeersID,
				MyID:          42,
				MyWindow:      1 << 20,
				MaxPacketSize: 1 << 15,
			}))
		case msgGlobalRequest:
			// Deliver an unrelated SSH_MSG_UNIMPLEMENTED right before the
			// real success reply; because its SeqNum does not match the
			// in-flight global request, SendRequest must still succeed.
			conn.push(makeUnimplementedPacket(seq + 99))
			conn.push(Marshal(&globalRequestSuccessMsg{}))
		}
	})

	m := newMux(conn)
	defer func() {
		conn.Close()
		_ = m.Wait()
	}()

	// Send an unsolicited SSH_MSG_UNIMPLEMENTED before any channel is open.
	conn.push(makeUnimplementedPacket(9))

	ch, reqs, err := m.OpenChannel("session", nil)
	if err != nil {
		t.Fatalf("OpenChannel err = %v (mux.Wait = %v)", err, waitIfClosed(m, conn))
	}
	go DiscardRequests(reqs)
	defer ch.Close()

	// Send another SSH_MSG_UNIMPLEMENTED whose sequence number (0) collides
	// with the open channel's local ID (0).
	conn.push(makeUnimplementedPacket(0))

	// Verify the mux is still healthy and processes subsequent requests.
	ok, _, err := m.SendRequest("still-alive", true, nil)
	if err != nil || !ok {
		t.Fatalf("SendRequest(still-alive) = (%v, %v), want (true, nil); mux.Wait = %v", ok, err, waitIfClosed(m, conn))
	}
}

func TestMuxMalformedUnimplementedFails(t *testing.T) {
	t.Run("truncated", func(t *testing.T) {
		conn := newMuxPipeConn(nil)
		m := newMux(conn)
		defer conn.Close()

		// Truncated SSH_MSG_UNIMPLEMENTED (missing uint32 sequence number).
		conn.push([]byte{msgUnimplemented, 0, 0})

		err := m.Wait()
		if !errors.Is(err, errShortRead) {
			t.Fatalf("mux.Wait() = %v, want %v", err, errShortRead)
		}
	})

	t.Run("trailing_bytes", func(t *testing.T) {
		conn := newMuxPipeConn(nil)
		m := newMux(conn)
		defer conn.Close()

		conn.push([]byte{msgUnimplemented, 0, 0, 0, 1, 0xff})

		err := m.Wait()
		if err == nil || !strings.Contains(err.Error(), "parse error") {
			t.Fatalf("mux.Wait() = %v, want parse error", err)
		}
	})
}

func TestClientKeepAliveUnimplementedEndToEnd(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	hostKey, err := NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	serverErr := make(chan error, 1)
	go func() {
		sSide, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer sSide.Close()

		serverConf := &ServerConfig{NoClientAuth: true}
		serverConf.AddHostKey(hostKey)
		serverConf.SetDefaults()

		serverVersion := []byte("SSH-2.0-BastionTest")
		clientVersion, err := exchangeVersions(sSide, serverVersion)
		if err != nil {
			serverErr <- err
			return
		}
		tr := newTransport(sSide, serverConf.Rand, false)
		ht := newServerTransport(tr, clientVersion, serverVersion, serverConf)
		defer ht.Close()
		if err := ht.waitSession(); err != nil {
			serverErr <- err
			return
		}

		// Under strict KEX (default between x/crypto client and server), the
		// client's sequence number resets to 0 after SSH_MSG_NEWKEYS:
		//   seq 0: SSH_MSG_SERVICE_REQUEST ("ssh-userauth")
		//   seq 1: SSH_MSG_USERAUTH_REQUEST ("none")
		//   seq 2+: post-authentication mux packets
		pkt, err := ht.readPacket()
		if err != nil {
			serverErr <- err
			return
		}
		if pkt[0] != msgServiceRequest {
			serverErr <- unexpectedMessageError(msgServiceRequest, pkt[0])
			return
		}
		if err := ht.writePacket(Marshal(&serviceAcceptMsg{Service: serviceUserAuth})); err != nil {
			serverErr <- err
			return
		}
		pkt, err = ht.readPacket()
		if err != nil {
			serverErr <- err
			return
		}
		if pkt[0] != msgUserAuthRequest {
			serverErr <- unexpectedMessageError(msgUserAuthRequest, pkt[0])
			return
		}
		if err := ht.writePacket([]byte{msgUserAuthSuccess}); err != nil {
			serverErr <- err
			return
		}

		clientSeq := uint32(2)
		for {
			pkt, err := ht.readPacket()
			if err != nil {
				serverErr <- nil
				return
			}
			pktSeq := clientSeq
			clientSeq++
			switch pkt[0] {
			case msgGlobalRequest:
				var req globalRequestMsg
				if err := Unmarshal(pkt, &req); err != nil {
					serverErr <- err
					return
				}
				if req.Type == "keepalive@openssh.com" {
					if err := ht.writePacket(makeUnimplementedPacket(pktSeq)); err != nil {
						serverErr <- err
						return
					}
				} else if req.WantReply {
					if err := ht.writePacket(Marshal(&globalRequestSuccessMsg{Data: []byte("pong")})); err != nil {
						serverErr <- err
						return
					}
				}
			case msgChannelOpen:
				var open channelOpenMsg
				if err := Unmarshal(pkt, &open); err != nil {
					serverErr <- err
					return
				}
				if err := ht.writePacket(Marshal(&channelOpenConfirmMsg{
					PeersID:       open.PeersID,
					MyID:          1,
					MyWindow:      1 << 20,
					MaxPacketSize: 1 << 15,
				})); err != nil {
					serverErr <- err
					return
				}
			}
		}
	}()

	cSide, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cSide.Close()

	clientConf := &ClientConfig{
		User:            "test",
		HostKeyCallback: InsecureIgnoreHostKey(),
	}
	cc, chans, reqs, err := NewClientConn(cSide, "test:22", clientConf)
	if err != nil {
		t.Fatalf("NewClientConn: %v", err)
	}
	client := NewClient(cc, chans, reqs)
	defer client.Close()

	// Send keepalive@openssh.com; server answers with SSH_MSG_UNIMPLEMENTED
	// carrying the exact sequence number.
	ok, data, err := client.SendRequest("keepalive@openssh.com", true, nil)
	if err != nil {
		t.Fatalf("SendRequest(keepalive) err = %v", err)
	}
	if ok || len(data) != 0 {
		t.Fatalf("SendRequest(keepalive) = (%v, %q), want (false, \"\")", ok, data)
	}

	// Verify the connection is still usable for both global requests and
	// opening a new session channel.
	ok, data, err = client.SendRequest("ping-after-unimplemented", true, nil)
	if err != nil || !ok || string(data) != "pong" {
		t.Fatalf("SendRequest(ping) = (%v, %q, %v), want (true, \"pong\", nil)", ok, data, err)
	}

	session, err := client.NewSession()
	if err != nil {
		t.Fatalf("NewSession after SSH_MSG_UNIMPLEMENTED: %v", err)
	}
	_ = session.Close()
	_ = client.Close()

	if err := <-serverErr; err != nil {
		t.Fatalf("server error: %v", err)
	}
}

func waitIfClosed(m *mux, conn *muxPipeConn) error {
	conn.Close()
	return m.Wait()
}
