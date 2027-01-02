//go:build !js

package tsshd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trzsz/quic-go"
)

const (
	defaultConnectTimeout   = 10 * time.Second
	defaultHeartbeatTimeout = 3 * time.Second
	defaultAliveTimeout     = 10 * 24 * time.Hour
	defaultReconnectTimeout = 15 * time.Second
)

// Config describes one tsshd client connection after the SSH bootstrap has
// printed ServerInfo.
type Config struct {
	// Address is "host:port" for the remote tsshd listener.
	Address string
	// ServerInfo is the parsed JSON metadata printed by tsshd at bootstrap.
	ServerInfo *ServerInfo
	// DialTCP optionally dials the underlying TCP stream when tsshd runs with
	// --tcp (for example, through Motty's outbound proxy). Nil dials directly.
	DialTCP func(ctx context.Context, network, addr string) (net.Conn, error)
	// ConnectTimeout bounds the initial handshake and stream openings.
	ConnectTimeout time.Duration
	// HeartbeatTimeout is how long without a confirmed heartbeat before the
	// client marks the link lost and renews the transport path.
	HeartbeatTimeout time.Duration
	// AliveTimeout is how long the server keeps the session alive without a
	// client before exiting on its own.
	AliveTimeout time.Duration
	// Notify is called when link liveness changes or the client closes.
	Notify func()
}

// Client is one multiplexed tsshd QUIC connection. It supports interactive PTY
// shells, non-interactive commands, subsystems (such as SFTP), TCP forwarding,
// and seamless roaming across network changes.
type Client struct {
	cfg          Config
	protoVersion int
	compression  string

	connectTimeout time.Duration
	intervalTime   time.Duration

	proxy     *clientProxy
	transport *quic.Transport
	quicConn  *quic.Conn
	quicDone  chan struct{}

	busMu     sync.Mutex
	busStream tsshdStream
	busClosed chan struct{}

	sessionID atomic.Uint64
	sessMu    sync.Mutex
	sessions  map[uint64]*Session

	activeHealth *timeoutTracker
	activeAckCh  chan int64
	lastRTT      atomic.Int64
	reconnectMu  sync.Mutex

	closed atomic.Bool
	quited atomic.Bool
	done   chan struct{}
	errMu  sync.Mutex
	endErr error
}

// Dial connects to a running tsshd daemon using the credentials from cfg.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.ServerInfo == nil {
		return nil, errors.New("tsshd: missing server info")
	}
	if cfg.ServerInfo.Mode == "" {
		return nil, errors.New("tsshd: server version is too old; please upgrade tsshd")
	}
	if cfg.ServerInfo.Mode != modeQUIC {
		return nil, fmt.Errorf("tsshd: unsupported mode %q (expected QUIC)", cfg.ServerInfo.Mode)
	}
	if cfg.ServerInfo.ProtoVer == 0 {
		ver, err := parseVersion(cfg.ServerInfo.ServerVer)
		if err != nil {
			return nil, err
		}
		if ver.lessThan(version{0, 1, 6}) {
			return nil, errors.New("tsshd: server version is too old; please upgrade tsshd")
		}
	}

	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = defaultConnectTimeout
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = defaultHeartbeatTimeout
	}
	if cfg.AliveTimeout <= 0 {
		cfg.AliveTimeout = defaultAliveTimeout
	}

	intervalTime := min(cfg.AliveTimeout/10, min(cfg.HeartbeatTimeout, defaultReconnectTimeout)/3)
	if intervalTime <= 0 {
		intervalTime = time.Second
	}

	protoVer := min(cfg.ServerInfo.ProtoVer, protocolVersion)
	proxy, err := newClientProxy(cfg, protoVer, cfg.HeartbeatTimeout)
	if err != nil {
		return nil, err
	}

	c := &Client{
		cfg:            cfg,
		protoVersion:   protoVer,
		compression:    selectCompression(protoVer),
		connectTimeout: cfg.ConnectTimeout,
		intervalTime:   intervalTime,
		proxy:          proxy,
		quicDone:       make(chan struct{}),
		busClosed:      make(chan struct{}),
		sessions:       make(map[uint64]*Session),
		activeHealth:   newTimeoutTracker(cfg.HeartbeatTimeout),
		activeAckCh:    make(chan int64, 1),
		done:           make(chan struct{}),
	}

	dialCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()

	cleanup := true
	defer func() {
		if cleanup {
			_ = c.Close()
		}
	}()

	if err := c.proxy.renewTransportPath(dialCtx); err != nil {
		return nil, err
	}
	if err := c.dialQUIC(dialCtx); err != nil {
		return nil, err
	}
	c.proxy.onResetPTO = func() {
		if c.quicConn != nil {
			c.quicConn.ResetPTO()
		}
	}

	c.activeHealth.addCallbacks(
		func() {
			c.notify()
			c.tryToReconnect()
		},
		func() {
			c.notify()
		},
	)

	if err := c.initBus(dialCtx); err != nil {
		return nil, err
	}

	cleanup = false
	return c, nil
}

