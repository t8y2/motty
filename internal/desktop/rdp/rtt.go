package rdp

import (
	"net"
	"time"
)

// Some servers send RTT requests but never publish the result. Read the
// kernel's smoothed RTT only when the badge is visible, without extra packets,
// timers or a syscall per frame. A new dial clears the previous sample.
func (t *sessionTransport) tcpRTT(now time.Time) (time.Duration, time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	socket, ok := t.current.(*net.TCPConn)
	if !ok {
		return 0, time.Time{}
	}
	if t.measured.IsZero() || now.Sub(t.measured) >= time.Second {
		t.measured = now
		t.rtt = 0
		if raw, err := socket.SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) { t.rtt = socketRTT(fd) })
		}
	}
	if t.rtt <= 0 {
		return 0, time.Time{}
	}
	return t.rtt, t.measured
}
