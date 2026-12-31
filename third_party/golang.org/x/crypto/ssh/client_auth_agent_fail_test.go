package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"testing"
)

type testSignFailureError struct{}

func (testSignFailureError) Error() string     { return "agent: failed to sign challenge" }
func (testSignFailureError) SignFailure() bool { return true }

type scriptedKeySigner struct {
	inner     AlgorithmSigner
	onSign    func(algo string) error
	actualAlg string
	signCalls []string
}

func (s *scriptedKeySigner) PublicKey() PublicKey { return s.inner.PublicKey() }

func (s *scriptedKeySigner) Sign(rand io.Reader, data []byte) (*Signature, error) {
	return s.SignWithAlgorithm(rand, data, s.inner.PublicKey().Type())
}

func (s *scriptedKeySigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*Signature, error) {
	s.signCalls = append(s.signCalls, algorithm)
	if s.onSign != nil {
		if err := s.onSign(algorithm); err != nil {
			return nil, err
		}
	}
	if s.actualAlg != "" {
		algorithm = s.actualAlg
	}
	return s.inner.SignWithAlgorithm(rand, data, algorithm)
}

func newTestEd25519Signer(t *testing.T) AlgorithmSigner {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	as, ok := signer.(AlgorithmSigner)
	if !ok {
		t.Fatal("ed25519 signer is not an AlgorithmSigner")
	}
	return as
}

// newMultiKeyAuthServer accepts probes for keys in acceptProbe, verifies signed
// requests, and records the order of probed public keys.
func newMultiKeyAuthServer(t *testing.T, acceptProbe func(PublicKey) bool, methods []string, acceptPassword string) (*scriptedServer, *connection, *[]string) {
	t.Helper()
	if len(methods) == 0 {
		methods = []string{"publickey"}
	}
	server := &scriptedServer{}
	sessionID := []byte("session")
	var probed []string
	server.reply = func(packet []byte) [][]byte {
		switch packet[0] {
		case msgServiceRequest:
			ext := Marshal(struct{ Name, Value string }{
				"server-sig-algs", "rsa-sha2-512,rsa-sha2-256,ssh-rsa,ssh-ed25519",
			})
			return [][]byte{
				Marshal(&extInfoMsg{NumExtensions: 1, Payload: ext}),
				Marshal(&serviceAcceptMsg{Service: serviceUserAuth}),
			}
		case msgUserAuthRequest:
			var request userAuthRequestMsg
			if err := Unmarshal(packet, &request); err != nil {
				t.Errorf("unmarshal userauth request: %v", err)
				return nil
			}
			switch request.Method {
			case "none":
				return [][]byte{Marshal(&userAuthFailureMsg{Methods: methods})}
			case "password":
				payload := request.Payload
				if len(payload) < 1 {
					t.Error("empty password payload")
					return nil
				}
				pw, _, ok := parseString(payload[1:])
				if ok && acceptPassword != "" && string(pw) == acceptPassword {
					return [][]byte{{msgUserAuthSuccess}}
				}
				return [][]byte{Marshal(&userAuthFailureMsg{Methods: methods})}
			case "publickey":
				payload := request.Payload
				if len(payload) == 0 {
					t.Error("empty publickey payload")
					return nil
				}
				signed := payload[0] != 0
				payload = payload[1:]
				algoBytes, payload, ok := parseString(payload)
				if !ok {
					t.Error("malformed publickey algorithm")
					return nil
				}
				pubKeyData, payload, ok := parseString(payload)
				if !ok {
					t.Error("malformed publickey data")
					return nil
				}
				pub, err := ParsePublicKey(pubKeyData)
				if err != nil {
					t.Errorf("parse public key: %v", err)
					return nil
				}
				if !signed {
					probed = append(probed, FingerprintSHA256(pub))
					if acceptProbe(pub) {
						return [][]byte{Marshal(&userAuthPubKeyOkMsg{Algo: string(algoBytes), PubKey: pubKeyData})}
					}
					return [][]byte{Marshal(&userAuthFailureMsg{Methods: methods})}
				}
				sig, rest, ok := parseSignature(payload)
				if !ok || len(rest) != 0 {
					return [][]byte{Marshal(&userAuthFailureMsg{Methods: methods})}
				}
				data := buildDataSignedForAuth(sessionID, userAuthRequestMsg{
					User:    request.User,
					Service: request.Service,
					Method:  "publickey",
				}, string(algoBytes), pubKeyData)
				if err := pub.Verify(data, sig); err != nil {
					return [][]byte{Marshal(&userAuthFailureMsg{Methods: methods})}
				}
				return [][]byte{{msgUserAuthSuccess}}
			}
		}
		t.Errorf("unexpected packet %d", packet[0])
		return nil
	}
	return server, &connection{transport: server}, &probed
}

func TestClientAuthContinuesAfterAgentSignFailure(t *testing.T) {
	key1 := &scriptedKeySigner{inner: newTestEd25519Signer(t), onSign: func(string) error { return testSignFailureError{} }}
	key2 := &scriptedKeySigner{inner: newTestEd25519Signer(t)}
	key3 := &scriptedKeySigner{inner: newTestEd25519Signer(t)}
	_, conn, probed := newMultiKeyAuthServer(t, func(PublicKey) bool { return true }, nil, "")

	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(key1, key2, key3)}}
	if err := conn.clientAuthenticate(config); err != nil {
		t.Fatalf("clientAuthenticate: %v", err)
	}
	wantProbed := []string{FingerprintSHA256(key1.PublicKey()), FingerprintSHA256(key2.PublicKey())}
	if !slices.Equal(*probed, wantProbed) {
		t.Fatalf("probed keys = %v, want %v", *probed, wantProbed)
	}
	if len(key1.signCalls) != 1 || len(key2.signCalls) != 1 || len(key3.signCalls) != 0 {
		t.Fatalf("sign calls = (%d, %d, %d), want (1, 1, 0)", len(key1.signCalls), len(key2.signCalls), len(key3.signCalls))
	}
}

