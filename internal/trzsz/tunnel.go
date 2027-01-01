package trzsz

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
)

// The tunnel is a TCP stream the terminal opens to the port the remote program
// listens on (the announcement names it), next to the shell rather than
// through it. Once both sides have said hello, every byte of the transfer goes
// through it: no terminal escape handling, no line discipline, no shell write
// limit. The remote program then sends data as raw bytes instead of base64.

// TunnelHelloTime is how long the terminal waits for the remote program to
// answer on the tunnel before it uses the terminal stream instead. The
// reference programs give up after the same second.
const TunnelHelloTime = time.Second

var errTunnelRefused = errors.New("trzsz: the tunnel answered for another transfer")

// OpenTunnel says hello on conn, a stream the owner opened to the trigger's
// port on the remote host's loopback, and checks that the remote program
// answering is the one that announced this transfer. On success the transfer
// goes through conn. On failure the owner closes conn and keeps to the
// terminal stream.
//
// An SSH channel has no deadlines, so the hello runs on a goroutine and conn
// is closed when the deadline passes first; the caller must not use conn after
// an error.
func OpenTunnel(conn net.Conn, trigger Trigger, deadline time.Time) error {
	if trigger.Port == 0 {
		return errors.New("trzsz: the remote program offered no tunnel")
	}
	client, server := tunnelHellos(trigger)
	answered := make(chan error, 1)
	go func() {
		if _, err := conn.Write([]byte(client)); err != nil {
			answered <- fmt.Errorf("trzsz: %w", err)
			return
		}
		// The reference programs answer with one write and read the hello with
		// one read of at most 100 bytes, so one read here sees the whole answer.
		buf := make([]byte, 100)
		n, err := conn.Read(buf)
		switch {
		case err != nil:
			answered <- fmt.Errorf("trzsz: %w", err)
		case string(buf[:n]) != server:
			answered <- errTunnelRefused
		default:
			answered <- nil
		}
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case err := <-answered:
		return err
	case <-timer.C:
		conn.Close() // ends the goroutine's read
		return errors.New("trzsz: the remote program did not answer on the tunnel")
	}
}

// tunnelHellos are the two greetings. The id loses its last two digits, which
// the announcing program uses for its own platform flags.
func tunnelHellos(trigger Trigger) (client, server string) {
	id := trigger.ID
	if len(id) > 2 {
		id = id[:len(id)-2]
	}
	port := strconv.Itoa(trigger.Port)
	return "::TRZSZ::CLIENT::HELLO::" + id + ":" + port, "::TRZSZ::SERVER::HELLO::" + id + ":" + port
}
