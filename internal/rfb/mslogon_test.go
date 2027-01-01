package rfb

import (
	"bytes"
	"crypto/cipher"
	"crypto/des"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func decryptMSLogonField(t *testing.T, src []byte, rawKey [msLogonParamBytes]byte) string {
	t.Helper()
	var desKey [msLogonParamBytes]byte
	for i, b := range rawKey {
		desKey[i] = reverseByteBits(b)
	}
	block, err := des.NewCipher(desKey[:])
	if err != nil {
		t.Fatalf("des.NewCipher: %v", err)
	}
	plain := make([]byte, len(src))
	cipher.NewCBCDecrypter(block, rawKey[:]).CryptBlocks(plain, src)
	end := bytes.IndexByte(plain, 0)
	if end < 0 {
		t.Fatalf("decrypted MS-Logon II field has no NUL terminator: %x", plain)
	}
	for i := end; i < len(plain); i++ {
		if plain[i] != 0 {
			t.Fatalf("decrypted MS-Logon II field has non-zero padding at %d: %x", i, plain[i])
		}
	}
	return string(plain[:end])
}

func runMSLogonServer(t *testing.T, offered []byte, gen, mod, serverPriv uint64, wantUser, wantPass string, reason string) (net.Conn, <-chan error) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	done := make(chan error, 1)
	go func() {
		defer serverConn.Close()
		var err error
		defer func() { done <- err }()

		if _, err = io.WriteString(serverConn, "RFB 003.008\n"); err != nil {
			return
		}
		var banner [12]byte
		if _, err = io.ReadFull(serverConn, banner[:]); err != nil {
			return
		}
		msg := append([]byte{byte(len(offered))}, offered...)
		if _, err = serverConn.Write(msg); err != nil {
			return
		}
		var chosen [1]byte
		if _, err = io.ReadFull(serverConn, chosen[:]); err != nil {
			return
		}
		if chosen[0] != securityMSLogonII {
			err = errors.New("unexpected security type chosen")
			return
		}

		g := new(big.Int).SetUint64(gen)
		m := new(big.Int).SetUint64(mod)
		a := new(big.Int).SetUint64(serverPriv)
		serverPub := new(big.Int).Exp(g, a, m)

		var params [3 * msLogonParamBytes]byte
		g.FillBytes(params[0:8])
		m.FillBytes(params[8:16])
		serverPub.FillBytes(params[16:24])
		if _, err = serverConn.Write(params[:]); err != nil {
			return
		}

		var reply [msLogonMessageBytes]byte
		if _, err = io.ReadFull(serverConn, reply[:]); err != nil {
			return
		}
		clientPub := new(big.Int).SetBytes(reply[:msLogonParamBytes])
		shared := new(big.Int).Exp(clientPub, a, m)
		var key [msLogonParamBytes]byte
		shared.FillBytes(key[:])

		gotUser := decryptMSLogonField(t, reply[msLogonParamBytes:msLogonParamBytes+msLogonUsernameBytes], key)
		gotPass := decryptMSLogonField(t, reply[msLogonParamBytes+msLogonUsernameBytes:], key)
		if gotUser != wantUser || gotPass != wantPass {
			_ = binary.Write(serverConn, binary.BigEndian, uint32(1))
			if reason != "" {
				_ = binary.Write(serverConn, binary.BigEndian, uint32(len(reason)))
				_, _ = io.WriteString(serverConn, reason)
			}
			return
		}
		if err = binary.Write(serverConn, binary.BigEndian, uint32(0)); err != nil {
			return
		}

		var sharedFlag [1]byte
		if _, err = io.ReadFull(serverConn, sharedFlag[:]); err != nil {
			return
		}
		var init [24]byte
		binary.BigEndian.PutUint16(init[0:2], 64)
		binary.BigEndian.PutUint16(init[2:4], 48)
		init[4], init[5], init[7] = 32, 24, 1
		binary.BigEndian.PutUint16(init[8:10], 255)
		binary.BigEndian.PutUint16(init[10:12], 255)
		binary.BigEndian.PutUint16(init[12:14], 255)
		init[14], init[15], init[16] = 16, 8, 0
		name := "UltraVNC"
		binary.BigEndian.PutUint32(init[20:24], uint32(len(name)))
		if _, err = serverConn.Write(append(init[:], name...)); err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, serverConn)
	}()
	return clientConn, done
}