func (c *Client) dialQUIC(ctx context.Context) error {
	serverCert, err := hex.DecodeString(c.cfg.ServerInfo.ServerCert)
	if err != nil {
		return fmt.Errorf("tsshd: decode server cert: %w", err)
	}
	clientCert, err := hex.DecodeString(c.cfg.ServerInfo.ClientCert)
	if err != nil {
		return fmt.Errorf("tsshd: decode client cert: %w", err)
	}
	clientKey, err := hex.DecodeString(c.cfg.ServerInfo.ClientKey)
	if err != nil {
		return fmt.Errorf("tsshd: decode client key: %w", err)
	}
	cert, err := tls.X509KeyPair(clientCert, clientKey)
	if err != nil {
		return fmt.Errorf("tsshd: load client key pair: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(serverCert) {
		return errors.New("tsshd: invalid server certificate")
	}
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   "tsshd",
	}

	qcfg := quicConfig
	if c.cfg.ServerInfo.MTU != 0 {
		qcfg.InitialPacketSize = c.cfg.ServerInfo.MTU
		qcfg.DisablePathMTUDiscovery = true
	} else {
		qcfg.InitialPacketSize = defaultMTU
	}

	transport := &quic.Transport{Conn: c.proxy}
	conn, err := transport.Dial(ctx, c.proxy.remoteAddr, tlsCfg, &qcfg)
	if err != nil {
		_ = c.proxy.Close()
		_ = transport.Close()
		close(c.quicDone)
		return fmt.Errorf("tsshd: quic dial %s: %w", c.cfg.Address, err)
	}
	c.transport = transport
	c.quicConn = conn
	go func() {
		<-conn.Context().Done()
		_ = c.proxy.Close()
		_ = transport.Close()
		close(c.quicDone)
	}()
	return nil
}

func (c *Client) initBus(ctx context.Context) error {
	c.busMu.Lock()
	defer c.busMu.Unlock()

	stream, err := c.newStream(ctx, "bus", func(s tsshdStream) error {
		msg := busMessage{
			ClientVer:        clientVersion,
			ProtoVer:         c.protoVersion,
			AliveTimeout:     c.cfg.AliveTimeout,
			IntervalTime:     c.intervalTime,
			HeartbeatTimeout: c.cfg.HeartbeatTimeout,
		}
		if err := sendMessage(s, &msg); err != nil {
			return fmt.Errorf("tsshd: send bus init: %w", err)
		}
		var resp busResponse
		if err := recvResponse(s, &resp); err != nil {
			return fmt.Errorf("tsshd: bus init failed: %w", err)
		}
		c.sessionID.Store(resp.NextSessionID)
		return nil
	})
	if err != nil {
		return err
	}
	c.busStream = stream
	go c.handleBusEvents()
	go c.keepAliveLoop()
	return nil
}

