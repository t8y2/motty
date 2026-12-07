// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import (
	"crypto/aes"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"slices"
	"testing"
	"time"
)

// The CBC ciphers RFC 4253 defines differ only in the AES key size, so a
// registration with the wrong size would produce a handshake that fails
// obscurely in the key derivation.
func TestAESCBCCiphersCoverTheThreeKeySizes(t *testing.T) {
	for name, keySize := range map[string]int{
		InsecureCipherAES128CBC: 16,
		InsecureCipherAES192CBC: 24,
		InsecureCipherAES256CBC: 32,
	} {
		mode := cipherModes[name]
		if mode == nil {
			t.Fatalf("%s is not a cipher this build can negotiate", name)
		}
		if mode.keySize != keySize || mode.ivSize != aes.BlockSize {
			t.Errorf("%s: key %d bytes, IV %d bytes; want %d and %d", name, mode.keySize, mode.ivSize, keySize, aes.BlockSize)
		}
		if !slices.Contains(InsecureAlgorithms().Ciphers, name) {
			t.Errorf("%s is not offered as an insecure cipher", name)
		}
		if slices.Contains(SupportedAlgorithms().Ciphers, name) {
			t.Errorf("%s is offered as a secure cipher", name)
		}
	}
}

// A connection negotiated on each AES-CBC cipher reaches authentication, so
// the keys derived for it have the length the cipher expects and packets
// travel both ways.
func TestAnAESCBCCipherCarriesAConnection(t *testing.T) {
	for _, cipher := range []string{InsecureCipherAES128CBC, InsecureCipherAES192CBC, InsecureCipherAES256CBC} {
		t.Run(cipher, func(t *testing.T) {
			_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			hostKey, err := NewSignerFromKey(hostPrivate)
			if err != nil {
				t.Fatal(err)
			}
			serverConfig := &ServerConfig{
				Config: Config{Ciphers: []string{cipher}},
				PasswordCallback: func(ConnMetadata, []byte) (*Permissions, error) {
					return nil, nil
				},
			}
			serverConfig.AddHostKey(hostKey)
			clientConfig := &ClientConfig{
				Config:          Config{Ciphers: []string{cipher}},
				User:            "tester",
				Auth:            []AuthMethod{Password("secret")},
				HostKeyCallback: InsecureIgnoreHostKey(),
			}

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()

			type agreed struct {
				cipher string
				mac    string
				err    error
			}
			serverAgreed := make(chan agreed, 1)
			go func() {
				serverSide, err := listener.Accept()
				if err != nil {
					serverAgreed <- agreed{err: err}
					return
				}
				defer serverSide.Close()
				serverSide.SetDeadline(time.Now().Add(10 * time.Second))
				conn, channels, requests, err := NewServerConn(serverSide, serverConfig)
				if err != nil {
					serverAgreed <- agreed{err: err}
					return
				}
				algorithms := conn.Conn.(AlgorithmsConnMetadata).Algorithms()
				serverAgreed <- agreed{cipher: algorithms.Read.Cipher, mac: algorithms.Read.MAC}
				go DiscardRequests(requests)
				for channel := range channels {
					channel.Reject(Prohibited, "test")
				}
			}()

			clientSide, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer clientSide.Close()
			clientSide.SetDeadline(time.Now().Add(10 * time.Second))
			client, channels, requests, err := NewClientConn(clientSide, "127.0.0.1:22", clientConfig)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			go DiscardRequests(requests)
			go func() {
				for channel := range channels {
					channel.Reject(Prohibited, "test")
				}
			}()

			server := <-serverAgreed
			if server.err != nil {
				t.Fatal(server.err)
			}
			if server.cipher != cipher || server.mac == "" {
				t.Fatalf("the server agreed on %q with MAC %q", server.cipher, server.mac)
			}
			algorithms := client.(AlgorithmsConnMetadata).Algorithms()
			if algorithms.Read.Cipher != cipher || algorithms.Write.Cipher != cipher {
				t.Fatalf("the client agreed on %+v", algorithms)
			}
		})
	}
}
