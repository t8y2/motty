// Package serial talks to a serial port: the line settings a port is opened
// with, the ports a machine has, and a session with the shape of a remote shell
// (see sshconn.Shell), so a terminal can show one like any other connection.
// Opening and listing are small per-platform files; everything here is shared.
package serial

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"motty/internal/shellkind"
	"motty/internal/termsize"
)

// Parity is how a frame's parity bit is chosen.
type Parity uint8

const (
	ParityNone Parity = iota
	ParityOdd
	ParityEven
	ParityMark
	ParitySpace
)

// Flow is how the two ends hold each other back.
type Flow uint8

const (
	FlowNone Flow = iota
	// FlowHardware is RTS/CTS.
	FlowHardware
	// FlowSoftware is XON/XOFF.
	FlowSoftware
)

// Settings are the line parameters a port is opened with.
type Settings struct {
	Baud     int32
	DataBits uint8 // 5 to 8
	StopBits uint8 // 1 or 2
	Parity   Parity
	Flow     Flow
}

// Default is the line most devices still start with.
var Default = Settings{Baud: 115200, DataBits: 8, Parity: ParityNone, StopBits: 1}

// MaxBaud is the highest rate Settings can carry. Serial adapters reach well
// past the common rates and each driver enforces its own ceiling when the port
// opens, so the form accepts the whole int32 range rather than guessing one.
const MaxBaud = 1<<31 - 1

// Validate reports why the settings cannot be used, or nil.
func (settings Settings) Validate() error {
	switch {
	case settings.Baud < 50 || settings.Baud > MaxBaud:
		return fmt.Errorf("serial: baud rate %d is outside 50 to %d", settings.Baud, MaxBaud)
	case settings.DataBits < 5 || settings.DataBits > 8:
		return fmt.Errorf("serial: %d data bits is not 5 to 8", settings.DataBits)
	case settings.StopBits != 1 && settings.StopBits != 2:
		return fmt.Errorf("serial: %d stop bits is not 1 or 2", settings.StopBits)
	case settings.Parity > ParitySpace:
		return errors.New("serial: unknown parity")
	case settings.Flow > FlowSoftware:
		return errors.New("serial: unknown flow control")
	}
	return nil
}

const parityLetters = "NOEMS"

// String is the conventional short form: "115200 8N1".
func (settings Settings) String() string {
	letter := byte('?')
	if int(settings.Parity) < len(parityLetters) {
		letter = parityLetters[settings.Parity]
	}
	return fmt.Sprintf("%d %d%c%d", settings.Baud, settings.DataBits, letter, settings.StopBits)
}

// ParseLine reads "115200", "9600 7E2" or "115200,8,n,1" into the line
// parameters, keeping flow control as it was. A missing frame means 8N1.
func ParseLine(text string, flow Flow) (Settings, error) {
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
	settings := Settings{DataBits: 8, StopBits: 1, Flow: flow}
	if len(fields) == 0 {
		return Settings{}, errors.New("serial: no baud rate")
	}
	baud, err := strconv.Atoi(fields[0])
	if err != nil || baud < 0 || baud > MaxBaud {
		return Settings{}, fmt.Errorf("serial: %q is not a baud rate", fields[0])
	}
	settings.Baud = int32(baud)
	frame := strings.ToUpper(strings.Join(fields[1:], ""))
	if frame != "" {
		if len(frame) != 3 {
			return Settings{}, fmt.Errorf("serial: %q is not a frame like 8N1", frame)
		}
		settings.DataBits = frame[0] - '0'
		index := strings.IndexByte(parityLetters, frame[1])
		if index < 0 {
			return Settings{}, fmt.Errorf("serial: %q is not a parity (N, O, E, M or S)", frame[1:2])
		}
		settings.Parity = Parity(index)
		settings.StopBits = frame[2] - '0'
	}
	return settings, settings.Validate()
}

// Port is one serial port a machine has.
type Port struct {
	// Device is what Open takes: /dev/ttyUSB0, /dev/cu.usbserial-10, COM3.
	Device string
	// Description is a friendlier name when the system has one.
	Description string
}

// Label names a port the way a picker shows it: the device and, when the
// system knows the device's name, that name after it, as
// "COM3 · USB Serial Port". Without a name it is just the device.
func (port Port) Label() string {
	if port.Description == "" {
		return port.Device
	}
	return port.Device + " · " + port.Description
}

// Config describes the session to start.
type Config struct {
	Device   string
	Settings Settings
	// Notify is called when output arrives, a full input queue gains space,
	// or the session ends. It may run on any goroutine and must not block.
	Notify func()
}

