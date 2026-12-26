package sftpclient

import (
	"context"

	"golang.org/x/crypto/ssh"
)

// openFileSession opens a command session for the backends that run a command
// instead of the SFTP subsystem. It rests on the same channel as the subsystem
// does: ctx gives up the open, and closing the session ends everything local
// without waiting for the server.
func openFileSession(ctx context.Context, client *ssh.Client) (*ssh.Session, *sftpChannelStream, error) {
	channel, requests, err := openSessionChannel(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	stream := &sftpChannelStream{AbortableChannel: channel}
	session, err := (&ssh.Client{Conn: openedChannel{client, stream, untilAborted(stream, requests)}}).NewSession()
	if err != nil {
		_ = stream.Close()
		return nil, nil, err
	}
	return session, stream, nil
}

// openedChannel hands ssh.Client.NewSession a channel that is already open.
type openedChannel struct {
	ssh.Conn
	stream   *sftpChannelStream
	requests <-chan *ssh.Request
}

func (conn openedChannel) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	return conn.stream, conn.requests, nil
}

// untilAborted passes on the channel's requests, which a session follows to
// their end. The server's close ends them, and here so does giving up on it.
func untilAborted(channel ssh.AbortableChannel, requests <-chan *ssh.Request) <-chan *ssh.Request {
	passed := make(chan *ssh.Request)
	go func() {
		defer close(passed)
		for {
			select {
			case <-channel.Aborted():
				return
			case request, ok := <-requests:
				if !ok {
					return
				}
				select {
				case passed <- request:
				case <-channel.Aborted():
					return
				}
			}
		}
	}()
	return passed
}
