package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"motty/internal/desktopremote"
	"motty/internal/rfb"
)

func TestVNCFailureDescriptionPreservesOfferNumbersAndTransportErrors(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, errors.New("network lost"), rfb.ErrUnsupported} {
		if got := state.vncFailureDescription(err); got != "" {
			t.Fatalf("unrelated error was reclassified: %q", got)
		}
	}
	for _, test := range []struct {
		err    *rfb.UnsupportedSecurityError
		format string
		names  string
	}{
		{&rfb.UnsupportedSecurityError{Types: []uint32{33, 250}}, state.messages.Desktop.VNCUnsupportedSecurityFmt, "#33, #250"},
		{&rfb.UnsupportedSecurityError{Types: []uint32{257, 900}, VeNCrypt: true}, state.messages.Desktop.VNCUnsupportedVeNCryptFmt, "TLSNone, #900"},
		{&rfb.UnsupportedSecurityError{Types: []uint32{6, 130}, AuthenticationOnly: true}, state.messages.Desktop.VNCAuthOnlyPermissionFmt, "RA2ne, RA256ne"},
	} {
		got := state.vncFailureDescription(fmt.Errorf("handshake: %w", test.err))
		if got != fmt.Sprintf(test.format, test.names) || !strings.Contains(got, test.names) {
			t.Fatalf("wrong failure category or offers: %q", got)
		}
	}
}

func TestVNCRelayFailureRoundTrip(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, original := range []error{
		fmt.Errorf("open: %w", &rfb.UnsupportedSecurityError{Types: []uint32{257, 900}, VeNCrypt: true}),
		&rfb.UnsupportedSecurityError{Types: []uint32{6}, AuthenticationOnly: true},
		fmt.Errorf("%w: unknown version", rfb.ErrUnsupported),
		errors.New("network lost"),
	} {
		data, err := json.Marshal(desktopremote.OpenFailure(original))
		if err != nil {
			t.Fatal(err)
		}
		var message desktopremote.Message
		if err := json.Unmarshal(data, &message); err != nil {
			t.Fatal(err)
		}
		got := message.OpenError()
		if message.Op != desktopremote.OpFailed || got.Error() != original.Error() ||
			reconnectTerminalError(got) != reconnectTerminalError(original) ||
			state.vncFailureDescription(got) != state.vncFailureDescription(original) {
			t.Fatalf("relay changed failure handling for %v: %s", original, data)
		}
	}
}

func TestVNCFailureWithoutOfferedModesPreservesProtocolReason(t *testing.T) {
	state := newTestState(t, testOptions(t))
	err := fmt.Errorf("%w: %w: server offered no VeNCrypt subtypes", &rfb.UnsupportedSecurityError{VeNCrypt: true}, rfb.ErrProtocol)
	session := &Session{host: Host{Protocol: protocolVNC}, err: err}
	if got := state.failureLine(session); got != err.Error() {
		t.Fatalf("protocol failure was replaced with unsupported-mode advice: %q", got)
	}
}
