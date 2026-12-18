package x11fwd

import (
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// MaxTCPClients bounds the X11 clients connected over the built-in server's
// TCP port at once, as MaxChannels does for forwarded channels.
const MaxTCPClients = 32

// TCPConfig configures ListenTCP, the built-in display server's optional port.
type TCPConfig struct {
	// Display is the display number: the listener binds TCP port 6000+Display.
	Display int
	// LoopbackOnly binds 127.0.0.1 and nothing else. Without it the port is
	// open on every interface, and connections from other computers are
	// accepted only when Authorize allows them.
	LoopbackOnly bool
	// Cookie is the MIT-MAGIC-COOKIE-1 cookie connections from this computer
	// must present. The caller writes the same cookie to an Xauthority file.
	Cookie [16]byte
	// Authorize decides a connection from another computer, given its address.
	// Nil refuses every such connection. It may block while the user decides.
	Authorize func(remote net.IP) bool
	// Serve takes an authorized client whose setup packet has been read, with
	// its authorization cleared as for a forwarded channel. It owns conn and
	// returns when the connection ends.
	Serve func(setup []byte, conn io.ReadWriteCloser)
	// Listen opens the port; nil uses net.Listen. Tests supply a listener on
	// an ephemeral port.
	Listen func(network, address string) (net.Listener, error)
}

// TCPListener serves X clients that connect straight to the built-in display
// server's TCP port instead of coming through an SSH forwarding channel. It
// reads and checks each client's setup packet before passing the connection on.
type TCPListener struct {
	ln        net.Listener
	display   int
	cookie    [16]byte
	authorize func(net.IP) bool
	serve     func([]byte, io.ReadWriteCloser)
	slots     chan struct{}
	closed    chan struct{}
	once      sync.Once
}

// ListenTCP binds the display's TCP port and starts accepting X clients.
func ListenTCP(config TCPConfig) (*TCPListener, error) {
	port := 6000 + config.Display
	if config.Display < 0 || port > 65535 {
		return nil, errors.New("x11: display number out of range")
	}
	listen := config.Listen
	if listen == nil {
		listen = net.Listen
	}
	host := ""
	if config.LoopbackOnly {
		host = "127.0.0.1"
	}
	ln, err := listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	listener := &TCPListener{
		ln: ln, display: config.Display, cookie: config.Cookie,
		authorize: config.Authorize, serve: config.Serve,
		slots: make(chan struct{}, MaxTCPClients), closed: make(chan struct{}),
	}
	go listener.acceptLoop()
	return listener, nil
}

// Display is the display number the listener serves.
func (l *TCPListener) Display() int { return l.display }

// Addr is the address the port is bound to.
func (l *TCPListener) Addr() net.Addr { return l.ln.Addr() }

// Close stops accepting connections. Clients already connected continue until
// the display server closes them.
func (l *TCPListener) Close() error {
	var err error
	l.once.Do(func() {
		close(l.closed)
		err = l.ln.Close()
	})
	return err
}

func (l *TCPListener) acceptLoop() {
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			select {
			case <-l.closed:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// A transient accept failure (a descriptor limit, say) must not
			// end the listener; pause briefly instead of spinning on it.
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case l.slots <- struct{}{}:
			go func() {
				defer func() { <-l.slots }()
				l.handle(conn)
			}()
		default:
			// At capacity: refuse the extra client without a setup reply.
			conn.Close()
		}
	}
}

// handle reads one client's setup packet and either hands the connection to
// the display server or answers the handshake with a failure.
func (l *TCPListener) handle(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(setupTimeout))
	setup, err := ReadSetup(conn)
	if err != nil {
		conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	order := setup.order()
	remote := remoteIP(conn)
	if remote == nil || !remote.IsLoopback() {
		if l.authorize == nil || !l.authorize(remote) {
			refuseSetup(conn, order, "Access denied")
			return
		}
	} else if setup.AuthName != cookieProtocol || subtle.ConstantTimeCompare(setup.AuthData, l.cookie[:]) != 1 {
		refuseSetup(conn, order, "Invalid MIT-MAGIC-COOKIE-1 key")
		return
	}
	// The display server needs no authorization: this layer has checked it.
	setup.AuthName, setup.AuthData = "", nil
	l.serve(setup.Marshal(), conn)
}

func remoteIP(conn net.Conn) net.IP {
	if addr, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		return addr.IP
	}
	return nil
}

// refuseSetup answers a client's connection setup with the protocol's
// Connection Setup Failed packet, so Xlib reports the reason and exits instead
// of waiting for a reply that never comes.
func refuseSetup(conn net.Conn, order binary.ByteOrder, reason string) {
	if len(reason) > 255 {
		reason = reason[:255]
	}
	data := make([]byte, 8+pad4(len(reason)))
	data[0] = 0
	data[1] = byte(len(reason))
	order.PutUint16(data[2:], 11)
	order.PutUint16(data[4:], 0)
	order.PutUint16(data[6:], uint16(pad4(len(reason))/4))
	copy(data[8:], reason)
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write(data)
	conn.Close()
}
