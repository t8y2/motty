package sftpclient

import (
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type delayedSFTPChannel struct {
	ssh.AbortableChannel
	started, resumed, aborted chan struct{}
	once                      sync.Once
}

func (ch *delayedSFTPChannel) Write(p []byte) (int, error) {
	close(ch.started)
	<-ch.resumed
	return len(p), nil
}

func (ch *delayedSFTPChannel) Abort() { ch.once.Do(func() { close(ch.aborted) }) }

func (ch *delayedSFTPChannel) Aborted() <-chan struct{} { return ch.aborted }

func TestSFTPStreamCloseReleasesPendingWrite(t *testing.T) {
	channel := &delayedSFTPChannel{started: make(chan struct{}), resumed: make(chan struct{}), aborted: make(chan struct{})}
	defer close(channel.resumed)
	stream := &sftpChannelStream{AbortableChannel: channel}
	result := make(chan error, 1)
	go func() {
		_, err := stream.Write([]byte("test data"))
		result <- err
	}()
	select {
	case <-channel.started:
	case <-time.After(time.Second):
		t.Fatal("writer did not start")
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("write returned %v, want closed pipe", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stream close did not release the caller of Write")
	}
}
