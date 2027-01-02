package websession

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"motty/internal/sshconn"
)

func TestFramerRoundTrip(t *testing.T) {
	var stream bytes.Buffer
	writer := NewFramer(&stream)
	wantEnvelope := Envelope{
		ID:   7,
		Op:   "connect",
		Args: json.RawMessage(`{"host":"example"}`),
	}
	if err := writer.WriteJSON(wantEnvelope); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteData(42, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	reader := NewFramer(&stream)
	gotEnvelope, err := reader.ReadFrame(nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotEnvelope.ID != wantEnvelope.ID || gotEnvelope.Op != wantEnvelope.Op || string(gotEnvelope.Args) != string(wantEnvelope.Args) {
		t.Fatalf("envelope = %+v, want %+v", gotEnvelope, wantEnvelope)
	}
	var gotID uint32
	var gotData []byte
	if _, err := reader.ReadFrame(func(id uint32, data []byte) {
		gotID = id
		gotData = append([]byte(nil), data...)
	}); err != nil {
		t.Fatal(err)
	}
	if gotID != 42 || string(gotData) != "hello" {
		t.Fatalf("data frame = id %d %q", gotID, gotData)
	}
}

func TestConfigRoundTripKeepsEndpointMaps(t *testing.T) {
	original := sshconn.Config{
		Host: "target", Port: 22, User: "alice",
		ProxyJumps:    []sshconn.Endpoint{{Host: "jump", Port: 2222, User: "bob"}},
		IdentityFiles: []string{"sshkey:abc"},
		Agent:         true,
		Authentication: map[sshconn.Endpoint]sshconn.Authentication{
			{Host: "target", Port: 22, User: "alice"}: {Methods: sshconn.AuthPublicKey, IdentitiesOnly: true},
		},
		Relays: map[sshconn.Endpoint]sshconn.Relay{
			{Host: "target", Port: 22, User: "alice"}: {Command: "nc %h %p"},
		},
		EndpointKeepAlive: map[sshconn.Endpoint]sshconn.KeepAliveConfig{
			{Host: "jump", Port: 2222, User: "bob"}: {Interval: 15 * time.Second, UseTCP: true},
		},
		AcceptNewHostKeys: true,
		InteractiveOnly:   true, InteractiveSFTP: true, Auxiliary: true,
		EndpointAcceptNewHostKeys: map[sshconn.Endpoint]bool{
			{Host: "jump", Port: 2222, User: "bob"}: true,
		},
		Proxy: &sshconn.Proxy{Kind: sshconn.ProxySOCKS5, Address: "127.0.0.1:1080", Password: "pw"},
	}
	encoded, err := json.Marshal(ConfigFromSSH(original))
	if err != nil {
		t.Fatal(err)
	}
	var wire Config
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	got := wire.SSHConfig()
	if !got.InteractiveOnly || !got.InteractiveSFTP || !got.Auxiliary {
		t.Fatal("lost interactive-only SFTP or auxiliary policy")
	}
	target := sshconn.Endpoint{Host: "target", Port: 22, User: "alice"}
	jump := sshconn.Endpoint{Host: "jump", Port: 2222, User: "bob"}
	if got.Authentication[target].Methods != sshconn.AuthPublicKey || !got.Authentication[target].IdentitiesOnly {
		t.Fatalf("authentication lost: %+v", got.Authentication)
	}
	if got.Relays[target].Command != "nc %h %p" {
		t.Fatalf("relay lost: %+v", got.Relays)
	}
	if got.EndpointKeepAlive[jump].Interval != 15*time.Second || !got.EndpointKeepAlive[jump].UseTCP {
		t.Fatalf("keepalive lost: %+v", got.EndpointKeepAlive)
	}
	if !got.AcceptNewHostKeys || !got.EndpointAcceptNewHostKeys[jump] {
		t.Fatalf("accept-new lost: %t %+v", got.AcceptNewHostKeys, got.EndpointAcceptNewHostKeys)
	}
	if got.Proxy == nil || got.Proxy.Address != "127.0.0.1:1080" || got.Proxy.Password != "pw" {
		t.Fatalf("proxy lost: %+v", got.Proxy)
	}
}

func TestWireErrorKeepsSentinels(t *testing.T) {
	seen := make(map[string]error, len(wireSentinels))
	for _, entry := range wireSentinels {
		if entry.kind == "" || entry.err == nil {
			t.Fatalf("invalid wire sentinel entry: %+v", entry)
		}
		if prev, dup := seen[entry.kind]; dup {
			t.Fatalf("duplicate wire error kind %q for %v and %v", entry.kind, prev, entry.err)
		}
		seen[entry.kind] = entry.err
	}

	for _, want := range []error{
		sshconn.ErrCanceled,
		sshconn.ErrHostKeyRejected,
		sshconn.ErrHostKeyChanged,
		sshconn.ErrTooManyAuthAttempts,
		sshconn.ErrKeepAliveTimeout,
		sshconn.ErrHandshakeTimeout,
		sshconn.ErrAuthFailed,
		sshconn.ErrDisconnected,
		sshconn.ErrInteractiveOnly,
		sshconn.ErrCommandOutputTooLarge,
		sshconn.ErrCommandRefused,
		sshconn.ErrIntegrationUnavailable,
		sshconn.ErrIntegrationUnsupported,
		sshconn.ErrProxyRefused,
		sshconn.ErrKeepAliveUnsupported,
		sshconn.ErrPingPending,
		sshconn.ErrNotShareable,
		sshconn.ErrSudoPasswordRequired,
		sshconn.ErrSudoPasswordRefused,
		sshconn.ErrSudoStartTimeout,
		sshconn.ErrX11Refused,
		io.EOF,
		os.ErrNotExist,
		os.ErrPermission,
		os.ErrExist,
	} {
		wrapped := errors.Join(want, errors.New("detail"))
		wire := EncodeError(wrapped)
		if wire == nil || wire.Kind == "" {
			t.Fatalf("EncodeError(%v) produced empty kind: %+v", want, wire)
		}
		got := DecodeError(wire)
		if !errors.Is(got, want) {
			t.Fatalf("errors.Is(%v, %v) = false", got, want)
		}
	}
}
