package sftpclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// silentSessionServer accepts every session channel and answers none of its
// requests, as a server that binds a connection to its first session and leaves
// a later one waiting instead of refusing it. The returned channel reports when
// a session channel ends, which is what proves the client closed the one it
// could not use.
func silentSessionServer(t *testing.T) (*ssh.Client, <-chan struct{}) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(signer)
	sessions := make(chan struct{}, 1)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer connection.Close()
		_, channels, requests, handshakeErr := ssh.NewServerConn(connection, server)
		if handshakeErr != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(ssh.UnknownChannelType, "session required")
				continue
			}
			channel, channelRequests, acceptErr := incoming.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				for range channelRequests {
					// A request that is never answered leaves its client waiting.
				}
				sessions <- struct{}{}
				_ = channel.Close()
			}()
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "tester",
		HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, sessions
}

// A server that accepts the session channel and then never answers would keep
// the open forever on its own; ctx must end it and leave the connection usable
// rather than a stalled channel behind (issue #3092).
func TestOpenWithinGivesUpOnASilentServer(t *testing.T) {
	client, sessions := silentSessionServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	remote, err := OpenWithin(ctx, client)
	if remote != nil {
		t.Fatal("a silent server produced a subsystem")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the context deadline", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the open took %v to give up", elapsed)
	}
	select {
	case <-sessions:
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled session was left open")
	}
}

// noisySubsystemServer accepts the SFTP subsystem and writes a line before any
// SFTP packet, as a server whose session setup prints a banner on every channel
// once the connection already has a shell.
func noisySubsystemServer(t *testing.T) *ssh.Client {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(signer)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer connection.Close()
		_, channels, requests, handshakeErr := ssh.NewServerConn(connection, server)
		if handshakeErr != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(ssh.UnknownChannelType, "session required")
				continue
			}
			channel, channelRequests, acceptErr := incoming.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				for request := range channelRequests {
					if request.Type == "subsystem" {
						_ = request.Reply(true, nil)
						_, _ = channel.Write([]byte("Welcome to the server\r\n"))
						continue
					}
					_ = request.Reply(true, nil)
				}
			}()
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "tester",
		HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// Text ahead of the SFTP version still reads as channel noise, which is what
// makes the caller retry the files on a connection with no shell.
func TestOpenWithinReportsChannelNoise(t *testing.T) {
	client := noisySubsystemServer(t)
	remote, err := OpenWithin(context.Background(), client)
	if remote != nil {
		t.Fatal("a noisy channel produced a subsystem")
	}
	if !IsChannelNoise(err) {
		t.Fatalf("err = %v, want channel noise", err)
	}
}