const (
	// maxPendingOutput is how much output may wait for the window thread before
	// the reader pauses.
	maxPendingOutput = 1 << 20
	// maxPendingInput is how much typed or pasted input may wait to be written.
	maxPendingInput = 4 << 20
)

// device is the open port behind a session. Stop ends a blocked read and refuses
// new I/O without waiting for the driver; Close releases the port, which may wait
// as long as the driver does.
type device interface {
	io.ReadWriteCloser
	Stop()
}

// Session is an open port with a reader and a writer behind it. Output is
// drained by the window thread and input is queued without blocking it.
type Session struct {
	port   device
	device string // where the port was opened, for errors that name it
	notify func()
	done   chan struct{}

	mu       sync.Mutex
	space    *sync.Cond
	data     []byte
	finished bool
	err      error
	closed   bool

	input        chan []byte
	pending      int
	inputBlocked bool

	// watch, while set, receives output wakes instead of notify.
	watch atomic.Pointer[func()]
}

// Start opens the port and starts its reader and writer. A session on the same
// device that is still letting go of it comes first: the driver holds the port
// until its close returns, so a second open issued meanwhile is refused on an
// exclusive device. If ctx ends while waiting, Start reports that and opens
// nothing.
func Start(ctx context.Context, config Config) (*Session, error) {
	return start(ctx, config, open)
}

// start is Start with the platform open passed in, so a test can play a device
// that releases slowly.
func start(ctx context.Context, config Config, openPort func(string, Settings) (device, error)) (*Session, error) {
	if err := config.Settings.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := waitForRelease(ctx, config.Device); err != nil {
		return nil, err
	}
	port, err := openPort(config.Device, config.Settings)
	if err != nil {
		return nil, err
	}
	return newSession(port, config.Device, config.Notify), nil
}

func newSession(port device, path string, notify func()) *Session {
	session := &Session{port: port, device: path, notify: notify, done: make(chan struct{}), input: make(chan []byte, 256)}
	session.space = sync.NewCond(&session.mu)
	trackSession(session)
	go session.readLoop()
	go session.writeLoop()
	return session
}

// openDevices lists the sessions of each device. A port is one device, and a
// driver may hold its close for as long as its link takes to drop: until the
// release is over, the driver either blocks a second open or refuses it
// outright (an exclusive COM port returns access denied). A new session
// therefore waits for the ones that are closing instead of racing them.
var openDevices struct {
	mu     sync.Mutex
	byPath map[string][]*Session
}

func trackSession(session *Session) {
	openDevices.mu.Lock()
	defer openDevices.mu.Unlock()
	if openDevices.byPath == nil {
		openDevices.byPath = map[string][]*Session{}
	}
	openDevices.byPath[session.device] = append(openDevices.byPath[session.device], session)
}