func (c *Client) newStream(ctx context.Context, cmd string, initFn func(tsshdStream) error) (tsshdStream, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.connectTimeout)
		defer cancel()
		deadline, _ = ctx.Deadline()
	}

	raw, err := c.quicConn.OpenStreamSync(ctx)
	if err != nil {
		return nil, fmt.Errorf("tsshd: open stream %q: %w", cmd, err)
	}
	s := &quicStream{Stream: raw, conn: c.quicConn}
	cleanup := true
	defer func() {
		if cleanup {
			_ = s.Close()
		}
	}()

	if err := s.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err := sendCommand(s, cmd); err != nil {
		return nil, fmt.Errorf("tsshd: send stream command %q: %w", cmd, err)
	}
	if err := recvError(s); err != nil {
		return nil, fmt.Errorf("tsshd: stream %q rejected: %w", cmd, err)
	}
	if initFn != nil {
		if err := initFn(s); err != nil {
			return nil, err
		}
	}
	if err := s.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	cleanup = false
	return s, nil
}

func (c *Client) sendBusCommand(cmd string) error {
	c.busMu.Lock()
	defer c.busMu.Unlock()
	if c.busStream == nil {
		return ErrClosed
	}
	return sendCommand(c.busStream, cmd)
}

func (c *Client) sendBusMessage(cmd string, msg any) error {
	c.busMu.Lock()
	defer c.busMu.Unlock()
	if c.busStream == nil {
		return ErrClosed
	}
	return sendCommandAndMessage(c.busStream, cmd, msg)
}

func (c *Client) handleBusEvents() {
	defer func() {
		close(c.busClosed)
		if !c.closed.Load() {
			c.finish(errors.New("tsshd: control stream closed"))
		}
	}()

	for {
		cmd, err := recvCommand(c.busStream)
		if err != nil {
			return
		}
		switch cmd {
		case "quit":
			var msg quitMessage
			if err := recvMessage(c.busStream, &msg); err != nil {
				return
			}
			c.quited.Store(true)
			var quitErr error
			if msg.Msg != "" {
				quitErr = errors.New(msg.Msg)
			}
			c.finish(quitErr)
			return
		case "exit":
			var msg exitMessage
			if err := recvMessage(c.busStream, &msg); err != nil {
				return
			}
			c.sessMu.Lock()
			sess, ok := c.sessions[msg.ID]
			if ok {
				delete(c.sessions, msg.ID)
			}
			c.sessMu.Unlock()
			if ok {
				sess.markExited(msg.ExitCode)
			}
		case "alive":
			var msg aliveMessage
			if err := recvMessage(c.busStream, &msg); err != nil {
				return
			}
			select {
			case c.activeAckCh <- msg.Time:
			default:
				select {
				case <-c.activeAckCh:
				default:
				}
				c.activeAckCh <- msg.Time
			}
		case "debug":
			var msg debugMessage
			if err := recvMessage(c.busStream, &msg); err != nil {
				return
			}
		case "error":
			var msg errorMessage
			if err := recvMessage(c.busStream, &msg); err != nil {
				return
			}
		case "discard":
			var msg discardMessage
			if err := recvMessage(c.busStream, &msg); err != nil {
				return
			}
			if len(msg.DiscardMarker) > 0 {
				marker := append([]byte(nil), msg.DiscardMarker...)
				c.sessMu.Lock()
				for _, sess := range c.sessions {
					sess.inputMarker.Store(&marker)
				}
				c.sessMu.Unlock()
			}
		default:
			if err := recvMessage(c.busStream, nil); err != nil {
				return
			}
		}
	}
}

func (c *Client) keepAliveLoop() {
	timer := time.NewTimer(c.intervalTime)
	defer timer.Stop()

	for {
		select {
		case <-c.done:
			return
		case <-timer.C:
		}

		sentAt := time.Now().UnixMilli()
		if err := c.sendBusMessage("alive", aliveMessage{Time: sentAt}); err != nil {
			if c.closed.Load() {
				return
			}
		}

		select {
		case ackTime := <-c.activeAckCh:
			rttMs := time.Now().UnixMilli() - ackTime
			if rttMs < 0 {
				rttMs = 0
			}
			c.lastRTT.Store(rttMs)
			c.activeHealth.touch(time.UnixMilli(ackTime))
		case <-c.done:
			return
		}

		timer.Reset(c.intervalTime)
	}
}

