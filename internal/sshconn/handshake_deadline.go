package sshconn

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// handshakeDeadline bounds the network waits of one SSH handshake: the version
// exchange, the key exchange up to NEWKEYS and authentication. It ends the
// handshake when the server has sent nothing for the whole bound, so a slow
// path that still answers is not cut off, and a dark one is. The waits for the
// user (a host-key question, a password, a passphrase, the touch a security
// key asks for) are not network waits: pause holds the bound while one lasts,
// and the network gets the whole bound again once the user has answered.
//
// Ending the handshake is cancel's job. Closing the handshake's own socket is
// not always enough: through a jump host that socket is an SSH channel, whose
// Close only sends a message down a path that may be dark, so cancel also
// closes the route the channel runs on.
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

// boundSocket tells the bound about every read that brings the server's bytes.
// Once the handshake is over the bound is done, and a read costs one atomic
// load.
type boundSocket struct {
	net.Conn
	deadline *handshakeDeadline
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

// closeRoute closes the jump-host clients this connection opened. Their first
// hop is a socket of this computer's own, whose Close always ends the reads
// waiting on it, and with them every channel that runs through the route.
func (conn *Conn) closeRoute() {
	conn.mu.Lock()
	route := append([]interface{ Close() error }(nil), conn.route...)
	conn.mu.Unlock()
	for _, client := range route {
		_ = client.Close()
	}
}

// agentWaits holds the bound of a handshake while the ssh-agent answers it. An
// agent's answer can wait for the user: a security key's touch, a key added
// with confirmation, a password manager's approval. Each request pauses the
// bound and its answer resumes it; the agent protocol answers one request at
// a time.
func (conn *Conn) agentWaits(link net.Conn) net.Conn {
	return &agentWaitLink{Conn: link, conn: conn}
}

type agentWaitLink struct {
	net.Conn
	conn   *Conn
	mu     sync.Mutex
	resume func()
}

func (link *agentWaitLink) Write(p []byte) (int, error) {
	link.mu.Lock()
	if link.resume == nil {
		link.resume = link.conn.pauseHandshake()
	}
	link.mu.Unlock()
	return link.Conn.Write(p)
}

func (link *agentWaitLink) Read(p []byte) (int, error) {
	n, err := link.Conn.Read(p)
	if n > 0 || err != nil {
		link.mu.Lock()
		if link.resume != nil {
			link.resume()
			link.resume = nil
		}
		link.mu.Unlock()
	}
	return n, err
}
