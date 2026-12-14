package sftpclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// sftpSessionServer serves the SFTP subsystem on every session channel and
// closes the channel once the subsystem ends, as OpenSSH does when the client
// closes its side.
func sftpSessionServer(t *testing.T) *ssh.Client {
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
	root := t.TempDir()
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
					if request.Type != "subsystem" {
						_ = request.Reply(false, nil)
						continue
					}
					_ = request.Reply(true, nil)
					go func() {
						defer channel.Close()
						files, serveErr := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(root))
						if serveErr != nil {
							return
						}
						_ = files.Serve()
						_ = files.Close()
					}()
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

// Closing a subsystem ends it on the server, which closes the channel in answer;
// the SSH session answers that close on its own, and the session close that
// follows must not surface as an error to a caller whose work is done (an agent
// file read reported EOF for every read once the session was closed with the
// subsystem). Whichever close reaches the session first, the caller sees none.
func TestClosingAnOpenSubsystemReportsNoError(t *testing.T) {
	client := sftpSessionServer(t)
	for i := range 20 {
		opened, err := OpenWithin(context.Background(), client)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := opened.Getwd(); err != nil {
			t.Fatal(err)
		}
		if err := opened.Close(); err != nil {
			t.Fatalf("close %d = %v, want nil", i, err)
		}
	}
}