func (c *Client) tryToReconnect() {
	c.reconnectMu.Lock()
	defer c.reconnectMu.Unlock()

	waitStep := min(c.intervalTime, time.Second)
	if waitStep <= 0 {
		waitStep = 200 * time.Millisecond
	}

	for !c.proxy.serverHealth.isTimeout() {
		if !c.activeHealth.isTimeout() || c.closed.Load() {
			return
		}
		timer := time.NewTimer(waitStep)
		select {
		case <-timer.C:
		case <-c.done:
			timer.Stop()
			return
		}
	}

	for c.activeHealth.isTimeout() && !c.closed.Load() {
		ctx, cancel := context.WithTimeout(context.Background(), c.connectTimeout)
		stop := context.AfterFunc(ctx, func() {})
		doneCancel := make(chan struct{})
		go func() {
			select {
			case <-c.done:
				cancel()
			case <-doneCancel:
			}
		}()
		err := c.proxy.renewTransportPath(ctx)
		close(doneCancel)
		stop()
		cancel()

		if err != nil {
			if c.closed.Load() {
				return
			}
			backoff := min(c.intervalTime, 5*time.Second)
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-c.done:
				timer.Stop()
				return
			}
			continue
		}

		for !c.closed.Load() {
			timer := time.NewTimer(waitStep)
			select {
			case <-timer.C:
			case <-c.done:
				timer.Stop()
				return
			}
			if !c.activeHealth.isTimeout() {
				return
			}
			if c.proxy.serverHealth.isTimeout() {
				break
			}
		}
	}
}

func (c *Client) notify() {
	if c.cfg.Notify != nil {
		c.cfg.Notify()
	}
}

// RTT returns the most recently measured heartbeat round-trip time.
func (c *Client) RTT() time.Duration {
	return time.Duration(c.lastRTT.Load()) * time.Millisecond
}

// Lost reports whether the tsshd heartbeat has timed out and the client is
// currently trying to reconnect.
func (c *Client) Lost() bool {
	return c.activeHealth.isTimeout()
}

// LastActive returns the time of the most recent confirmed two-way heartbeat.
func (c *Client) LastActive() time.Time {
	return c.activeHealth.lastAliveTime()
}

// Done is closed once the client has shut down.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err returns the terminal error that ended the client, if any.
func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.endErr
}

// Close asks the remote tsshd server to exit cleanly and releases all local
// sockets and goroutines.
func (c *Client) Close() error {
	c.finish(nil)
	return nil
}

func (c *Client) finish(err error) {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.errMu.Lock()
	c.endErr = err
	c.errMu.Unlock()

	close(c.done)

	c.busMu.Lock()
	bus := c.busStream
	c.busMu.Unlock()
	if bus != nil && !c.quited.Load() {
		_ = c.sendBusCommand("close")
		_ = bus.CloseWrite()
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-c.busClosed:
		case <-timer.C:
		}
		timer.Stop()
		_ = bus.Close()
	}

	if c.quicConn != nil {
		_ = c.quicConn.CloseWithError(0, "")
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-c.quicDone:
		case <-timer.C:
		}
		timer.Stop()
	}

	if c.proxy != nil {
		_ = c.proxy.Close()
	}
	if c.activeHealth != nil {
		c.activeHealth.close()
	}

	c.sessMu.Lock()
	sessions := make([]*Session, 0, len(c.sessions))
	for id, sess := range c.sessions {
		sessions = append(sessions, sess)
		delete(c.sessions, id)
	}
	c.sessMu.Unlock()
	for _, sess := range sessions {
		sess.abort()
	}

	c.notify()
}

