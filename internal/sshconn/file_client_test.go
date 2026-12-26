package sshconn

import (
	"context"
	"io"
	"testing"

	"golang.org/x/crypto/ssh"
)

// New file sessions go elsewhere once the file connection was given up on, but
// a transfer that still runs there is not to blame for it and gets to finish.
func TestAFileConnectionGivenUpOnKeepsItsTransfers(t *testing.T) {
	for name, giveUp := range map[string]func(*Conn, *ssh.Client){
		"invalidated": func(conn *Conn, client *ssh.Client) { conn.InvalidateFileClient(client) },
		"rejected":    func(conn *Conn, client *ssh.Client) { conn.RejectDedicatedFileClient(client) },
	} {
		t.Run(name, func(t *testing.T) {
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.shell = echoShell
				server.command = func(_ string, channel ssh.Channel) {
					_, _ = io.Copy(channel, channel)
					_ = channel.Close()
				}
			})
			h := dial(t, server, func(config *Config) { config.PrimaryShell = true })
			h.phase(PhaseHostKeyPrompt)
			h.conn.TrustHostKey(false)
			h.phase(PhasePasswordPrompt)
			h.conn.SubmitReusablePassword("secret")
			h.phase(PhaseConnected)
			openShell(t, h, 80, 24)

			files, err := h.conn.FileClient(context.Background())
			if err != nil || files == h.conn.Client() {
				t.Fatalf("no connection of its own for files: %v", err)
			}
			transfer, err := files.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			in, _ := transfer.StdinPipe()
			out, _ := transfer.StdoutPipe()
			if err := transfer.Start("transfer"); err != nil {
				t.Fatal(err)
			}

			giveUp(h.conn, files)
			next, err := h.conn.FileClient(context.Background())
			if err != nil || next == files {
				t.Fatalf("file sessions still go to the connection given up on (%v)", err)
			}
			got := make([]byte, 4)
			if _, err := io.WriteString(in, "data"); err != nil {
				t.Fatalf("the transfer lost its connection: %v", err)
			}
			if _, err := io.ReadFull(out, got); err != nil || string(got) != "data" {
				t.Fatalf("the transfer read %q, %v", got, err)
			}

			ended := make(chan struct{})
			go func() { _ = files.Wait(); close(ended) }()
			_ = transfer.Close()
			waitFor(t, "the connection to end with its last transfer", func() bool {
				select {
				case <-ended:
					return true
				default:
					return false
				}
			})
		})
	}
}
