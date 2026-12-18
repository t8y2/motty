package x11fwd

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// MaxChannels bounds the X11 channels open at once on one connection: a
// remote program that opens windows in a loop must not exhaust descriptors.
const MaxChannels = 32

// setupTimeout is how long a new channel may take to send its setup packet.
const setupTimeout = 10 * time.Second

// Hub serves the "x11" channels the server opens on one SSH connection. The
// protocol does not say which session a channel belongs to, so every session
// that asked for forwarding registers a Grant and the cookie in the channel's
// setup packet picks the one it is for.
type Hub struct {
	slots chan struct{}

	mu      sync.Mutex
	grants  []*Grant
	builtin Builtin
}

// Builtin is an X server inside the application. When set, sessions whose
// DISPLAY was not chosen explicitly forward to the computer's usual X server
// when one is reachable, and fall back to this server otherwise.
type Builtin interface {
	// Display describes the virtual display for the forwarded session.
	Display() Display
	// Owns reports whether display is the built-in server's own TCP listener.
	// A session naming it keeps using the in-process path: the listener would
	// demand its own cookie and ask right back into this process.
	Owns(display Display) bool
	// Serve hands one validated client connection to the server. setup is the
	// client's setup packet with the fake per-session cookie; the server owns
	// conn and returns when the connection ends.
	Serve(setup []byte, conn io.ReadWriteCloser)
}

// SetBuiltin installs the built-in display server for new grants. Passing nil
// returns forwarding to the computer's own X server.
func (hub *Hub) SetBuiltin(builtin Builtin) {
	hub.mu.Lock()
	hub.builtin = builtin
	hub.mu.Unlock()
}

// NewHub returns a hub with no sessions.
func NewHub() *Hub { return &Hub{slots: make(chan struct{}, MaxChannels)} }

// Grant is one session's forwarding: a fake cookie, valid until released, and
// the real display it stands for.
type Grant struct {
	hub      *Hub
	cookie   [16]byte
	local    Local
	internal bool
}

// Register creates a grant for the display in env. It fails when there is no
// display to forward to or nothing is listening on it.
func (hub *Hub) Register(env Environ) (*Grant, error) {
	hub.mu.Lock()
	builtin := hub.builtin
	hub.mu.Unlock()
	if builtin != nil {
		local, resolveErr := Resolve(env)
		if resolveErr == nil && builtin.Owns(local.Display) {
			// The display named is the built-in server's own port, whether or
			// not DISPLAY was chosen explicitly.
			return hub.registerInternal(builtin)
		}
		switch env.Server {
		case ServerBuiltin:
			return hub.registerInternal(builtin)
		case ServerExternal:
			// Only the computer's own X server; never fall back to the
			// built-in one.
		default:
			if !env.ExplicitDisplay {
				// A session without an explicit DISPLAY keeps using the X server the
				// platform already has running (VcXsrv, XQuartz, Xorg); the built-in
				// server only stands in when none is reachable.
				if resolveErr == nil && local.Display.Probe() == nil {
					return hub.registerLocal(local)
				}
				return hub.registerInternal(builtin)
			}
		}
	} else if env.Server == ServerBuiltin {
		return nil, ErrNoBuiltin
	}
	local, err := Resolve(env)
	if err != nil {
		return nil, err
	}
	if err := local.Display.Probe(); err != nil {
		return nil, err
	}
	return hub.registerLocal(local)
}

// registerInternal makes a grant that serves out of the built-in display
// server rather than an external X server.
func (hub *Hub) registerInternal(builtin Builtin) (*Grant, error) {
	grant, err := hub.registerLocal(Local{Display: builtin.Display()})
	if err != nil {
		return nil, err
	}
	grant.internal = true
	return grant, nil
}

func (hub *Hub) registerLocal(local Local) (*Grant, error) {
	grant := &Grant{hub: hub, local: local}
	if _, err := rand.Read(grant.cookie[:]); err != nil {
		return nil, err
	}
	hub.mu.Lock()
	hub.grants = append(hub.grants, grant)
	hub.mu.Unlock()
	return grant, nil
}

// Cookie is the fake cookie as the x11-req request carries it: hex text.
func (grant *Grant) Cookie() string { return hex.EncodeToString(grant.cookie[:]) }

// Protocol is the authorization protocol of the request.
func (grant *Grant) Protocol() string { return cookieProtocol }

// Screen is the screen number of the request.
func (grant *Grant) Screen() uint32 { return uint32(grant.local.Display.Screen) }

// Release makes the fake cookie worthless. Channels already open continue.
func (grant *Grant) Release() {
	hub := grant.hub
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for index, other := range hub.grants {
		if other == grant {
			hub.grants = append(hub.grants[:index:index], hub.grants[index+1:]...)
			return
		}
	}
}

// match finds the grant whose fake cookie the setup presents. Every grant is
// compared, in constant time, whatever the outcome.
func (hub *Hub) match(setup Setup) *Grant {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	var found *Grant
	nameOK := setup.AuthName == cookieProtocol
	for _, grant := range hub.grants {
		if subtle.ConstantTimeCompare(setup.AuthData, grant.cookie[:]) == 1 && nameOK {
			found = grant
		}
	}
	return found
}

// Serve accepts the channels of ch until it closes.
func (hub *Hub) Serve(channels <-chan ssh.NewChannel) {
	for request := range channels {
		select {
		case hub.slots <- struct{}{}:
			go func() {
				defer func() { <-hub.slots }()
				hub.handle(request)
			}()
		default:
			request.Reject(ssh.ResourceShortage, "too many X11 channels")
		}
	}
}

func (hub *Hub) handle(request ssh.NewChannel) {
	channel, requests, err := request.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	defer channel.Close()
	timer := time.AfterFunc(setupTimeout, func() { channel.Close() })
	setup, err := ReadSetup(channel)
	if !timer.Stop() || err != nil {
		return
	}
	grant := hub.match(setup)
	if grant == nil {
		return
	}
	if grant.internal {
		hub.mu.Lock()
		builtin := hub.builtin
		hub.mu.Unlock()
		if builtin == nil {
			return
		}
		setup.AuthName, setup.AuthData = "", nil
		builtin.Serve(setup.Marshal(), channel)
		return
	}
	server, err := grant.local.Display.Dial()
	if err != nil {
		return
	}
	defer server.Close()
	setup.AuthName, setup.AuthData = grant.local.Auth.Name, grant.local.Auth.Data
	if _, err := server.Write(setup.Marshal()); err != nil {
		return
	}
	pipe(channel, server)
}

type halfCloser interface{ CloseWrite() error }

// pipe copies both ways until each direction has ended.
func pipe(channel ssh.Channel, server net.Conn) {
	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		io.Copy(server, channel)
		if half, ok := server.(halfCloser); ok {
			half.CloseWrite()
		}
	}()
	io.Copy(channel, server)
	channel.CloseWrite()
	wait.Wait()
}