// OpenSession opens a new session stream on the tsshd server.
func (c *Client) OpenSession(ctx context.Context) (*Session, error) {
	stream, err := c.newStream(ctx, "session", nil)
	if err != nil {
		return nil, err
	}
	id := c.sessionID.Add(1) - 1
	s := &Session{
		id:       id,
		client:   c,
		stream:   stream,
		envs:     make(map[string]string),
		exitCode: -1,
		exitedCh: make(chan struct{}),
	}
	c.sessMu.Lock()
	if c.closed.Load() {
		c.sessMu.Unlock()
		_ = stream.Close()
		return nil, ErrClosed
	}
	c.sessions[id] = s
	c.sessMu.Unlock()
	return s, nil
}

// DialContext opens a TCP connection from the remote tsshd server to addr.
func (c *Client) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	var (
		timeout time.Duration
		resp    dialResponse
	)
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 {
			timeout = d
		}
	}
	stream, err := c.newStream(ctx, "dial", func(s tsshdStream) error {
		if err := sendMessage(s, &dialMessage{Net: network, Addr: addr, Timeout: timeout}); err != nil {
			return fmt.Errorf("tsshd: send dial message: %w", err)
		}
		return recvResponse(s, &resp)
	})
	if err != nil {
		return nil, err
	}
	return &forwardedConn{tsshdStream: stream, rAddr: resp.RemoteAddr, client: c}, nil
}

// Listen asks the remote tsshd server to listen on network/addr for remote
// port forwarding.
func (c *Client) Listen(network, addr string) (net.Listener, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectTimeout)
	defer cancel()
	stream, err := c.newStream(ctx, "listen", func(s tsshdStream) error {
		if err := sendMessage(s, &listenMessage{Net: network, Addr: addr}); err != nil {
			return fmt.Errorf("tsshd: send listen message: %w", err)
		}
		return recvError(s)
	})
	if err != nil {
		return nil, err
	}
	return &forwardedListener{client: c, stream: stream, addr: &listenAddr{network: network, addr: addr}}, nil
}

type listenAddr struct {
	network, addr string
}

func (a *listenAddr) Network() string { return a.network }
func (a *listenAddr) String() string  { return a.addr }

type forwardedListener struct {
	client *Client
	stream tsshdStream
	addr   net.Addr
	closed atomic.Bool
}

func (l *forwardedListener) Accept() (net.Conn, error) {
	var msg acceptMessage
	if err := recvMessage(l.stream, &msg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), l.client.connectTimeout)
	defer cancel()
	stream, err := l.client.newStream(ctx, "accept", func(s tsshdStream) error {
		if err := sendMessage(s, &msg); err != nil {
			return err
		}
		return recvError(s)
	})
	if err != nil {
		return nil, err
	}
	return &forwardedConn{tsshdStream: stream, client: l.client}, nil
}

func (l *forwardedListener) Close() error {
	if !l.closed.CompareAndSwap(false, true) {
		return nil
	}
	return l.stream.Close()
}

func (l *forwardedListener) Addr() net.Addr { return l.addr }

type forwardedConn struct {
	tsshdStream
	rAddr  *net.TCPAddr
	client *Client
	closed atomic.Bool
}

func (fc *forwardedConn) Write(p []byte) (int, error) {
	if fc.client.proxy.serverHealth.isTimeout() {
		if err := fc.client.proxy.serverHealth.waitReconnect(context.Background()); err != nil {
			return 0, err
		}
	}
	return fc.tsshdStream.Write(p)
}

func (fc *forwardedConn) Close() error {
	if !fc.closed.CompareAndSwap(false, true) {
		return nil
	}
	return fc.tsshdStream.Close()
}

func (fc *forwardedConn) RemoteAddr() net.Addr {
	if fc.rAddr != nil {
		return fc.rAddr
	}
	return fc.tsshdStream.RemoteAddr()
}

