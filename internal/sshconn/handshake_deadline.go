package sshconn

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// handshakeDeadline bounds the network waits of one SSH handshake up to the
// first authentication request: the version exchange, the key exchange through
// the server's NEWKEYS, and the ssh-userauth service request and its accept,
// which a server sends at once. It ends the handshake when the server has sent nothing for the
// whole bound, so a slow path that still answers is not cut off, and a dark
// one is. The host-key question is the user's time, not the network's: pause
// holds the bound while it is open, and the network gets the whole bound again
// once the user has answered.
//
// Authentication is not bounded, as OpenSSH's ConnectTimeout does not bound it:
// a server may rightly stay silent there for long, while a push notification or
// a PAM approval waits for the user on another device, and that includes the
// answer to the first ("none") request. The bound stops when the client sends
// that request (boundSocket.Write): its second write after its own NEWKEYS,
// the first being the service request, which it sends only once the server's
// NEWKEYS has come, and the second only once the server has accepted it.
//
// Ending the handshake is cancel's job (abandonHandshake). Closing the
// handshake's own socket is not always enough: through a jump host that socket
// is an SSH channel, whose Close sends a message down a path that may be dark,
// so the route the channel runs on is closed first.
type handshakeDeadline struct {
	timeout time.Duration
	cancel  func()

	mu         sync.Mutex
	timer      *time.Timer
	generation uint64 // the timer that may still fire
	paused     int
	fired      bool
	done       atomic.Bool
}

// armHandshakeDeadline starts the bound; zero disables it, as it disables the
// dial timeout it mirrors.
func armHandshakeDeadline(timeout time.Duration, cancel func()) *handshakeDeadline {
	deadline := &handshakeDeadline{timeout: timeout, cancel: cancel}
	if timeout <= 0 {
		deadline.done.Store(true)
		return deadline
	}
	deadline.mu.Lock()
	deadline.restartLocked()
	deadline.mu.Unlock()
	return deadline
}

// restartLocked gives the network the whole bound again from now. A timer of
// an earlier generation that is already firing finds itself stale and does
// nothing.
func (deadline *handshakeDeadline) restartLocked() {
	if deadline.timer != nil {
		deadline.timer.Stop()
	}
	deadline.generation++
	generation := deadline.generation
	deadline.timer = time.AfterFunc(deadline.timeout, func() { deadline.expire(generation) })
}

func (deadline *handshakeDeadline) expire(generation uint64) {
	deadline.mu.Lock()
	if deadline.done.Load() || deadline.paused > 0 || generation != deadline.generation {
		deadline.mu.Unlock()
		return
	}
	deadline.fired = true
	deadline.done.Store(true)
	deadline.mu.Unlock()
	deadline.cancel()
}

// heard notes that the server sent something: the bound starts again.
func (deadline *handshakeDeadline) heard() {
	if deadline.done.Load() {
		return
	}
	deadline.mu.Lock()
	if !deadline.done.Load() && deadline.paused == 0 {
		deadline.restartLocked()
	}
	deadline.mu.Unlock()
}

// pause holds the bound while the handshake waits for the user, and returns
// the call that ends the wait. Waits may nest; the bound runs again, whole,
// when the last one ends.
func (deadline *handshakeDeadline) pause() (resume func()) {
	deadline.mu.Lock()
	if deadline.done.Load() {
		deadline.mu.Unlock()
		return func() {}
	}
	deadline.paused++
	if deadline.paused == 1 && deadline.timer != nil {
		deadline.timer.Stop()
		deadline.generation++ // a timer already firing is stale
	}
	deadline.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			deadline.mu.Lock()
			defer deadline.mu.Unlock()
			deadline.paused--
			if deadline.paused == 0 && !deadline.done.Load() {
				deadline.restartLocked()
			}
		})
	}
}

// stop ends the bound and reports whether it had already ended the handshake.
// It may be called more than once.
func (deadline *handshakeDeadline) stop() bool {
	deadline.mu.Lock()
	defer deadline.mu.Unlock()
	if !deadline.done.Load() {
		deadline.done.Store(true)
		if deadline.timer != nil {
			deadline.timer.Stop()
		}
	}
	return deadline.fired
}

