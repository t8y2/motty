package rdp

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// sessionClient is a connected client whose server side never sends anything:
// the test drives the receive-loop handlers directly.
func sessionClient(t *testing.T) (*Client, chan error) {
	t.Helper()
	server, conn := net.Pipe()
	t.Cleanup(func() {
		conn.Close()
		server.Close()
	})
	log := slog.New(slog.DiscardHandler)
	client := &Client{opts: &Options{}, log: log, logPdu: log, done: make(chan struct{}), conn: conn}
	client.setState(StateConnected)
	ended := make(chan error, 1)
	client.OnDisconnect(func(err error) { ended <- err })
	return client, ended
}

// A server ending a session on purpose (a logoff, or another connection
// taking the session, as when someone signs in at the computer) sends Set
// Error Info and then closes the transport. The close is still the server's
// decision, so it must be reported as the server ending the session and not
// as a network drop a caller would redial.
func TestServerErrorInfoNamesADeliberateDisconnect(t *testing.T) {
	client, ended := sessionClient(t)
	const code = 0x00000005 // ERRINFO_DISCONNECTED_BY_OTHERCONNECTION
	client.handleSlowPathPDU(errorInfoPDU(code))
	client.handleDisconnect(io.ErrUnexpectedEOF)

	select {
	case err := <-ended:
		if !errors.Is(err, ErrSessionEnded) {
			t.Fatalf("error = %v, want the server ending the session", err)
		}
		// The library does not resume a session the server ended, so the
		// ending reads as a disconnect as well.
		if !errors.Is(err, ErrDisconnected) {
			t.Fatalf("error = %v, want it recognized as a disconnect", err)
		}
		if want := "ERRINFO_DISCONNECTED_BY_OTHERCONNECTION"; !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to name %s", err, want)
		}
	case <-time.After(time.Second):
		t.Fatal("the disconnect was not reported")
	}
}

// Without Set Error Info, the transport failing is a network loss. A caller
// reconnects those, so it must not read as the server ending the session.
func TestTransportFailureIsNotAServerDisconnect(t *testing.T) {
	client, ended := sessionClient(t)
	client.handleDisconnect(io.ErrUnexpectedEOF)

	select {
	case err := <-ended:
		if errors.Is(err, ErrSessionEnded) {
			t.Fatalf("transport failure reported as the server ending the session: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the disconnect was not reported")
	}
}

// A new connection starts without the previous one's reason: a later network
// drop must not inherit it.
func TestResetForReconnectClearsServerErrorInfo(t *testing.T) {
	client, _ := sessionClient(t)
	client.handleSlowPathPDU(errorInfoPDU(0x00000005))
	if code := client.serverErrorInfo.Load(); code != 0x00000005 {
		t.Fatalf("recorded error info = 0x%08X, want the server's reason", code)
	}
	client.resetForReconnect()
	if code := client.serverErrorInfo.Load(); code != 0 {
		t.Fatalf("error info after reset = 0x%08X, want none", code)
	}
}

// A server that ends the session on purpose — a logoff, or another
// connection taking the session, as when someone signs in at the computer —
// says why with Set Error Info and then disconnects. The client must report
// that as the server ending the session and must not redial: redialing would
// take the session back from whoever the server gave it to.
func TestServerEndedSessionIsReportedAndNotRedialed(t *testing.T) {
	cert := newRigCertificate(t)
	server := newRigServer(t, cert, []rigScript{
		{logon: [3]string{"", rigUser, rigSecret}, endSessionWith: 0x0000000C}, // ERRINFO_LOGOFF_BY_USER
	}, false)

	options := rigOptions(t, server, cert)
	options.AutoReconnect = true
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	disconnected := rigDisconnected(client)
	reconnected := make(chan struct{}, 1)
	client.OnReconnected(func() { reconnected <- struct{}{} })

	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	select {
	case err := <-disconnected:
		if !errors.Is(err, ErrSessionEnded) {
			t.Fatalf("error = %v, want the server ending the session", err)
		}
		if want := "ERRINFO_LOGOFF_BY_USER"; !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to name %s", err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not end")
	}
	select {
	case <-reconnected:
		t.Fatal("a session the server ended was redialed")
	case <-time.After(300 * time.Millisecond):
	}
	if got := server.accepted.Load(); got != 1 {
		t.Errorf("the server saw %d connections, want 1", got)
	}
}
