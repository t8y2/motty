package sftpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"motty/internal/sshconn"
)

var ErrSudoPasswordRequired = sshconn.ErrSudoPasswordRequired

const sudoSFTPCommand = "for server in /usr/lib/openssh/sftp-server /usr/lib/ssh/sftp-server /usr/libexec/openssh/sftp-server /usr/libexec/sftp-server /usr/local/libexec/sftp-server; do " +
	"if [ -x \"$server\" ]; then exec \"$server\"; fi; done; " +
	"echo sftp-server-not-found >&2; exit 127"

// sessionCloser is the privileged session a sudo remote closes with its
// subsystem; tests substitute a controller error for it.
type sessionCloser interface {
	Close() error
}

type sudoRemote struct {
	remote
	session sessionCloser
}

// Share returns a copy of this remote that releases pool instead of closing the
// privileged subsystem when it is closed.
func (client sudoRemote) Share(pool *Shared) Remote {
	client.remote.shared = pool
	client.remote.generation = pool.generation
	return client
}

func (client sudoRemote) Close() error {
	if client.remote.shared != nil {
		// A lease only gives the subsystem back; the pool closes the session
		// with the last one.
		return client.remote.shared.Release()
	}
	err := client.remote.Close()
	closeErr := client.session.Close()
	if errors.Is(closeErr, io.EOF) {
		// A privileged session whose channel already ended answers its close
		// with io.EOF, as the plain SFTP subsystem does; that is a clean end.
		closeErr = nil
	}
	return errors.Join(err, closeErr)
}

func OpenSudo(ctx context.Context, client *ssh.Client, password string) (Remote, error) {
	if client == nil {
		return nil, errors.New("sftp: SSH client is not connected")
	}
	var stream *sftpChannelStream
	channel, err := sshconn.OpenSudoWith(ctx, func(ctx context.Context) (session *ssh.Session, err error) {
		session, stream, err = openFileSession(ctx, client)
		return session, err
	}, sudoSFTPCommand, password)
	if err != nil {
		return nil, err
	}
	go io.Copy(io.Discard, channel.Stderr)
	readyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	stop := context.AfterFunc(readyCtx, func() { _ = channel.Close() })
	opened, err := sftp.NewClientPipe(channel.Stdout, channel.Stdin)
	stop()
	handshakeErr := readyCtx.Err()
	cancel()
	if err != nil {
		_ = channel.Close()
		if handshakeErr != nil {
			return nil, handshakeErr
		}
		return nil, fmt.Errorf("sftp: privileged subsystem: %w", err)
	}
	if handshakeErr != nil {
		_ = opened.Close()
		_ = channel.Close()
		return nil, handshakeErr
	}
	return sudoRemote{remote: remote{Client: opened, stream: stream, liveness: &remoteLiveness{}}, session: channel}, nil
}
