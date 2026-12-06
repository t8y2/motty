//go:build linux || darwin

package serial

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// port is an open tty. Reads wait in select(2) on the descriptor and on a pipe
// that Stop writes to, so an idle port costs no wakeups and stopping it ends a
// blocked read at once. select rather than poll: poll does not work on
// character devices on macOS. Stop never closes the descriptor: close(2) can
// wait for the driver, so only the reader does that.
type port struct {
	fd        int
	wakeRead  int
	wakeWrite int

	mu       sync.Mutex
	stopped  bool
	released bool
	users    sync.WaitGroup
}

// fdSetSize is how many descriptors select can watch.
const fdSetSize = 1024

func open(name string, settings Settings) (device, error) {
	fd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	// A line carries one console: a second open would read part of what the
	// device sends, and the program the user is looking at could sit blank while
	// another one takes the output. Claim the line the way a terminal program
	// does, so a later open is refused instead of quietly halved. A device that
	// cannot grant this still leaves a usable port.
	_ = unix.IoctlSetInt(fd, unix.TIOCEXCL, 0)
	var pipe [2]int
	if err := unix.Pipe(pipe[:]); err != nil {
		unix.Close(fd)
		return nil, err
	}
	for _, end := range pipe {
		unix.CloseOnExec(end)
		unix.SetNonblock(end, true)
	}
	if fd >= fdSetSize || pipe[0] >= fdSetSize {
		unix.Close(fd)
		unix.Close(pipe[0])
		unix.Close(pipe[1])
		return nil, errors.New("serial: too many open files to wait on a port")
	}
	if err := configure(fd, settings); err != nil {
		unix.Close(fd)
		unix.Close(pipe[0])
		unix.Close(pipe[1])
		return nil, fmt.Errorf("serial: configuring %s: %w", name, err)
	}
	// A terminal program tells the device the host is ready and drops only what
	// an earlier user left to send, never what the device already sent: a console
	// may hold its boot log or login prompt in the receive queue.
	raiseModemLines(fd)
	flush(fd)
	return &port{fd: fd, wakeRead: pipe[0], wakeWrite: pipe[1]}, nil
}

// raiseModemLines asserts DTR and RTS, the two lines a terminal raises to say
// the host is ready. A driver may already have done this on open; asking again
// keeps that guarantee for the ones that have not, and a pseudo-terminal has no
// modem lines at all, so a failure here is not an open failure.
func raiseModemLines(fd int) {
	bits, err := unix.IoctlGetInt(fd, unix.TIOCMGET)
	if err != nil {
		return
	}
	_ = unix.IoctlSetPointerInt(fd, unix.TIOCMSET, bits|unix.TIOCM_DTR|unix.TIOCM_RTS)
}

func (p *port) Read(buffer []byte) (int, error) {
	if !p.enter() {
		return 0, io.EOF
	}
	defer p.users.Done()
	for {
		var set unix.FdSet
		set.Set(p.fd)
		set.Set(p.wakeRead)
		if _, err := unix.Select(max(p.fd, p.wakeRead)+1, &set, nil, nil, nil); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return 0, err
		}
		if set.IsSet(p.wakeRead) {
			return 0, io.EOF
		}
		n, err := unix.Read(p.fd, buffer)
		switch {
		case n > 0:
			return n, nil
		case err == nil:
			// A device that was unplugged reads as end of file.
			return 0, io.ErrUnexpectedEOF
		case errors.Is(err, unix.EAGAIN), errors.Is(err, unix.EINTR):
			continue
		default:
			return 0, err
		}
	}
}

func (p *port) Write(data []byte) (int, error) {
	if !p.enter() {
		return 0, io.ErrClosedPipe
	}
	defer p.users.Done()
	written := 0
	for written < len(data) {
		n, err := unix.Write(p.fd, data[written:])
		if n > 0 {
			written += n
		}
		if err == nil || errors.Is(err, unix.EINTR) {
			continue
		}
		if !errors.Is(err, unix.EAGAIN) {
			return written, err
		}
		// The device is not taking more (flow control, a full buffer): wait.
		var read, write unix.FdSet
		read.Set(p.wakeRead)
		write.Set(p.fd)
		if _, err := unix.Select(max(p.fd, p.wakeRead)+1, &read, &write, nil, nil); err != nil && !errors.Is(err, unix.EINTR) {
			return written, err
		}
		if read.IsSet(p.wakeRead) {
			return written, io.ErrClosedPipe
		}
	}
	return written, nil
}

// enter registers a reader or writer, or reports that the port is stopped.
func (p *port) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return false
	}
	p.users.Add(1)
	return true
}

// Stop ends a blocked read and refuses new I/O. It leaves the descriptor open:
// this is what a caller on the window thread may do, while Close, which waits
// for the driver, belongs to the reader.
func (p *port) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	p.stopped = true
	// Written under the lock: once stopped is set nothing writes the pipe again,
	// so Close can free it without a write landing on a reused descriptor.
	_, _ = unix.Write(p.wakeWrite, []byte{0})
}

func (p *port) Close() error {
	p.Stop()
	// Free the descriptors once nobody uses them: one closed under a reader could
	// be reused by an unrelated open.
	p.users.Wait()
	p.mu.Lock()
	if p.released {
		p.mu.Unlock()
		return nil
	}
	p.released = true
	p.mu.Unlock()
	unix.Close(p.wakeWrite)
	unix.Close(p.wakeRead)
	return unix.Close(p.fd)
}

// makeRaw sets what every platform needs: no translation of bytes, no echo, no
// signals, 8-bit clean, and the frame and flow control of the settings. The
// platform file adds the baud rate and whatever else its termios needs.
func makeRaw(termios *unix.Termios, settings Settings) error {
	termios.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF | unix.IXANY
	termios.Oflag &^= unix.OPOST
	termios.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	termios.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.HUPCL
	termios.Cflag |= unix.CREAD | unix.CLOCAL
	switch settings.DataBits {
	case 5:
		termios.Cflag |= unix.CS5
	case 6:
		termios.Cflag |= unix.CS6
	case 7:
		termios.Cflag |= unix.CS7
	default:
		termios.Cflag |= unix.CS8
	}
	if settings.StopBits == 2 {
		termios.Cflag |= unix.CSTOPB
	}
	switch settings.Parity {
	case ParityNone:
	case ParityOdd:
		termios.Cflag |= unix.PARENB | unix.PARODD
	case ParityEven:
		termios.Cflag |= unix.PARENB
	default:
		if err := markSpaceParity(termios, settings.Parity); err != nil {
			return err
		}
	}
	if settings.Flow == FlowSoftware {
		termios.Iflag |= unix.IXON | unix.IXOFF
	}
	termios.Cc[unix.VMIN] = 1
	termios.Cc[unix.VTIME] = 0
	return nil
}
