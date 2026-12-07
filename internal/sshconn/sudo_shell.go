package sshconn

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	// sudoShellStartupTimeout bounds how long a privileged command may take to
	// answer sudo's prompt and reach the marker that says it started.
	sudoShellStartupTimeout = 20 * time.Second
	// sudoShellStartupLimit bounds the bytes held before that marker. A login
	// shell that prints more than this is not one whose refusal can be read as
	// an answer.
	sudoShellStartupLimit = 4096
)

// Errors a privileged command's startup can end with; test with errors.Is.
var (
	// ErrSudoPasswordRefused means sudo asked again after the password was sent.
	ErrSudoPasswordRefused = errors.New("sshconn: sudo refused the password")
	// ErrSudoStartTimeout means the command never reached its start marker.
	ErrSudoStartTimeout = errors.New("sshconn: sudo did not start")
)

// sudoShellCommand runs command under sudo on the terminal it is started on.
// Echo goes off before sudo reads the password, so the bytes the client sends
// are not printed, and comes back on in the command's own shell. The marker
// separates sudo's startup from the command's output.
func sudoShellCommand(command string) string {
	// The marker comes after echo is restored, so a command never runs on a
	// terminal that cannot show what the user types.
	startup := "stty echo || exit 1; printf '%s' " + shellQuote(sudoReady) + "; exec sh -c " + shellQuote(command)
	return "stty -echo || exit 1; sudo -S -p " + shellQuote(sudoPrompt) + " -- sh -c " + shellQuote(startup)
}

// seesSudoPrompt reports whether output ends in sudo's prompt. sudo may write a
// space after a custom prompt, so both forms count.
func seesSudoPrompt(p []byte) bool {
	return bytes.HasSuffix(p, []byte(sudoPrompt)) || bytes.HasSuffix(p, []byte(sudoPrompt+" "))
}

// hasTerminalControl reports whether p has a byte the pty's line discipline
// would act on, or answer with a signal, instead of passing it to sudo.
func hasTerminalControl(p string) bool {
	for index := 0; index < len(p); index++ {
		if p[index] < 0x20 || p[index] == 0x7f {
			return true
		}
	}
	return false
}

// sudoShellStartup answers sudo's prompt and holds the terminal's output until
// the command behind it starts. The prompt, the marker and anything sudo said
// on the way never reach the screen: a refused password and a command that
// never started are reported by handshake instead.
type sudoShellStartup struct {
	stdin    io.WriteCloser
	password string
	forward  io.Writer
	ready    chan struct{}
	failed   chan struct{}

	mu         sync.Mutex
	pending    []byte
	sent       bool
	startupErr error
	readySeen  bool
	failedSeen bool
	released   bool
}

// Write collects the terminal's output until the command has started, sending
// the password when sudo asks for it, then passes everything through.
func (startup *sudoShellStartup) Write(p []byte) (int, error) {
	sendPassword, released := false, false
	password := ""
	startup.mu.Lock()
	if startup.released {
		startup.mu.Unlock()
		_, _ = startup.forward.Write(p)
		return len(p), nil
	}
	startup.pending = append(startup.pending, p...)
	switch {
	case !startup.sent && seesSudoPrompt(startup.pending):
		startup.sent = true
		startup.pending = startup.pending[:0]
		if startup.password == "" {
			startup.failLocked(ErrSudoPasswordRequired)
		} else {
			sendPassword, password = true, startup.password
			startup.password = ""
		}
	case startup.sent && seesSudoPrompt(startup.pending):
		startup.failLocked(ErrSudoPasswordRefused)
	}
	var tail []byte
	if index := bytes.Index(startup.pending, []byte(sudoReady)); index >= 0 {
		tail = append([]byte(nil), startup.pending[index+len(sudoReady):]...)
		startup.pending = nil
		if startup.readyLocked() {
			startup.released, released = true, true
		}
	}
	if !startup.readySeen && len(startup.pending) > sudoShellStartupLimit {
		startup.failLocked(errors.New("sshconn: sudo startup output too large"))
	}
	startup.mu.Unlock()
	if sendPassword {
		_, _ = io.WriteString(startup.stdin, password+"\n")
	}
	if len(tail) > 0 && released {
		_, _ = startup.forward.Write(tail)
	}
	return len(p), nil
}

func (startup *sudoShellStartup) readyLocked() bool {
	if startup.readySeen || startup.failedSeen {
		return false
	}
	startup.readySeen = true
	close(startup.ready)
	return true
}

func (startup *sudoShellStartup) failLocked(err error) {
	if startup.failedSeen || startup.readySeen {
		return
	}
	startup.failedSeen = true
	startup.startupErr = err
	close(startup.failed)
}

// handshake waits for the command to start. done is closed when the session
// ends, at which point every write has already reached Write, so a marker seen
// there wins over the end of the session.
func (startup *sudoShellStartup) handshake(done <-chan struct{}, timeout time.Duration) error {
	select {
	case <-startup.ready:
		return nil
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-startup.ready:
		return nil
	case <-startup.failed:
		startup.mu.Lock()
		defer startup.mu.Unlock()
		return startup.failureLocked()
	case <-done:
		startup.mu.Lock()
		defer startup.mu.Unlock()
		if startup.readySeen {
			return nil
		}
		return startup.failureLocked()
	case <-timer.C:
		return ErrSudoStartTimeout
	}
}

// failureLocked is why startup stopped before the marker.
func (startup *sudoShellStartup) failureLocked() error {
	if startup.startupErr != nil {
		return startup.startupErr
	}
	if message := startupMessage(string(startup.pending)); message != "" {
		return fmt.Errorf("sshconn: sudo could not start: %s", message)
	}
	return errors.New("sshconn: sudo could not start")
}

// startupMessage is the last nonempty line of what the login shell or sudo
// printed, the line that names the failure.
func startupMessage(text string) string {
	lines := strings.Split(text, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if line := strings.TrimSpace(lines[index]); line != "" {
			return line
		}
	}
	return ""
}