func TestMSLogonIIHandshakeWithUltraMarker(t *testing.T) {
	// Typical 31-bit safe-style prime parameters matching UltraVNC's 64-bit DH wire format.
	const (
		gen        uint64 = 5
		mod        uint64 = 0x7fffffff
		serverPriv uint64 = 0x1234567
	)
	for _, tc := range []struct {
		name   string
		config Config
	}{
		{
			name:   "stored account",
			config: Config{Username: `DOMAIN\alice`, Password: "correct-horse-battery-staple", Timeout: 2 * time.Second},
		},
		{
			name: "ask credentials callback",
			config: Config{
				AskCredentials: func() (string, string, error) {
					return `DOMAIN\alice`, "correct-horse-battery-staple", nil
				},
				Timeout: 2 * time.Second,
			},
		},
		{
			name: "stored username with ask password callback",
			config: Config{
				Username:    `DOMAIN\alice`,
				AskPassword: func() (string, error) { return "correct-horse-battery-staple", nil },
				Timeout:     2 * time.Second,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := runMSLogonServer(t, []byte{17, 113}, gen, mod, serverPriv, `DOMAIN\alice`, "correct-horse-battery-staple", "")
			defer conn.Close()

			client, err := Connect(conn, tc.config)
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			if client.SecurityMode != "MS-Logon II" || client.Authentication != "user-password" {
				client.Close()
				t.Fatalf("negotiated mode = %q, authentication = %q", client.SecurityMode, client.Authentication)
			}
			if client.Security != securityMSLogonII {
				client.Close()
				t.Fatalf("Security = %d, want %d", client.Security, securityMSLogonII)
			}
			if client.Encrypted {
				client.Close()
				t.Fatal("Encrypted = true, want false for MS-Logon II")
			}
			client.Close()
			if serverErr := <-done; serverErr != nil {
				t.Fatalf("server error: %v", serverErr)
			}
		})
	}
}

func TestMSLogonIIAuthFailureAndMissingCredentials(t *testing.T) {
	const (
		gen        uint64 = 5
		mod        uint64 = 0x7fffffff
		serverPriv uint64 = 0x7654321
	)
	t.Run("wrong password returns ErrAuthFailed with reason", func(t *testing.T) {
		conn, done := runMSLogonServer(t, []byte{17, 113}, gen, mod, serverPriv, "alice", "secret", "bad credentials")
		defer conn.Close()

		_, err := Connect(conn, Config{Username: "alice", Password: "wrong", Timeout: 2 * time.Second})
		if !errors.Is(err, ErrAuthFailed) || !strings.Contains(err.Error(), "bad credentials") {
			t.Fatalf("err = %v, want ErrAuthFailed containing reason", err)
		}
		if serverErr := <-done; serverErr != nil {
			t.Fatalf("server error: %v", serverErr)
		}
	})

	t.Run("missing credentials returns ErrAuthRequired", func(t *testing.T) {
		conn, _ := runMSLogonServer(t, []byte{17, 113}, gen, mod, serverPriv, "alice", "secret", "")
		defer conn.Close()

		_, err := Connect(conn, Config{Timeout: 2 * time.Second})
		if !errors.Is(err, ErrAuthRequired) {
			t.Fatalf("err = %v, want ErrAuthRequired", err)
		}
	})
}

func TestReadMSLogonParametersValidation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		gen, mod, pub uint64
	}{
		{"generator too small", 1, 0x7fffffff, 2},
		{"even modulus", 5, 100, 3},
		{"modulus too small", 5, 3, 2},
		{"public key too small", 5, 0x7fffffff, 1},
		{"public key out of range", 5, 0x7fffffff, 0x7fffffff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wire [3 * msLogonParamBytes]byte
			binary.BigEndian.PutUint64(wire[0:8], tc.gen)
			binary.BigEndian.PutUint64(wire[8:16], tc.mod)
			binary.BigEndian.PutUint64(wire[16:24], tc.pub)
			if _, err := readMSLogonParameters(bytes.NewReader(wire[:])); !errors.Is(err, ErrProtocol) {
				t.Fatalf("err = %v, want ErrProtocol", err)
			}
		})
	}
}

func TestMSLogonIICredentialValidation(t *testing.T) {
	const (
		gen        uint64 = 5
		mod        uint64 = 0x7fffffff
		serverPriv uint64 = 0x1122334
	)
	for _, tc := range []struct {
		name, user, pass string
	}{
		{"username too long", strings.Repeat("a", msLogonUsernameBytes), "pw"},
		{"password too long", "user", strings.Repeat("b", msLogonPasswordBytes)},
		{"username with NUL", "a\x00b", "pw"},
		{"password with NUL", "user", "p\x00w"},
		{"invalid UTF-8 username", "\xff", "pw"},
		{"invalid UTF-8 password", "user", "\xff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, _ := runMSLogonServer(t, []byte{17, 113}, gen, mod, serverPriv, "user", "pw", "")
			defer conn.Close()

			_, err := Connect(conn, Config{Username: tc.user, Password: tc.pass, Timeout: 2 * time.Second})
			if !errors.Is(err, ErrProtocol) {
				t.Fatalf("err = %v, want ErrProtocol", err)
			}
		})
	}
}
