// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import (
	"bytes"
	"crypto"
	"crypto/dsa"
	"crypto/rand"
	"crypto/sha1"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type testDSASigner struct {
	key *dsa.PrivateKey
	pub *dsaPublicKey
}

func newTestDSASigner(t *testing.T) *testDSASigner {
	t.Helper()
	var params dsa.Parameters
	if err := dsa.GenerateParameters(&params, rand.Reader, dsa.L1024N160); err != nil {
		t.Fatal(err)
	}
	key := &dsa.PrivateKey{PublicKey: dsa.PublicKey{Parameters: params}}
	if err := dsa.GenerateKey(key, rand.Reader); err != nil {
		t.Fatal(err)
	}
	return &testDSASigner{key: key, pub: (*dsaPublicKey)(&key.PublicKey)}
}

func (s *testDSASigner) PublicKey() PublicKey { return s.pub }

func (s *testDSASigner) Sign(r io.Reader, data []byte) (*Signature, error) {
	sum := sha1.Sum(data)
	rv, sv, err := dsa.Sign(r, s.key, sum[:])
	if err != nil {
		return nil, err
	}
	blob := make([]byte, 40)
	rv.FillBytes(blob[:20])
	sv.FillBytes(blob[20:])
	return &Signature{Format: KeyAlgoDSA, Blob: blob}, nil
}

func signDSA(t *testing.T, signer *testDSASigner, data []byte) *Signature {
	t.Helper()
	sig, err := signer.Sign(rand.Reader, data)
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func TestDSAPublicKeyRoundTripsAndVerifies(t *testing.T) {
	if slices.Contains(SupportedAlgorithms().HostKeys, KeyAlgoDSA) {
		t.Fatal("ssh-dss is offered as a secure host key")
	}
	if !slices.Contains(InsecureAlgorithms().HostKeys, KeyAlgoDSA) {
		t.Fatal("ssh-dss is not listed as an insecure host key")
	}
	if keyFormatForAlgorithm(KeyAlgoDSA) != KeyAlgoDSA {
		t.Fatal("ssh-dss is not recognized as a host key algorithm")
	}

	signer := newTestDSASigner(t)
	wire := signer.pub.Marshal()
	parsed, err := ParsePublicKey(wire)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Type() != KeyAlgoDSA {
		t.Fatalf("parsed type %q", parsed.Type())
	}
	if !bytes.Equal(parsed.Marshal(), wire) {
		t.Fatal("the parsed key does not marshal back to the same bytes")
	}

	data := []byte("host key exchange")
	sig := signDSA(t, signer, data)
	if err := parsed.Verify(data, sig); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := parsed.Verify([]byte("other data"), sig); err == nil {
		t.Fatal("a signature for other data was accepted")
	}
	if err := parsed.Verify(data, &Signature{Format: KeyAlgoRSA, Blob: sig.Blob}); err == nil {
		t.Fatal("a signature of another type was accepted")
	}
	short := &Signature{Format: KeyAlgoDSA, Blob: sig.Blob[:39]}
	if err := parsed.Verify(data, short); err == nil {
		t.Fatal("a malformed signature was accepted")
	}
	if _, err := ParsePublicKey(wire[:len(wire)-3]); err == nil {
		t.Fatal("a truncated DSA key was accepted")
	}
}

// DSA signs with SHA-1, which the FIPS 140 modes forbid. The check has to fail
// with an error before crypto/sha1 or crypto/dsa runs; in fips140=only both
// panic when they are used.
func TestDSAVerifyFIPSHelper(t *testing.T) {
	if os.Getenv("MOTTY_TEST_DSA_FIPS_HELPER") != "1" {
		t.Skip("run by TestDSAVerifyRejectsUnderFIPS")
	}
	key := &dsaPublicKey{
		Parameters: dsa.Parameters{P: big.NewInt(23), Q: big.NewInt(11), G: big.NewInt(4)},
		Y:          big.NewInt(1),
	}
	err := key.Verify([]byte("data"), &Signature{Format: KeyAlgoDSA, Blob: make([]byte, 40)})
	if err == nil || !strings.Contains(err.Error(), "FIPS") {
		t.Fatalf("Verify = %v, want a FIPS rejection", err)
	}
}

func TestDSAVerifyRejectsUnderFIPS(t *testing.T) {
	for _, mode := range []string{"on", "only"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestDSAVerifyFIPSHelper$", "-test.v")
			cmd.Env = append(os.Environ(), "GODEBUG=fips140="+mode, "MOTTY_TEST_DSA_FIPS_HELPER=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("helper failed under fips140=%s: %v\n%s", mode, err, out)
			}
		})
	}
}

