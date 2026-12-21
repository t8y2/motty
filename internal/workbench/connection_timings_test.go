package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

type timingTestConnection struct {
	*fakeConn
	values []sshconn.ConnectTiming
}

func (conn *timingTestConnection) ConnectionTimings() []sshconn.ConnectTiming { return conn.values }
func TestConnectionTimingDialogCopiesOnlyStageMeasurements(t *testing.T) {
	state, _, conn, shell := liveSession(t)
	session := &state.sessions[0]
	session.conn = &timingTestConnection{fakeConn: conn, values: []sshconn.ConnectTiming{
		{Endpoint: sshconn.Endpoint{Host: "localhost", Port: 22, User: "private-login"}, Stage: sshconn.ConnectDNS, Elapsed: 2 * time.Millisecond},
		{Endpoint: sshconn.Endpoint{Host: "localhost", Port: 22}, Stage: sshconn.ConnectAuthentication, Elapsed: 100 * time.Millisecond, Failed: true},
	}}
	shell.say("private-terminal-output")
	state.Wake()
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.openConnectionTimings(session)
	canvas := &gfx.Canvas{}
	state.Paint(canvas, gfx.Size{Width: 1000, Height: 700})
	if canvas.TrappedFocusScope() != dialogScope || canvas.InitialFocus() != hitTimingsClose {
		t.Fatal("timing dialog has no focus trap or initial focus")
	}
	state.clickConnectionTimings(hitTimingsCopy)
	for _, want := range []string{"localhost:22", "DNS", "2ms", "100ms", state.messages.ConnectionTimings.Failed} {
		if !strings.Contains(copied, want) {
			t.Fatalf("copy lacks %q: %q", want, copied)
		}
	}
	for _, secret := range []string{"private-login", "private-terminal-output", "password"} {
		if strings.Contains(copied, secret) {
			t.Fatalf("copy leaked %q: %q", secret, copied)
		}
	}
	state.clickConnectionTimings(hitTimingsDismiss)
	if state.modal != modalNone || state.connectionTimings.session != 0 {
		t.Fatal("closing retained the timing source")
	}
}
