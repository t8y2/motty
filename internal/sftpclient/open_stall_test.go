package sftpclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// TestOpenChannelAllowsSlowPhasesAcrossStallBound pins the open stall bound to
// silence rather than total elapsed time: each phase of the open takes longer
// than no single bound could cover all three together (issue: high-latency SFTP
// opens failing with "start subsystem: context deadline exceeded").
func TestOpenChannelAllowsSlowPhasesAcrossStallBound(t *testing.T) {
	const (
		phaseDelay = 150 * time.Millisecond
		stall      = 300 * time.Millisecond
	)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		tc, err := ln.Accept()
		if err != nil {
			return
		}
		defer tc.Close()
		_, channels, globals, err := ssh.NewServerConn(tc, cfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(globals)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(ssh.UnknownChannelType, "session required")
				continue
			}
			if !sleepOrStop(phaseDelay, stop) {
				return
			}
			channel, requests, err := incoming.Accept()
			if err != nil {
				return
			}
			go func() {
				defer channel.Close()
				for req := range requests {
					if req.Type == "subsystem" {
						if !sleepOrStop(phaseDelay, stop) {
							return
						}
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
						var header [4]byte
						if _, err := io.ReadFull(channel, header[:]); err != nil {
							return
						}
						if _, err := io.CopyN(io.Discard, channel, int64(binary.BigEndian.Uint32(header[:]))); err != nil {
							return
						}
						if !sleepOrStop(phaseDelay, stop) {
							return
						}
						if _, err := channel.Write([]byte{0, 0, 0, 5, 2, 0, 0, 0, 3}); err != nil {
							return
						}
						_, _ = io.Copy(io.Discard, channel)
						return
					}
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
				}
			}()
		}
	}()

	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            "test",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	start := time.Now()
	remote, err := openChannelStalled(context.Background(), client, false, stall)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("slow but answering server failed to open: %v (elapsed %v)", err, elapsed)
	}
	_ = remote.Close()
	if elapsed < 3*phaseDelay {
		t.Fatalf("server answered faster than the staged delays (%v)", elapsed)
	}
}

func TestOpenChannelGivesUpOnSilentPhase(t *testing.T) {
	client, _, _, _ := startupTestServer(t, "subsystem-reply")
	start := time.Now()
	_, err := openChannelStalled(context.Background(), client, false, 100*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected silent subsystem step to time out quickly, took %v", elapsed)
	}
	if ok, _, err := client.SendRequest("still-connected", true, nil); err != nil || !ok {
		t.Fatalf("shared SSH transport unusable after a stalled open: %v, %v", ok, err)
	}
}

func sleepOrStop(d time.Duration, stop <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-stop:
		return false
	}
}
