package sftpclient

import (
	"bytes"
	"io"

	"golang.org/x/crypto/ssh"
)

// sftpChannelStream leaves a packet already handed to the shared transport
// alone, but unblocks the SFTP client if that packet cannot make progress.
// pkg/sftp has one reader and serializes writes, so at most one operation in
// each direction can still own a buffer after abort. No later I/O is admitted.
type sftpChannelStream struct {
	ssh.AbortableChannel
	stop func() bool
}

func (ch *sftpChannelStream) Write(p []byte) (int, error) {
	if ch.aborted() {
		return 0, io.ErrClosedPipe
	}
	// The buffer belongs to pkg/sftp, which can reuse it as soon as Write
	// returns, even while the shared SSH transport is still holding the packet.
	data := bytes.Clone(p)
	return ch.await(func() (int, error) { return ch.AbortableChannel.Write(data) })
}

func (ch *sftpChannelStream) Read(p []byte) (int, error) {
	if ch.aborted() {
		return 0, io.EOF
	}
	// SSH Read can itself block sending a window adjustment on the transport.
	buf := make([]byte, len(p))
	n, err := ch.await(func() (int, error) { return ch.AbortableChannel.Read(buf) })
	copy(p, buf[:n])
	if err == io.ErrClosedPipe {
		err = io.EOF
	}
	return n, err
}

func (ch *sftpChannelStream) aborted() bool {
	select {
	case <-ch.Aborted():
		return true
	default:
		return false
	}
}

func (ch *sftpChannelStream) await(ioCall func() (int, error)) (int, error) {
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		if ch.aborted() {
			done <- result{0, io.ErrClosedPipe}
			return
		}
		n, err := ioCall()
		done <- result{n, err}
	}()
	select {
	case r := <-done:
		if !ch.aborted() {
			return r.n, r.err
		}
	case <-ch.Aborted():
	}
	return 0, io.ErrClosedPipe
}

// CloseWrite does not follow a write that Close has just given up on.
func (ch *sftpChannelStream) CloseWrite() error {
	if ch.aborted() {
		return io.EOF
	}
	return ch.AbortableChannel.CloseWrite()
}

func (ch *sftpChannelStream) Close() error {
	ch.Abort()
	if ch.stop != nil {
		ch.stop()
	}
	return nil
}
