package sshconn

import (
	"net"
	"sync"
	"time"
)

// handshakeDeadline closes a socket whose SSH handshake has not reached the
// host key within its bound. Closing is used rather than SetDeadline because a
// hop through a jump host is an SSH channel, which has no deadlines.
type handshakeDeadline struct {
	mu     sync.Mutex
	timer  *time.Timer
	fired  bool
	closed bool
}

// armHandshakeDeadline starts the bound; zero disables it, as it disables the
// dial timeout it mirrors.
func armHandshakeDeadline(socket net.Conn, timeout time.Duration) *handshakeDeadline {
	deadline := &handshakeDeadline{}
	if timeout <= 0 {
		deadline.closed = true
		return deadline
	}
	deadline.timer = time.AfterFunc(timeout, func() {
		deadline.mu.Lock()
		if deadline.closed {
			deadline.mu.Unlock()
			return
		}
		deadline.fired, deadline.closed = true, true
		deadline.mu.Unlock()
		_ = socket.Close()
	})
	return deadline
}

// disarm stops the bound and reports whether it had already ended the socket.
// It may be called more than once.
func (deadline *handshakeDeadline) disarm() bool {
	deadline.mu.Lock()
	defer deadline.mu.Unlock()
	if !deadline.closed {
		deadline.closed = true
		deadline.timer.Stop()
	}
	return deadline.fired
}
