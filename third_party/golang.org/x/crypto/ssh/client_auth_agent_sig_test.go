// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import (
	"crypto/rand"
	"crypto/rsa"
	"io"
	"slices"
	"testing"
)

// fixedSignatureSigner is an AlgorithmSigner that may ignore the requested
// algorithm and sign with actual instead, as an ssh-agent that ignores the
// signature flags does.
type fixedSignatureSigner struct {
	inner  AlgorithmSigner
	actual string
	calls  []string
}

func (s *fixedSignatureSigner) PublicKey() PublicKey { return s.inner.PublicKey() }

func (s *fixedSignatureSigner) Sign(rand io.Reader, data []byte) (*Signature, error) {
	return s.inner.Sign(rand, data)
}

func (s *fixedSignatureSigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*Signature, error) {
	s.calls = append(s.calls, algorithm)
	if s.actual != "" {
		algorithm = s.actual
	}
	return s.inner.SignWithAlgorithm(rand, data, algorithm)
}

// newStrictRSAKeyServer answers public key authentication like OpenSSH does:
// the algorithm declared in the signed request must be the format of the
// signature blob, and the signature must verify over data naming that
// algorithm.
func newStrictRSAKeyServer(t *testing.T, signedAlgos *[]string) (*scriptedServer, *connection) {
	t.Helper()
	server := &scriptedServer{}
	sessionID := []byte("session")
	server.reply = func(packet []byte) [][]byte {
		switch packet[0] {
		case msgServiceRequest:
			var ext []byte
			ext = append(ext, Marshal(struct{ Name, Value string }{
				"server-sig-algs", "rsa-sha2-512,rsa-sha2-256,ssh-rsa",
			})...)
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
				return [][]byte{Marshal(&userAuthFailureMsg{Methods: []string{"publickey"}})}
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
					t.Error("malformed publickey request algorithm")
					return nil
				}
				algo := string(algoBytes)
				pubKeyData, payload, ok := parseString(payload)
				if !ok {
					t.Error("malformed publickey request key")
					return nil
				}
				if !signed {
					return [][]byte{Marshal(&userAuthPubKeyOkMsg{Algo: algo, PubKey: pubKeyData})}
				}
				*signedAlgos = append(*signedAlgos, algo)
				sig, rest, ok := parseSignature(payload)
				if !ok || len(rest) != 0 || sig.Format != underlyingAlgo(algo) {
					return [][]byte{Marshal(&userAuthFailureMsg{Methods: []string{"publickey"}})}
				}
				pub, err := ParsePublicKey(pubKeyData)
				if err != nil {
					t.Errorf("parse public key: %v", err)
					return nil
				}
				data := buildDataSignedForAuth(sessionID, userAuthRequestMsg{
					User:    request.User,
					Service: request.Service,
					Method:  "publickey",
				}, algo, pubKeyData)
				if err := pub.Verify(data, sig); err != nil {
					return [][]byte{Marshal(&userAuthFailureMsg{Methods: []string{"publickey"}})}
				}
				return [][]byte{{msgUserAuthSuccess}}
			}
		}
		t.Errorf("unexpected client packet %d", packet[0])
		return nil
	}
	return server, &connection{transport: server}
}

func newFixedRSASigner(t *testing.T, actual string) *fixedSignatureSigner {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	algorithmSigner, ok := signer.(AlgorithmSigner)
	if !ok {
		t.Fatal("RSA key signer is not an AlgorithmSigner")
	}
	return &fixedSignatureSigner{inner: algorithmSigner, actual: actual}
}

// RSA keys sign with rsa-sha2-512 first, as OpenSSH does, so an agent that
// supports only that choice is asked for it directly.
func TestClientAuthPrefersRSASHA512(t *testing.T) {
	var signedAlgos []string
	_, conn := newStrictRSAKeyServer(t, &signedAlgos)
	signer := newFixedRSASigner(t, "")
	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(signer)}}
	if err := conn.clientAuthenticate(config); err != nil {
		t.Fatalf("clientAuthenticate: %v", err)
	}
	if want := []string{KeyAlgoRSASHA512}; !slices.Equal(signer.calls, want) {
		t.Errorf("signature algorithms requested = %q, want %q", signer.calls, want)
	}
	if want := []string{KeyAlgoRSASHA512}; !slices.Equal(signedAlgos, want) {
		t.Errorf("declared algorithms = %q, want %q", signedAlgos, want)
	}
}

// An agent that ignores the signature flags and returns a signature in another
// supported algorithm must be retried under the algorithm it actually used.
func TestClientAuthRetriesSignatureAlgorithmReturnedBySigner(t *testing.T) {
	var signedAlgos []string
	_, conn := newStrictRSAKeyServer(t, &signedAlgos)
	signer := newFixedRSASigner(t, KeyAlgoRSASHA256)
	config := &ClientConfig{User: "user", Auth: []AuthMethod{PublicKeys(signer)}}
	if err := conn.clientAuthenticate(config); err != nil {
		t.Fatalf("clientAuthenticate: %v", err)
	}
	if want := []string{KeyAlgoRSASHA512, KeyAlgoRSASHA256}; !slices.Equal(signer.calls, want) {
		t.Errorf("signature algorithms requested = %q, want %q", signer.calls, want)
	}
	if want := []string{KeyAlgoRSASHA256}; !slices.Equal(signedAlgos, want) {
		t.Errorf("declared algorithms = %q, want %q: the request must name the signature format returned", signedAlgos, want)
	}
}