// Session is one remote shell, command or subsystem running on a tsshd Client.
type Session struct {
	id     uint64
	client *Client
	stream tsshdStream

	pty    bool
	rows   int
	cols   int
	envs   map[string]string
	stderr tsshdStream

	started     bool
	closed      atomic.Bool
	exitedOnce  sync.Once
	exitedCh    chan struct{}
	exitCode    int
	aborted     atomic.Bool
	inputMarker atomic.Pointer[[]byte]

	stdinR  *io.PipeReader
	stdoutW *io.PipeWriter
	stderrW *io.PipeWriter
	ioWG    sync.WaitGroup
}

// Setenv adds an environment variable sent when the session starts.
func (s *Session) Setenv(name, value string) {
	s.envs[name] = value
}

// RequestPty requests a pseudo-terminal of rows x cols with the given TERM.
func (s *Session) RequestPty(term string, rows, cols int) {
	s.pty = true
	if term != "" {
		s.envs["TERM"] = term
	}
	s.rows = rows
	s.cols = cols
}

// StdinPipe returns a writer connected to the remote session's stdin.
func (s *Session) StdinPipe() (io.WriteCloser, error) {
	if s.stdinR != nil {
		return nil, errors.New("tsshd: stdin already configured")
	}
	r, w := io.Pipe()
	s.stdinR = r
	return w, nil
}

// StdoutPipe returns a reader connected to the remote session's stdout.
func (s *Session) StdoutPipe() (io.Reader, error) {
	if s.stdoutW != nil {
		return nil, errors.New("tsshd: stdout already configured")
	}
	r, w := io.Pipe()
	s.stdoutW = w
	return r, nil
}

