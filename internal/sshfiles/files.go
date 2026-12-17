// Package sshfiles opens the file backends (SFTP and SCP) for one authenticated
// SSH connection. It is shared by the desktop workbench and the relay's
// server-side session service so both pick the same transport and apply the same
// endpoint checks.
package sshfiles

import (
	"context"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// OpenSFTP opens the SFTP backend for conn.
func OpenSFTP(conn *sshconn.Conn) (sftpclient.Remote, error) {
	return openFileRemote(conn, context.Background(), sftpclient.OpenWithin)
}

// OpenSudoSFTP opens SFTP through a command run under sudo.
func OpenSudoSFTP(conn *sshconn.Conn, password string) (sftpclient.Remote, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return openFileRemote(conn, ctx, func(ctx context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		return sftpclient.OpenSudo(ctx, client, password)
	})
}

// OpenSCP opens the SCP backend for a server that has no SFTP subsystem.
func OpenSCP(conn *sshconn.Conn) (sftpclient.Remote, error) {
	// SCP runs commands rather than a subsystem, and its opener has no context to
	// honor; the endpoint comparison below still ends on its own deadline.
	return openFileRemote(conn, context.Background(), func(_ context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		return sftpclient.OpenSCP(client)
	})
}

// fileOpener opens a file backend on an SSH connection. ctx bounds the open
// where the backend can honor it.
type fileOpener func(context.Context, *ssh.Client) (sftpclient.Remote, error)

// fileEndpointProbeTimeout bounds how long the file panel waits for the primary
// connection to answer a file-subsystem probe. The probe costs one round trip on
// a connection that is already open; a gateway that accepts the extra session
// and then never answers it must not hold the panel at "Loading remote files"
// (issue #3092).
const fileEndpointProbeTimeout = 3 * time.Second

// openFileRemote opens a file backend over FileClient, retrying once on the
// primary connection when the auxiliary transport's subsystem request is
// refused or noisy. When FileClient hands back a dedicated transport, it also
// confirms that transport reaches the same endpoint as the interactive shell
// before using it: a bastion or access gateway that binds each SSH connection to
// the asset chosen on it serves its own file system on a fresh connection, so
// the shell would sit on the selected asset while the file panel listed the
// gateway's own directories (issues #2759 and #2857). The check opens the same
// backend on the primary connection and compares the working directory; when it
// cannot open there — a server that permits only one session per connection, or
// refuses that backend — the dedicated transport is kept, since it is then the
// only way to the files.
func openFileRemote(conn *sshconn.Conn, ctx context.Context, open fileOpener) (sftpclient.Remote, error) {
	client, err := conn.FileClient(ctx)
	if err != nil {
		return nil, err
	}
	remote, err := open(ctx, client)
	if err != nil && !sftpclient.IsSubsystemRefused(err) && !sftpclient.IsChannelNoise(err) && conn.InvalidateFileClient(client) {
		if fresh, ferr := conn.FileClient(ctx); ferr == nil {
			client = fresh
			remote, err = open(ctx, fresh)
		}
	}
	if err != nil {
		return nil, err
	}
	if primary, perr := conn.SessionClient(ctx); perr == nil && primary != client && !sameFileEndpoint(ctx, open, primary, remote) {
		// The dedicated transport answered on a different endpoint than the
		// shell (a gateway that reopened its menu): read the files over the
		// primary connection, which the shell already proved is the asset the
		// user selected.
		remote.Close()
		conn.InvalidateFileClient(client)
		primaryRemote, oerr := open(ctx, primary)
		if oerr != nil {
			return nil, oerr
		}
		client, remote = primary, primaryRemote
	}
	return sftpclient.WithLiveness(remote, func() bool { return conn.FileClientAlive(client) }), nil
}

// sameFileEndpoint reports whether the file backend opened on the primary
// connection reaches the same place as the one on the dedicated transport, by
// comparing their working directory. It answers true when the primary backend
// cannot be opened, does not answer within fileEndpointProbeTimeout, or reports
// no directory: the dedicated transport is then kept, as there is nothing to
// compare against and it is the only transport the server exposed for files.
func sameFileEndpoint(ctx context.Context, open fileOpener, primary *ssh.Client, dedicated sftpclient.Remote) bool {
	probeCtx, cancel := context.WithTimeout(ctx, fileEndpointProbeTimeout)
	defer cancel()
	type probeResult struct {
		cwd string
		err error
	}
	answered := make(chan probeResult, 1)
	go func() {
		probe, err := open(probeCtx, primary)
		if err != nil {
			answered <- probeResult{err: err}
			return
		}
		defer probe.Close()
		stop := context.AfterFunc(probeCtx, func() { _ = probe.Close() })
		defer stop()
		cwd, err := probe.Getwd()
		answered <- probeResult{cwd: cwd, err: err}
	}()
	var want string
	select {
	case probe := <-answered:
		if probe.err != nil {
			return true
		}
		want = probe.cwd
	case <-probeCtx.Done():
		return true
	}
	got, err := dedicated.Getwd()
	if err != nil {
		return true
	}
	return want == got
}
