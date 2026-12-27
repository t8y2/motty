package workbench

import (
	"context"
	"testing"

	"motty/internal/sshconn"
)

// lender is a fake connection that can lend itself, as the real one does.
type lender struct {
	*fakeConn
	world *sharingWorld
}

func (l *lender) Share(func()) (Connection, error) {
	l.fakeConn.mu.Lock()
	connected := l.fakeConn.status.Phase == sshconn.PhaseConnected
	l.fakeConn.mu.Unlock()
	if !connected || l.world.refuse {
		return nil, sshconn.ErrNotShareable
	}
	child := &fakeConn{shellErr: l.world.lentShellErr, shellHold: l.world.lentShellHold, sftp: l.world.lentSFTP, sftpErr: l.world.lentSFTPErr}
	l.fakeConn.mu.Lock()
	generation, fingerprint := l.fakeConn.status.ConnectionGeneration, l.fakeConn.status.HostKey.Fingerprint
	l.fakeConn.mu.Unlock()
	child.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ConnectionGeneration = generation
		status.HostKey.Fingerprint = fingerprint
	})
	l.world.shared = append(l.world.shared, child)
	lent := &lender{fakeConn: child, world: l.world}
	if l.world.slowShells || child.shellHold != nil {
		return &slowLender{lender: lent}, nil
	}
	return lent, nil
}

// slowLender is a lent connection whose shell opens on the network's time, as
// a real one does.
type slowLender struct{ *lender }

func (*slowLender) opensShellSlowly() bool { return true }

type sharingWorld struct {
	*world
	shared []*fakeConn
	refuse bool
	// lentShellErr, when set, is what every lent connection answers a shell
	// request with, as a server at its session limit does.
	lentShellErr  error
	lentShellHold chan struct{}
	lentSFTP      *workbenchSFTPRemote
	lentSFTPErr   error
	// slowShells lends connections whose shells open in the background, so a
	// test can hold the request there.
	slowShells bool
}

// newSharingWorld dials connections that can be shared.
func newSharingWorld(t testing.TB) (*sharingWorld, Options) {
	t.Helper()
	known, options := newWorld(t)
	sharing := &sharingWorld{world: known}
	options.Dial = func(config sshconn.Config) Connection {
		fake := &fakeConn{}
		known.configs = append(known.configs, config)
		known.conns = append(known.conns, fake)
		return &lender{fakeConn: fake, world: sharing}
	}
	return sharing, options
}

func (world *sharingWorld) connectFirst(t testing.TB, state *State) *fakeConn {
	t.Helper()
	openHost(state)
	if len(world.conns) != 1 {
		t.Fatalf("dials = %d", len(world.conns))
	}
	fake := world.conns[0]
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.ConnectionGeneration = uint64(len(world.conns))
		status.HostKey.Fingerprint = "SHA256:test"
	})
	state.Wake()
	return fake
}

// sudoLender is a lending connection whose session turned the tools' sudo
// switch on, so a container shell can borrow that authorization.
type sudoLender struct{ *lender }

func (*sudoLender) RunSudoCommand(context.Context, string, string, int) ([]byte, error) {
	return nil, nil
}

func TestLinkOriginDoesNotOfferTabSharing(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	if host.CatalogID == "" {
		t.Fatal("sample host has no catalog id")
	}
	host.ShareTabs = true
	if state.tabShareFor(&Session{host: host}, sshconn.Config{}) == nil {
		t.Fatal("ordinary host should offer tab sharing")
	}
	host.linkOrigin = 7
	if state.tabShareFor(&Session{host: host}, sshconn.Config{}) != nil {
		t.Fatal("link-opened host must not offer tab sharing")
	}
}
