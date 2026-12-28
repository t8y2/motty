package vnc

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"motty/internal/desktop"
)

// ardPeer answers Apple Remote Desktop authentication (RFB security type 30)
// and then describes a desktop. It does not decrypt the credentials: what the
// session keeps after the server accepts them is what this test checks.
func ardPeer(t *testing.T, conn net.Conn) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			done <- err
			return
		}
		if _, err := conn.Write([]byte("RFB 003.008\n")); err != nil {
			done <- err
			return
		}
		if _, err := io.ReadFull(conn, make([]byte, 12)); err != nil { // the client's banner
			done <- err
			return
		}
		if _, err := conn.Write([]byte{1, 30}); err != nil { // one security type: ARD
			done <- err
			return
		}
		choice := make([]byte, 1)
		if _, err := io.ReadFull(conn, choice); err != nil || choice[0] != 30 {
			done <- errNotARD
			return
		}
		// Diffie-Hellman parameters: generator 2, an odd 128-byte modulus and
		// public key 2, so the client's exponentiation stays cheap.
		parameters := make([]byte, 4+2*128)
		binary.BigEndian.PutUint16(parameters[0:], 2)
		binary.BigEndian.PutUint16(parameters[2:], 128)
		prime := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 1023), big.NewInt(1))
		prime.FillBytes(parameters[4:132])
		big.NewInt(2).FillBytes(parameters[132:])
		if _, err := conn.Write(parameters); err != nil {
			done <- err
			return
		}
		// The encrypted account and password, then the client's public key.
		if _, err := io.ReadFull(conn, make([]byte, 2*128)); err != nil {
			done <- err
			return
		}
		if _, err := conn.Write([]byte{0, 0, 0, 0}); err != nil { // the credentials were accepted
			done <- err
			return
		}
		if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil { // ClientInit
			done <- err
			return
		}
		init := make([]byte, 24)
		binary.BigEndian.PutUint16(init[0:], 800)
		binary.BigEndian.PutUint16(init[2:], 600)
		init[4], init[5], init[6], init[7] = 32, 24, 0, 1 // 32 bits, true colour
		binary.BigEndian.PutUint16(init[8:], 255)         // red
		binary.BigEndian.PutUint16(init[10:], 255)        // green
		binary.BigEndian.PutUint16(init[12:], 255)        // blue
		init[14], init[15], init[16] = 16, 8, 0           // shifts
		binary.BigEndian.PutUint32(init[20:], 4)
		if _, err := conn.Write(append(init, "test"...)); err != nil {
			done <- err
			return
		}
		// The client's pixel format and encodings, then it waits for picture
		// data; the test closes the connection when it is done.
		if _, err := io.ReadFull(conn, make([]byte, 20+4+4*8)); err != nil {
			done <- err
			return
		}
		_, _ = io.Copy(io.Discard, conn)
		done <- nil
	}()
	return done
}

var errNotARD = errors.New("the client did not choose Apple Remote Desktop authentication")

// TestTheSessionKeepsTheSystemAccountItAuthenticated: the workbench types this
// account's password at the login window macOS shows after ARD authentication,
// so the session has to keep what the server accepted.
func TestTheSessionKeepsTheSystemAccountItAuthenticated(t *testing.T) {
	client, server := net.Pipe()
	peer := ardPeer(t, server)
	session, err := Open(context.Background(), func(context.Context, string, string) (net.Conn, error) {
		return client, nil
	}, "mac.example.com:5900", desktop.Options{
		Username: "yfb",
		AskCredentials: func() (string, string, error) {
			return "yfb", "correct horse battery staple", nil
		},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !session.CommandPastes() {
		t.Fatal("an Apple Remote Desktop server was not recognized for Command+V")
	}
	username, password, ok := session.Account()
	if !ok || username != "yfb" || password != "correct horse battery staple" {
		t.Fatalf("the session kept %q/%q as its account (%v)", username, password, ok)
	}
	session.Close()
	if err := <-peer; err != nil {
		t.Fatal(err)
	}
}