// StderrPipe opens a dedicated stderr stream for non-PTY commands.
func (s *Session) StderrPipe() (io.Reader, error) {
	if s.stderrW != nil {
		return nil, errors.New("tsshd: stderr already configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.client.connectTimeout)
	defer cancel()
	stream, err := s.client.newStream(ctx, "stderr", func(st tsshdStream) error {
		if err := sendMessage(st, stderrMessage{ID: s.id}); err != nil {
			return err
		}
		return recvError(st)
	})
	if err != nil {
		return nil, err
	}
	decompressed, err := decompressOutput(s.client.compression, stream)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	s.stderr = decompressed
	r, w := io.Pipe()
	s.stderrW = w
	s.ioWG.Add(1)
	go func() {
		defer s.ioWG.Done()
		defer func() { _ = w.Close() }()
		_, _ = io.Copy(w, decompressed)
	}()
	return r, nil
}

// Shell starts the user's login shell on the remote host.
func (s *Session) Shell() error {
	return s.start(&startMessage{
		ID:    s.id,
		Pty:   s.pty,
		Shell: true,
		Cols:  s.cols,
		Rows:  s.rows,
		Envs:  s.envs,
	})
}

// Start starts cmd on the remote host.
func (s *Session) Start(cmd string) error {
	if strings.TrimSpace(cmd) == "" {
		return errors.New("tsshd: empty command")
	}
	msg := &startMessage{
		ID:    s.id,
		Pty:   s.pty,
		Shell: false,
		Cols:  s.cols,
		Rows:  s.rows,
		Envs:  s.envs,
	}
	if s.client.protoVersion >= protocolStartCommand {
		msg.Command = cmd
	} else {
		args, err := splitCommand(cmd)
		if err != nil || len(args) == 0 {
			return fmt.Errorf("tsshd: invalid command %q", cmd)
		}
		msg.Name, msg.Args = args[0], args[1:]
	}
	return s.start(msg)
}

// RequestSubsystem starts an SSH subsystem such as "sftp".
func (s *Session) RequestSubsystem(name string) error {
	return s.start(&startMessage{
		ID:   s.id,
		Pty:  s.pty,
		Subs: name,
		Cols: s.cols,
		Rows: s.rows,
		Envs: s.envs,
	})
}

func (s *Session) start(msg *startMessage) error {
	if s.started {
		return errors.New("tsshd: session already started")
	}
	s.started = true
	msg.Compression = s.client.compression

	if err := sendMessage(s.stream, msg); err != nil {
		s.cleanupOnStartError()
		return fmt.Errorf("tsshd: send start message: %w", err)
	}
	if err := recvError(s.stream); err != nil {
		s.cleanupOnStartError()
		return err
	}
	decompressed, err := decompressOutput(msg.Compression, s.stream)
	if err != nil {
		s.cleanupOnStartError()
		return err
	}
	s.stream = decompressed

	if s.stdinR != nil {
		go s.pumpStdin()
	}
	if s.stdoutW != nil {
		s.ioWG.Add(1)
		go func() {
			defer s.ioWG.Done()
			defer func() { _ = s.stdoutW.Close() }()
			_, _ = io.Copy(s.stdoutW, s.stream)
		}()
	}
	return nil
}

func (s *Session) cleanupOnStartError() {
	s.client.sessMu.Lock()
	delete(s.client.sessions, s.id)
	s.client.sessMu.Unlock()
	_ = s.stream.Close()
	if s.stderr != nil {
		_ = s.stderr.Close()
	}
	s.abort()
}

func (s *Session) pumpStdin() {
	defer func() {
		_ = s.stdinR.Close()
		_ = s.stream.CloseWrite()
	}()
	buf := make([]byte, 32*1024)
	for {
		n, err := s.stdinR.Read(buf)
		if n > 0 {
			if marker := s.inputMarker.Swap(nil); marker != nil {
				if writeErr := writeAll(s.stream, *marker); writeErr != nil {
					return
				}
			}
			if writeErr := writeAll(s.stream, buf[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// WindowChange notifies the remote PTY of its new rows and cols.
func (s *Session) WindowChange(rows, cols int) error {
	s.rows, s.cols = rows, cols
	return s.client.sendBusMessage("resize", resizeMessage{
		ID:   s.id,
		Cols: cols,
		Rows: rows,
	})
}

func (s *Session) markExited(code int) {
	s.exitedOnce.Do(func() {
		s.exitCode = code
		close(s.exitedCh)
	})
}

func (s *Session) abort() {
	s.aborted.Store(true)
	s.exitedOnce.Do(func() {
		close(s.exitedCh)
	})
	_ = s.stream.Close()
	if s.stderr != nil {
		_ = s.stderr.Close()
	}
	if s.stdinR != nil {
		_ = s.stdinR.Close()
	}
}

// Wait blocks until the remote session exits and all stdout/stderr pipes have
// finished draining.
func (s *Session) Wait() error {
	<-s.exitedCh
	s.ioWG.Wait()
	if s.aborted.Load() {
		if err := s.client.Err(); err != nil {
			return err
		}
		return ErrClosed
	}
	return nil
}

// ExitCode returns the process exit status reported by tsshd, or -1 if none.
func (s *Session) ExitCode() int {
	return s.exitCode
}

// Close requests the remote session to exit and closes its QUIC stream.
func (s *Session) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	select {
	case <-s.exitedCh:
		_ = s.stream.Close()
		if s.stderr != nil {
			_ = s.stderr.Close()
		}
		return nil
	default:
	}

	_ = s.client.sendBusMessage("exit", exitMessage{ID: s.id})
	timer := time.NewTimer(300 * time.Millisecond)
	select {
	case <-s.exitedCh:
	case <-timer.C:
	}
	timer.Stop()
	s.abort()
	return nil
}

// splitCommand splits a command line for protocol versions < 4.
func splitCommand(cmd string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inSingle, inDouble, escaped, hasToken := false, false, false, false
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasToken = true
			continue
		}
		switch {
		case inSingle:
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
		case inDouble:
			if ch == '"' {
				inDouble = false
			} else if ch == '\\' && i+1 < len(cmd) {
				escaped = true
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\\':
			escaped = true
			hasToken = true
		case ch == '\'':
			inSingle = true
			hasToken = true
		case ch == '"':
			inDouble = true
			hasToken = true
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r':
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteByte(ch)
			hasToken = true
		}
	}
	if inSingle || inDouble || escaped {
		return nil, errors.New("unterminated quote or escape")
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args, nil
}