func startDSAServer(t *testing.T, signer Signer) (net.Listener, chan error, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	config := &ServerConfig{
		PasswordCallback: func(ConnMetadata, []byte) (*Permissions, error) { return nil, nil },
	}
	config.AddHostKey(signer)
	release := make(chan struct{})
	var releaseOnce sync.Once
	stop := func() { releaseOnce.Do(func() { close(release) }) }
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		server, channels, requests, err := NewServerConn(conn, config)
		if err != nil {
			done <- err
			return
		}
		go DiscardRequests(requests)
		go func() {
			for channel := range channels {
				channel.Reject(Prohibited, "test")
			}
		}()
		// Keep the transport open until the client side has observed the result.
		<-release
		server.Close()
		done <- nil
	}()
	return listener, done, stop
}

func TestDSAHostKeyHandshake(t *testing.T) {
	signer := newTestDSASigner(t)
	listener, serverDone, stopServer := startDSAServer(t, signer)
	defer listener.Close()
	defer stopServer()

	var seen PublicKey
	clientConfig := &ClientConfig{
		HostKeyAlgorithms: []string{KeyAlgoDSA},
		User:              "tester",
		Auth:              []AuthMethod{Password("secret")},
		HostKeyCallback: func(_ string, _ net.Addr, key PublicKey) error {
			seen = key
			return nil
		},
	}
	clientSide, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientSide.Close()
	client, channels, requests, err := NewClientConn(clientSide, "127.0.0.1:22", clientConfig)
	if err != nil {
		t.Fatalf("handshake with ssh-dss failed: %v", err)
	}
	go DiscardRequests(requests)
	go func() {
		for channel := range channels {
			channel.Reject(Prohibited, "test")
		}
	}()
	if seen == nil || seen.Type() != KeyAlgoDSA {
		t.Fatalf("host key callback saw %v", seen)
	}
	if got := client.(AlgorithmsConnMetadata).Algorithms().HostKey; got != KeyAlgoDSA {
		t.Fatalf("negotiated host key %q", got)
	}
	client.Close()
	stopServer()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatalf("server: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not finish")
	}
}

func TestDefaultClientDoesNotOfferDSA(t *testing.T) {
	if hash, err := hashFunc(KeyAlgoDSA); err != nil || hash != crypto.SHA1 {
		t.Fatalf("hashFunc(ssh-dss) = %v, %v", hash, err)
	}
	if slices.Contains(DefaultHostKeyAlgorithms(), KeyAlgoDSA) {
		t.Fatal("the default host key offer includes ssh-dss")
	}
	signer := newTestDSASigner(t)
	listener, serverDone, stopServer := startDSAServer(t, signer)
	defer listener.Close()
	defer stopServer()

	clientConfig := &ClientConfig{
		User:            "tester",
		Auth:            []AuthMethod{Password("secret")},
		HostKeyCallback: InsecureIgnoreHostKey(),
	}
	clientSide, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientSide.Close()
	client, _, _, err := NewClientConn(clientSide, "127.0.0.1:22", clientConfig)
	if err == nil {
		client.Close()
		t.Fatal("the default client negotiated ssh-dss")
	}
	if !strings.Contains(err.Error(), "no common algorithm for host key") {
		t.Fatalf("handshake error = %v", err)
	}
	select {
	case <-serverDone:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not finish")
	}
}