// untrackSession forgets a session once its port is released.
func untrackSession(session *Session) {
	openDevices.mu.Lock()
	defer openDevices.mu.Unlock()
	list := openDevices.byPath[session.device]
	for at, other := range list {
		if other == session {
			list = append(list[:at], list[at+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(openDevices.byPath, session.device)
		return
	}
	openDevices.byPath[session.device] = list
}

// waitForRelease waits until every session on device has let go of it. Sessions
// that are still live do not count: another tab may hold the same port, which
// is what the platform's own open already allows or refuses.
func waitForRelease(ctx context.Context, device string) error {
	for {
		openDevices.mu.Lock()
		var pending []<-chan struct{}
		for _, session := range openDevices.byPath[device] {
			session.mu.Lock()
			releasing := session.closed || session.finished
			session.mu.Unlock()
			if !releasing {
				continue
			}
			select {
			case <-session.done:
			default:
				pending = append(pending, session.done)
			}
		}
		openDevices.mu.Unlock()
		if len(pending) == 0 {
			return nil
		}
		for _, done := range pending {
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func (session *Session) wake() {
	if watch := session.watch.Load(); watch != nil && *watch != nil {
		(*watch)()
		return
	}
	if session.notify != nil {
		session.notify()
	}
}

// WatchOutput hands output wakes to fn until it is called with nil. fn may run
// on the reader goroutine and must not block. Bytes already waiting are
// reported before it returns.
func (session *Session) WatchOutput(fn func()) {
	if fn == nil {
		session.watch.Store(nil)
		session.mu.Lock()
		pending := len(session.data) > 0
		session.mu.Unlock()
		if pending && session.notify != nil {
			session.notify()
		}
		return
	}
	session.watch.Store(&fn)
	session.mu.Lock()
	pending := len(session.data) > 0
	session.mu.Unlock()
	if pending {
		fn()
		return
	}
	select {
	case <-session.done:
		fn()
	default:
	}
}

// readLoop moves the port's output into the buffer, pausing while it is full.
func (session *Session) readLoop() {
	buffer := make([]byte, 16<<10)
	var failure error
	for {
		n, err := session.port.Read(buffer)
		if n > 0 {
			session.mu.Lock()
			for len(session.data) >= maxPendingOutput && !session.closed {
				session.space.Wait()
			}
			first := len(session.data) == 0
			session.data = append(session.data, buffer[:n]...)
			session.mu.Unlock()
			if first {
				session.wake()
			}
		}
		if err != nil {
			failure = err
			break
		}
	}
	session.mu.Lock()
	// A writer that failed first has the better reason: it says what was being
	// done when the port stopped working.
	if session.err == nil && !session.closed && !errors.Is(failure, io.EOF) {
		session.err = &os.PathError{Op: "read", Path: session.device, Err: failure}
	}
	session.finished = true
	session.mu.Unlock()
	session.space.Broadcast()
	// Releasing the port is the reader's, not Close's: the driver may hold the
	// close for as long as it likes, and Close is called from the window thread.
	session.port.Close()
	close(session.done)
	// The port is gone, so the next session may open the device.
	untrackSession(session)
	session.wake()
}

func (session *Session) writeLoop() {
	for {
		select {
		case data := <-session.input:
			session.mu.Lock()
			session.pending -= len(data)
			wake := session.inputBlocked && !session.closed && !session.finished
			session.inputBlocked = false
			session.mu.Unlock()
			if wake {
				session.wake()
			}
			if _, err := session.port.Write(data); err != nil {
				// A port that refuses a write cannot take the rest of them
				// either. End the session with the reason instead of leaving a
				// tab that still looks connected and silently drops typing.
				session.fail(&os.PathError{Op: "write", Path: session.device, Err: err})
				return
			}
		case <-session.done:
			return
		}
	}
}

// fail ends the session because the port itself failed, recording why. Stopping
// the port ends the reader's blocked read; the reader then releases the port, so
// the descriptor is never freed under a read still using it.
func (session *Session) fail(err error) {
	session.mu.Lock()
	if session.closed || session.finished {
		session.mu.Unlock()
		return
	}
	if session.err == nil {
		session.err = err
	}
	// Refuse further input at once: no writer is left to take it.
	session.finished = true
	session.mu.Unlock()
	session.space.Broadcast()
	session.port.Stop()
}

// Drain appends the output received since the last call to dst. It never blocks.
func (session *Session) Drain(dst []byte) []byte {
	session.mu.Lock()
	dst = append(dst, session.data...)
	if cap(session.data) > 4*maxPendingOutput {
		session.data = nil
	} else {
		session.data = session.data[:0]
	}
	session.mu.Unlock()
	session.space.Broadcast()
	return dst
}

// Write queues input for the device. It reports false once the session has
// ended or the backlog is full; it never blocks the caller.
func (session *Session) Write(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.closed || session.finished || len(p) > maxPendingInput {
		return false
	}
	if session.pending+len(p) > maxPendingInput {
		session.inputBlocked = true
		return false
	}
	select {
	case session.input <- append([]byte(nil), p...):
		session.pending += len(p)
		return true
	default:
		session.inputBlocked = true
		return false
	}
}

// Resize does nothing: a serial line has no notion of the terminal's size.
func (session *Session) Resize(termsize.Size) {}

// Done is closed once the port has gone and its output is complete.
func (session *Session) Done() <-chan struct{} { return session.done }

// Err is why the session ended: nil when it was closed, an error when the device
// went away or failed.
func (session *Session) Err() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.err
}

// Close ends the session without waiting for the device. Letting go of a port
// can take as long as the driver does — a Bluetooth serial port holds close(2)
// for the whole time its link takes to drop — and this is called from the window
// thread, so the reader releases the port once its read returns.
func (session *Session) Close() {
	session.mu.Lock()
	if session.closed {
		session.mu.Unlock()
		return
	}
	session.closed = true
	session.mu.Unlock()
	session.space.Broadcast()
	session.port.Stop()
}

// Kind reports that this is a raw terminal, not a known shell. A serial line may
// reach a device console or a login shell; the command is sent exactly as typed
// and the prompt returning marks the end.
func (session *Session) Kind() shellkind.Kind { return shellkind.Console }