// boundSocket tells the bound about every read that brings the server's bytes,
// and stops it when the client starts authentication. Once the bound is done, a
// read or a write costs one atomic load.
type boundSocket struct {
	net.Conn
	deadline *handshakeDeadline
	// sent is only touched by Write. The SSH transport writes one packet at a
	// time, under its own lock, though not always from the same goroutine.
	sent clientPackets
}

func (socket *boundSocket) Write(p []byte) (int, error) {
	if !socket.deadline.done.Load() && socket.sent.authenticating(p) {
		socket.deadline.stop()
	}
	return socket.Conn.Write(p)
}

// clientPackets follows what the client writes until its first authentication
// request. Up to and including its NEWKEYS the packets are not encrypted, so
// their framing can be read: the version line, then packets of a 4-byte
// length, a padding length and the message type. The write after the NEWKEYS
// packet is the request for the ssh-userauth service, which waits for the
// server's accept; the write after that is the "none" request.
type clientPackets struct {
	versionSent bool
	header      [6]byte
	headerLen   int
	skip        int  // bytes of the current packet still to pass
	inNewKeys   bool // the current packet is NEWKEYS
	pastNewKeys bool
	serviceSent bool // the ssh-userauth service request has been written
}

// sshMsgNewKeys is the type of the NEWKEYS message (RFC 4253, section 7.3).
const sshMsgNewKeys = 21

// authenticating reports whether p is the client's first authentication
// request: a write after the one that requested the ssh-userauth service.
func (sent *clientPackets) authenticating(p []byte) bool {
	for len(p) > 0 {
		switch {
		case sent.pastNewKeys && sent.serviceSent:
			return true
		case sent.pastNewKeys:
			// The rest of this write is the service request.
			sent.serviceSent = true
			return false
		case !sent.versionSent:
			end := bytes.IndexByte(p, '\n')
			if end < 0 {
				return false
			}
			sent.versionSent, p = true, p[end+1:]
		case sent.skip > 0:
			n := min(sent.skip, len(p))
			sent.skip, p = sent.skip-n, p[n:]
			sent.pastNewKeys = sent.skip == 0 && sent.inNewKeys
		default:
			n := copy(sent.header[sent.headerLen:], p)
			sent.headerLen, p = sent.headerLen+n, p[n:]
			if sent.headerLen < len(sent.header) {
				return false
			}
			length := int(binary.BigEndian.Uint32(sent.header[:4]))
			sent.inNewKeys = sent.header[5] == sshMsgNewKeys
			sent.skip, sent.headerLen = 4+length-len(sent.header), 0
			sent.pastNewKeys = sent.skip <= 0 && sent.inNewKeys
		}
	}
	return false
}

func (socket *boundSocket) Read(p []byte) (int, error) {
	n, err := socket.Conn.Read(p)
	if n > 0 {
		socket.deadline.heard()
	}
	return n, err
}

// pauseHandshake holds the bound of the handshake in progress, if any, while
// the user is asked something, and returns the call that ends the wait.
func (conn *Conn) pauseHandshake() (resume func()) {
	conn.mu.Lock()
	deadline := conn.handshakeDeadline
	conn.mu.Unlock()
	if deadline == nil {
		return func() {}
	}
	return deadline.pause()
}

// abandonHandshake ends a handshake the bound ran out on. The route goes
// first, from its first hop: that hop's socket is this computer's own, and
// closing it blocks on nothing. Through a jump host the handshake's socket is a
// channel, and closing a channel writes a message: on a stalled path that write
// would block for good and the route would never be closed, while once the
// route is gone it fails at once.
func (conn *Conn) abandonHandshake(socket io.Closer) {
	conn.closeRoute()
	_ = socket.Close()
}

// closeRoute closes the jump-host clients this connection opened, in the order
// they were dialed. The first hop is a socket of this computer's own: its Close
// blocks on nothing and ends every channel that runs through the route, so the
// hops after it close at once. (closeAuxiliary, which runs on a connection
// that is ending normally, closes them from the inside out instead.)
func (conn *Conn) closeRoute() {
	conn.mu.Lock()
	route := append([]interface{ Close() error }(nil), conn.route...)
	conn.mu.Unlock()
	for _, client := range route {
		_ = client.Close()
	}
}