func TestClientAuthContinuesAfterMultipleAgentSignFailures(t *testing.T) {
	key1 := &scriptedKeySigner{inner: newTestEd25519Signer(t), onSign: func(string) error { return testSignFailureError{} }}
	key2 := &scriptedKeySigner{inner: newTestEd25519Signer(t), onSign: func(string) error { return testSignFailureError{} }}
	key3 := &scriptedKeySigner{inner: newTestEd25519Signer(t)}
	_, conn, probed := newMultiKeyAuthServer(t, func(PublicKey) bool { return true }, nil, "")

	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(key1, key2, key3)}}
	if err := conn.clientAuthenticate(config); err != nil {
		t.Fatalf("clientAuthenticate: %v", err)
	}
	wantProbed := []string{
		FingerprintSHA256(key1.PublicKey()),
		FingerprintSHA256(key2.PublicKey()),
		FingerprintSHA256(key3.PublicKey()),
	}
	if !slices.Equal(*probed, wantProbed) {
		t.Fatalf("probed keys = %v, want %v", *probed, wantProbed)
	}
}

func TestClientAuthContinuesAfterAgentSignFailureOnAlgorithmRetry(t *testing.T) {
	calls := 0
	rsaKey := newFixedRSASigner(t, KeyAlgoRSASHA256)
	key1 := &scriptedKeySigner{
		inner:     rsaKey.inner,
		actualAlg: KeyAlgoRSASHA256,
		onSign: func(string) error {
			calls++
			if calls == 2 {
				return testSignFailureError{}
			}
			return nil
		},
	}
	key2 := &scriptedKeySigner{inner: newTestEd25519Signer(t)}
	_, conn, probed := newMultiKeyAuthServer(t, func(PublicKey) bool { return true }, nil, "")

	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(key1, key2)}}
	if err := conn.clientAuthenticate(config); err != nil {
		t.Fatalf("clientAuthenticate: %v", err)
	}
	if want := []string{KeyAlgoRSASHA512, KeyAlgoRSASHA256}; !slices.Equal(key1.signCalls, want) {
		t.Fatalf("key1 sign calls = %v, want %v", key1.signCalls, want)
	}
	wantProbed := []string{FingerprintSHA256(key1.PublicKey()), FingerprintSHA256(key2.PublicKey())}
	if !slices.Equal(*probed, wantProbed) {
		t.Fatalf("probed keys = %v, want %v", *probed, wantProbed)
	}
}

func TestClientAuthReturnsSignFailureWhenNoOtherKeySucceeds(t *testing.T) {
	key1 := &scriptedKeySigner{inner: newTestEd25519Signer(t), onSign: func(string) error { return testSignFailureError{} }}
	key2 := &scriptedKeySigner{inner: newTestEd25519Signer(t)}
	key1FP := FingerprintSHA256(key1.PublicKey())
	_, conn, probed := newMultiKeyAuthServer(t, func(pub PublicKey) bool {
		return FingerprintSHA256(pub) == key1FP
	}, nil, "")

	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(key1, key2)}}
	err := conn.clientAuthenticate(config)
	if err == nil || err.Error() != "agent: failed to sign challenge" {
		t.Fatalf("clientAuthenticate err = %v, want agent: failed to sign challenge", err)
	}
	var failure interface{ SignFailure() bool }
	if !errors.As(err, &failure) || !failure.SignFailure() {
		t.Fatalf("expected recoverable sign error, got %T", err)
	}
	wantProbed := []string{FingerprintSHA256(key1.PublicKey()), FingerprintSHA256(key2.PublicKey())}
	if !slices.Equal(*probed, wantProbed) {
		t.Fatalf("probed keys = %v, want %v", *probed, wantProbed)
	}
}

func TestClientAuthAbortsImmediatelyOnNonSignFailureError(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		// Matching error text alone must never skip a key.
		{name: "untyped_matching_text", err: errors.New("agent: failed to sign challenge")},
		{name: "transport_eof", err: io.EOF},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key1 := &scriptedKeySigner{inner: newTestEd25519Signer(t), onSign: func(string) error { return tc.err }}
			key2 := &scriptedKeySigner{inner: newTestEd25519Signer(t)}
			_, conn, probed := newMultiKeyAuthServer(t, func(PublicKey) bool { return true }, nil, "")

			config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(key1, key2)}}
			err := conn.clientAuthenticate(config)
			if !errors.Is(err, tc.err) {
				t.Fatalf("clientAuthenticate err = %v, want %v", err, tc.err)
			}
			wantProbed := []string{FingerprintSHA256(key1.PublicKey())}
			if !slices.Equal(*probed, wantProbed) {
				t.Fatalf("probed keys = %v, want %v (must not continue past non-recoverable error)", *probed, wantProbed)
			}
			if len(key2.signCalls) != 0 {
				t.Fatalf("key2 sign calls = %d, want 0", len(key2.signCalls))
			}
		})
	}
}

func TestClientAuthFallsBackToPasswordAfterAgentSignFailure(t *testing.T) {
	key1 := &scriptedKeySigner{inner: newTestEd25519Signer(t), onSign: func(string) error { return testSignFailureError{} }}
	_, conn, _ := newMultiKeyAuthServer(t, func(PublicKey) bool { return true }, []string{"publickey", "password"}, "secret")

	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(key1), Password("secret")}}
	if err := conn.clientAuthenticate(config); err != nil {
		t.Fatalf("clientAuthenticate: %v", err)
	}
}
