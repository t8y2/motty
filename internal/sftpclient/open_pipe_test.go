package sftpclient

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func TestOpenPipeCancelsAndAborts(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	var aborted atomic.Bool
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := OpenPipe(ctx, c1, c1, func() {
		aborted.Store(true)
		_ = c1.Close()
	})
	if err == nil {
		t.Fatal("expected error on canceled OpenPipe")
	}
	if !aborted.Load() {
		t.Fatal("expected abort callback to run")
	}
}

func TestOpenPipeRoundTrip(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv, err := sftp.NewServer(c2)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = srv.Serve()
		_ = srv.Close()
	}()

	var aborted atomic.Bool
	remote, err := OpenPipe(context.Background(), c1, c1, func() {
		aborted.Store(true)
		_ = c1.Close()
	})
	if err != nil {
		t.Fatalf("OpenPipe failed: %v", err)
	}
	if _, err := remote.Getwd(); err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	if err := remote.Close(); err != nil && err != io.EOF {
		t.Fatalf("Close failed: %v", err)
	}
	if !aborted.Load() {
		t.Fatal("expected Close to invoke abort")
	}
}
