package sshconn

import (
	"context"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"

	"motty/internal/termsize"
)

// Console is another command line on a network device's connection: a session
// channel of its own with a pty and the device's CLI, opened beside the user's
// terminal. Nothing it reads or writes reaches the screen. It is the channel
// the resource monitor types the device's own display/show commands into; a
// device takes nothing beside its CLI, so the commands cannot run as SSH
// command sessions (see Config.DeviceConsole).
type Console struct {
	session   *ssh.Session
	stdin     io.WriteCloser
	stdout    io.Reader
	stopWatch func() bool
	closeOnce sync.Once
	closeErr  error
}

// consoleSize is the terminal this console reports. A wide one keeps the
// device from wrapping interface names and rate lines, which the sampler
// parses line by line; the row count is the ordinary one so a device that
// pages by rows behaves as it does for a person.
var consoleSize = termsize.Size{Cols: 200, Rows: 50}

// OpenConsole opens a second command line on a network device's authenticated
// connection and returns it as a byte stream. The caller owns the returned
// value and must close it. Closing ctx closes the console too, so a monitor
// that stops sampling cannot leave a VTY session behind.
//
// It is refused for a connection that is not a device console: opening a
// second channel on an interactive-only bastion can end the whole connection,
// and there would be no CLI to talk to anyway.
func (conn *Conn) OpenConsole(ctx context.Context) (io.ReadWriteCloser, error) {
	if !conn.config.DeviceConsole && !DeviceBanner(conn.Status().ServerVersion) {
		return nil, ErrCommandRefused
	}
	client, err := conn.SessionClient(ctx)
	if err != nil {
		return nil, err
	}
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	if err := requestPty(session, "xterm", consoleSize, ptyModes(0, false)); err != nil {
		_ = session.Close()
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	if err := session.Shell(); err != nil {
		_ = session.Close()
		return nil, err
	}
	console := &Console{session: session, stdin: stdin, stdout: stdout}
	// The session's own wait ends the channel; its result is not the sampler's
	// business, since a device reports no exit status of its own.
	go func() { _ = session.Wait() }()
	console.stopWatch = context.AfterFunc(ctx, func() { _ = console.Close() })
	return console, nil
}

// Read reads the device's output. It blocks until the device writes or the
// console closes.
func (console *Console) Read(p []byte) (int, error) { return console.stdout.Read(p) }

// Write sends input to the device, exactly as typed at its prompt would be.
func (console *Console) Write(p []byte) (int, error) { return console.stdin.Write(p) }

// Close ends the device's session. It is safe to call more than once.
func (console *Console) Close() error {
	console.closeOnce.Do(func() {
		if console.stopWatch != nil {
			console.stopWatch()
		}
		_ = console.stdin.Close()
		console.closeErr = console.session.Close()
	})
	return console.closeErr
}
