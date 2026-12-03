package serial

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"motty/internal/shellkind"
)

func TestASerialSessionIsADeviceConsole(t *testing.T) {
	if got := (&Session{}).Kind(); got != shellkind.Console {
		t.Fatalf("Kind() = %v; want a device console", got)
	}
}

func TestParseLine(t *testing.T) {
	for _, test := range []struct {
		text string
		want Settings
		bad  bool
	}{
		{"115200", Settings{Baud: 115200, DataBits: 8, StopBits: 1}, false},
		{"9600 7E2", Settings{Baud: 9600, DataBits: 7, Parity: ParityEven, StopBits: 2}, false},
		{"57600,8,n,1", Settings{Baud: 57600, DataBits: 8, StopBits: 1}, false},
		{" 19200  8o1 ", Settings{Baud: 19200, DataBits: 8, Parity: ParityOdd, StopBits: 1}, false},
		{"", Settings{}, true},
		{"fast", Settings{}, true},
		{"9600 9N1", Settings{}, true},
		{"9600 8X1", Settings{}, true},
		{"9600 8N3", Settings{}, true},
		{"9600 8N", Settings{}, true},
		{"10 8N1", Settings{}, true},
		{"99999999 8N1", Settings{}, true},
	} {
		got, err := ParseLine(test.text, FlowNone)
		if (err != nil) != test.bad || (err == nil && got != test.want) {
			t.Errorf("ParseLine(%q) = %+v, %v; want %+v, bad=%v", test.text, got, err, test.want, test.bad)
		}
	}
	if got := (Settings{Baud: 9600, DataBits: 7, Parity: ParityEven, StopBits: 2}).String(); got != "9600 7E2" {
		t.Errorf("String = %q", got)
	}
	flow, _ := ParseLine("9600", FlowHardware)
	if flow.Flow != FlowHardware {
		t.Error("flow control was dropped")
	}
}

// fakePort is a port the test plays the device on.
type fakePort struct {
	mu       sync.Mutex
	toHost   chan []byte
	fromHost bytes.Buffer
	closed   chan struct{}
}

func newFakePort() *fakePort {
	return &fakePort{toHost: make(chan []byte, 8), closed: make(chan struct{})}
}

func (p *fakePort) Read(buffer []byte) (int, error) {
	select {
	case data, ok := <-p.toHost:
		if !ok {
			return 0, io.ErrUnexpectedEOF
		}
		return copy(buffer, data), nil
	case <-p.closed:
		return 0, io.EOF
	}
}
func (p *fakePort) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fromHost.Write(data)
}
func (p *fakePort) received() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fromHost.Len()
}
func (p *fakePort) Close() error {
	p.Stop()
	return nil
}

// Stop ends a blocked read, as a real port does when the session is closed.
func (p *fakePort) Stop() {
	select {
	case <-p.closed:
	default:
		close(p.closed)
	}
}

func TestASessionMovesBytesBothWaysAndEndsCleanlyWhenClosed(t *testing.T) {
	port := newFakePort()
	session := newSession(port, "/dev/tty-test", func() {})
	port.toHost <- []byte("boot ok\r\n")
	deadline := time.Now().Add(2 * time.Second)
	var got []byte
	for time.Now().Before(deadline) && len(got) < 9 {
		got = session.Drain(got)
		time.Sleep(time.Millisecond)
	}
	if string(got) != "boot ok\r\n" {
		t.Fatalf("output %q", got)
	}
	if !session.Write([]byte("help\r")) {
		t.Fatal("input refused")
	}
	for time.Now().Before(deadline) && port.received() < 5 {
		time.Sleep(time.Millisecond)
	}
	session.Close()
	select {
	case <-session.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("not done after Close")
	}
	if session.Err() != nil {
		t.Fatalf("closing is an error: %v", session.Err())
	}
	if session.Write([]byte("x")) {
		t.Fatal("a closed session took input")
	}
}

// slowPort is a device whose release waits, as a Bluetooth serial port's close
// does for as long as its link takes to drop.
type slowPort struct {
	*fakePort
	closing chan struct{}
	release chan struct{}
}

func (p *slowPort) Close() error {
	close(p.closing)
	<-p.release
	return p.fakePort.Close()
}

func TestCloseDoesNotWaitForTheDeviceToLetGo(t *testing.T) {
	port := &slowPort{fakePort: newFakePort(), closing: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(port.release) }) }
	t.Cleanup(release)
	session := newSession(port, "/dev/tty-test", nil)

	// Close is what the window thread runs when the tab goes: it must come back
	// while the driver still holds the port, not freeze the window with it.
	closed := make(chan struct{})
	go func() {
		session.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close waited for the device")
	}
	select {
	case <-port.closing:
	case <-time.After(2 * time.Second):
		t.Fatal("the reader did not release the port")
	}
	select {
	case <-session.Done():
		t.Fatal("Done closed while the device was still open")
	default:
	}
	if session.Write([]byte("x")) {
		t.Fatal("a closed session took input")
	}
	release()
	select {
	case <-session.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the session did not end once the port was released")
	}
	if err := session.Err(); err != nil {
		t.Fatalf("closing is an error: %v", err)
	}
}

func TestAnUnpluggedDeviceEndsTheSessionWithAnError(t *testing.T) {
	port := newFakePort()
	session := newSession(port, "/dev/tty-test", nil)
	close(port.toHost)
	select {
	case <-session.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("not done when the device went away")
	}
	if err := session.Err(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Err = %v", err)
	}
}

// failingPort is a device whose reads stay quiet while its writes fail, as a
// line whose driver has gone away under the session does.
type failingPort struct {
	*fakePort
	err error
}

func (p *failingPort) Write([]byte) (int, error) { return 0, p.err }

// A port that no longer takes writes must end the session with that reason.
// Leaving it open would keep a tab that still looks connected, silently drop
// everything the user types, and leave no trace in the connection log.
func TestAFailedWriteEndsTheSessionWithItsReason(t *testing.T) {
	reason := errors.New("input/output error")
	port := &failingPort{fakePort: newFakePort(), err: reason}
	session := newSession(port, "/dev/tty-test", nil)
	if !session.Write([]byte("root\r")) {
		t.Fatal("input refused")
	}
	select {
	case <-session.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("a failed write left the session open")
	}
	err := session.Err()
	var pathErr *os.PathError
	if !errors.Is(err, reason) || !errors.As(err, &pathErr) || pathErr.Op != "write" || pathErr.Path != "/dev/tty-test" {
		t.Fatalf("Err = %v; want the write error naming the port", err)
	}
	if session.Write([]byte("x")) {
		t.Fatal("a session whose writer failed took more input")
	}
}

func TestStartRefusesSettingsThatCannotWork(t *testing.T) {
	if _, err := Start(Config{Device: "x", Settings: Settings{Baud: 1}}); err == nil {
		t.Fatal("a 1 baud line was accepted")
	}
}
