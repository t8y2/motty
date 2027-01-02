package workbench

import (
	"context"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	"motty/internal/termsize"
	"motty/internal/trzsz"
)

// A trzsz transfer over SSH goes through a tunnel when it can: a stream to the
// port the remote program listens on, opened through the same connection as
// the shell. Its bytes then skip the terminal, the shell's write limit and the
// base64 the terminal path needs. The remote program writes nothing to the
// terminal while it uses the tunnel.

// openTrzszTunnel opens the tunnel an offer names. It returns nil when the
// session cannot reach one or the remote program does not answer in time; the
// transfer then goes through the terminal. It blocks for at most the hello
// time, on the window, right after the user chose where the files go.
func (state *State) openTrzszTunnel(session *Session, trigger trzsz.Trigger) *tunnelShell {
	if trigger.Port == 0 || session.conn == nil || !session.hasServer() {
		if trigger.Port != 0 {
			log.Printf("motty: trzsz: session %d: no tunnel, the session has no SSH server to open it through", session.ID)
		}
		return nil
	}
	deadline := time.Now().Add(trzsz.TunnelHelloTime)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	conn, err := session.conn.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(trigger.Port)))
	if err != nil {
		log.Printf("motty: trzsz: session %d: no tunnel, the terminal carries the transfer: %v", session.ID, err)
		return nil
	}
	if err := trzsz.OpenTunnel(conn, trigger, deadline); err != nil {
		conn.Close()
		log.Printf("motty: trzsz: session %d: no tunnel, the terminal carries the transfer: %v", session.ID, err)
		return nil
	}
	return newTunnelShell(conn)
}

// tunnelCancelGrace is how long a cancelled tunnel transfer may take to tell
// the remote before its tunnel is closed under it.
const tunnelCancelGrace = 2 * time.Second

// tunnelShell is the tunnel seen as the shell the transfer loop reads and
// writes.
type tunnelShell struct {
	conn net.Conn
	done chan struct{}

	mu     sync.Mutex
	buffer []byte
	watch  func()
	err    error
}

func newTunnelShell(conn net.Conn) *tunnelShell {
	shell := &tunnelShell{conn: conn, done: make(chan struct{})}
	go shell.read()
	return shell
}

func (shell *tunnelShell) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := shell.conn.Read(buf)
		shell.mu.Lock()
		if n > 0 {
			shell.buffer = append(shell.buffer, buf[:n]...)
		}
		if err != nil {
			shell.err = err
		}
		watch := shell.watch
		shell.mu.Unlock()
		if watch != nil {
			watch()
		}
		if err != nil {
			close(shell.done)
			return
		}
	}
}

func (shell *tunnelShell) Drain(dst []byte) []byte {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	dst = append(dst, shell.buffer...)
	shell.buffer = shell.buffer[:0]
	return dst
}

func (shell *tunnelShell) WatchOutput(fn func()) {
	shell.mu.Lock()
	shell.watch = fn
	waiting := len(shell.buffer) > 0
	shell.mu.Unlock()
	if fn != nil && waiting {
		fn()
	}
}

// Write sends the transfer's bytes. The tunnel keeps no queue of its own: a
// write waits for the connection to take it, which is what paces the window.
func (shell *tunnelShell) Write(p []byte) bool {
	_, err := shell.conn.Write(p)
	return err == nil
}

func (shell *tunnelShell) Resize(termsize.Size) {}

func (shell *tunnelShell) Done() <-chan struct{} { return shell.done }

func (shell *tunnelShell) Err() error {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return shell.err
}

func (shell *tunnelShell) Close() { shell.conn.Close() }
