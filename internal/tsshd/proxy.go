//go:build !js

package tsshd

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	crypto_rand "crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

type packetTransport interface {
	Read(buf []byte) (int, error)
	Write(buf []byte) error
	WriteWithContext(ctx context.Context, buf []byte) error
	Close() error
}

type udpPacketTransport struct {
	conn *net.UDPConn
}

func (u *udpPacketTransport) Read(buf []byte) (int, error) { return u.conn.Read(buf) }
func (u *udpPacketTransport) Write(buf []byte) error {
	_, err := u.conn.Write(buf)
	return err
}
func (u *udpPacketTransport) WriteWithContext(ctx context.Context, buf []byte) error {
	if deadline, ok := ctx.Deadline(); ok {
		_ = u.conn.SetWriteDeadline(deadline)
		defer func() { _ = u.conn.SetWriteDeadline(time.Time{}) }()
	}
	_, err := u.conn.Write(buf)
	return err
}
func (u *udpPacketTransport) Close() error { return u.conn.Close() }

type tcpPacketTransport struct {
	conn net.Conn
	wmu  sync.Mutex
}

func (t *tcpPacketTransport) Read(buf []byte) (int, error) {
	var header [2]byte
	if _, err := io.ReadFull(t.conn, header[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(header[:]))
	if n > len(buf) {
		return 0, fmt.Errorf("tsshd: framed packet too large (%d > %d)", n, len(buf))
	}
	if _, err := io.ReadFull(t.conn, buf[:n]); err != nil {
		return 0, err
	}
	return n, nil
}

func (t *tcpPacketTransport) Write(buf []byte) error {
	if len(buf) > 0xffff {
		return fmt.Errorf("tsshd: framed packet too large (%d)", len(buf))
	}
	frame := make([]byte, 2+len(buf))
	binary.BigEndian.PutUint16(frame[:2], uint16(len(buf)))
	copy(frame[2:], buf)
	t.wmu.Lock()
	defer t.wmu.Unlock()
	return writeAll(t.conn, frame)
}

func (t *tcpPacketTransport) WriteWithContext(ctx context.Context, buf []byte) error {
	if deadline, ok := ctx.Deadline(); ok {
		_ = t.conn.SetWriteDeadline(deadline)
		defer func() { _ = t.conn.SetWriteDeadline(time.Time{}) }()
	}
	return t.Write(buf)
}

func (t *tcpPacketTransport) Close() error { return t.conn.Close() }

type transportHolder struct {
	packetTransport
}

// timeoutTracker tracks whether confirmed activity has gone quiet longer than
// heartbeatTimeout without a background polling ticker.
type timeoutTracker struct {
	mu          sync.Mutex
	timeout     time.Duration
	closed      bool
	timedOut    bool
	lastAlive   time.Time
	timer       *time.Timer
	reconnected chan struct{}
	closedCh    chan struct{}
	onTimeout   []func()
	onReconnect []func()
}

func newTimeoutTracker(timeout time.Duration) *timeoutTracker {
	now := time.Now()
	tt := &timeoutTracker{
		timeout:   timeout,
		lastAlive: now,
		closedCh:  make(chan struct{}),
	}
	if timeout > 0 {
		tt.timer = time.AfterFunc(timeout, tt.check)
	}
	return tt
}

func (tt *timeoutTracker) check() {
	tt.mu.Lock()
	if tt.closed || tt.timeout <= 0 {
		tt.mu.Unlock()
		return
	}
	elapsed := time.Since(tt.lastAlive)
	if elapsed < tt.timeout {
		tt.timer.Reset(tt.timeout - elapsed)
		tt.mu.Unlock()
		return
	}
	if tt.timedOut {
		tt.mu.Unlock()
		return
	}
	tt.timedOut = true
	tt.reconnected = make(chan struct{})
	cbs := append([]func(){}, tt.onTimeout...)
	tt.mu.Unlock()
	for _, cb := range cbs {
		go cb()
	}
}

func (tt *timeoutTracker) touch(at time.Time) {
	tt.mu.Lock()
	if tt.closed {
		tt.mu.Unlock()
		return
	}
	if at.After(tt.lastAlive) {
		tt.lastAlive = at
	}
	var cbs []func()
	if tt.timedOut {
		tt.timedOut = false
		if tt.reconnected != nil {
			close(tt.reconnected)
			tt.reconnected = nil
		}
		cbs = append([]func(){}, tt.onReconnect...)
	}
	if tt.timer != nil && tt.timeout > 0 {
		tt.timer.Reset(tt.timeout)
	}
	tt.mu.Unlock()
	for _, cb := range cbs {
		go cb()
	}
}

func (tt *timeoutTracker) touchNow() { tt.touch(time.Now()) }

func (tt *timeoutTracker) isTimeout() bool {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	return tt.timedOut
}

func (tt *timeoutTracker) lastAliveTime() time.Time {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	return tt.lastAlive
}

func (tt *timeoutTracker) waitReconnect(ctx context.Context) error {
	tt.mu.Lock()
	if !tt.timedOut {
		tt.mu.Unlock()
		return nil
	}
	ch := tt.reconnected
	tt.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-tt.closedCh:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (tt *timeoutTracker) addCallbacks(onTimeout, onReconnect func()) {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	if onTimeout != nil {
		tt.onTimeout = append(tt.onTimeout, onTimeout)
	}
	if onReconnect != nil {
		tt.onReconnect = append(tt.onReconnect, onReconnect)
	}
}

func (tt *timeoutTracker) close() {
	tt.mu.Lock()
	if tt.closed {
		tt.mu.Unlock()
		return
	}
	tt.closed = true
	if tt.timer != nil {
		tt.timer.Stop()
	}
	close(tt.closedCh)
	tt.mu.Unlock()
}

type proxyServerAddr struct {
	addr string
}

func (a *proxyServerAddr) Network() string { return "udp" }
func (a *proxyServerAddr) String() string  { return a.addr }

// clientProxy implements net.PacketConn over the tsshd authenticated UDP/TCP
// proxy framing layer, allowing the underlying socket to be seamlessly renewed
// without disrupting the QUIC connection above it.
type clientProxy struct {
	protoVersion int
	proxyMode    string
	networks     []string
	serverAddr   string
	remoteAddr   net.Addr
	dialTCP      func(ctx context.Context, network, addr string) (net.Conn, error)

	aead        cipher.AEAD
	clientID    uint64
	serverID    uint64
	clientNonce []byte

	renewSem     chan struct{}
	serialNumber atomic.Uint64

	readMu       sync.Mutex
	backend      atomic.Pointer[transportHolder]
	backendMu    sync.Mutex
	backendCond  *sync.Cond
	serverHealth *timeoutTracker
	closed       atomic.Bool

	onResetPTO func()
}

func newClientProxy(cfg Config, protoVer int, heartbeatTimeout time.Duration) (*clientProxy, error) {
	proxyKey, err := hex.DecodeString(cfg.ServerInfo.ProxyKey)
	if err != nil {
		return nil, fmt.Errorf("tsshd: decode proxy key: %w", err)
	}
	block, err := aes.NewCipher(proxyKey)
	if err != nil {
		return nil, fmt.Errorf("tsshd: init proxy cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("tsshd: init proxy gcm: %w", err)
	}

	clientID := cfg.ServerInfo.ClientID
	if clientID == 0 {
		clientID, err = randomProxyID(cfg.ServerInfo.ServerID)
		if err != nil {
			return nil, fmt.Errorf("tsshd: generate client id: %w", err)
		}
	} else if clientID == cfg.ServerInfo.ServerID {
		return nil, errors.New("tsshd: client ID must differ from server ID")
	}

	nonce := make([]byte, clientNonceSize)
	if _, err := crypto_rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("tsshd: generate client nonce: %w", err)
	}

	p := &clientProxy{
		protoVersion: protoVer,
		proxyMode:    cfg.ServerInfo.ProxyMode,
		networks:     proxyNetworks(cfg.Address, cfg.ServerInfo.ProxyMode),
		serverAddr:   cfg.Address,
		remoteAddr:   &proxyServerAddr{addr: cfg.Address},
		dialTCP:      cfg.DialTCP,
		aead:         aead,
		clientID:     clientID,
		serverID:     cfg.ServerInfo.ServerID,
		clientNonce:  nonce,
		renewSem:     make(chan struct{}, 1),
		serverHealth: newTimeoutTracker(heartbeatTimeout),
	}
	p.backendCond = sync.NewCond(&p.backendMu)
	return p, nil
}

func proxyNetworks(addr, proxyMode string) []string {
	base := "udp"
	if proxyMode == proxyModeTCP {
		base = "tcp"
	}
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		if ap.Addr().Unmap().Is4() {
			return []string{base + "4"}
		}
		return []string{base + "6"}
	}
	return []string{base + "4", base + "6"}
}

func randomProxyID(exclude uint64) (uint64, error) {
	var buf [8]byte
	for {
		if _, err := crypto_rand.Read(buf[:]); err != nil {
			return 0, err
		}
		id := binary.BigEndian.Uint64(buf[:])
		if id != 0 && id != exclude {
			return id, nil
		}
	}
}

func (p *clientProxy) clearBackend(old *transportHolder) {
	if old != nil {
		if !p.backend.CompareAndSwap(old, nil) {
			old = nil
		}
	} else {
		old = p.backend.Swap(nil)
	}
	if old != nil {
		_ = old.Close()
	}
}

func (p *clientProxy) renewTransportPath(ctx context.Context) error {
	select {
	case p.renewSem <- struct{}{}:
		defer func() { <-p.renewSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if p.closed.Load() {
		return ErrClosed
	}

	p.serialNumber.Add(1)
	p.clearBackend(nil)

	var (
		holder *transportHolder
		err    error
	)
	if p.proxyMode == proxyModeTCP {
		networks := p.networks
		if p.dialTCP != nil {
			networks = []string{"tcp"}
		}
		holder, err = p.racePath(ctx, networks, p.dialStream, p.authTCP)
	} else {
		holder, err = p.racePath(ctx, p.networks, p.dialPacket, p.authUDP)
	}
	if err != nil {
		return err
	}

	p.backendMu.Lock()
	if p.closed.Load() {
		p.backendMu.Unlock()
		_ = holder.Close()
		return ErrClosed
	}
	p.backend.Store(holder)
	p.backendCond.Broadcast()
	p.backendMu.Unlock()

	if p.onResetPTO != nil {
		p.onResetPTO()
	}

	// If the server path had timed out, send dummy UDP packets to wake the
	// server's NAT return path and wait until real QUIC traffic arrives.
	if p.serverHealth.isTimeout() {
		waitTimeout := p.serverHealth.timeout
		if waitTimeout <= 0 {
			waitTimeout = 3 * time.Second
		}
		subCtx, cancel := context.WithTimeout(ctx, waitTimeout)
		defer cancel()
		if p.proxyMode != proxyModeTCP {
			go func() {
				timer := time.NewTimer(100 * time.Millisecond)
				defer timer.Stop()
				buf := make([]byte, safeToDropPacketLen)
				for {
					select {
					case <-timer.C:
						_, _ = crypto_rand.Read(buf)
						if err := holder.WriteWithContext(subCtx, buf); err != nil && subCtx.Err() != nil {
							return
						}
						timer.Reset(100 * time.Millisecond)
					case <-subCtx.Done():
						return
					}
				}
			}()
		}
		if err := p.serverHealth.waitReconnect(subCtx); err != nil {
			p.clearBackend(holder)
			return fmt.Errorf("tsshd: wait for server response: %w", err)
		}
	}

	return nil
}

func (p *clientProxy) dialStream(ctx context.Context, network string) (*transportHolder, error) {
	var (
		conn net.Conn
		err  error
	)
	if p.dialTCP != nil {
		conn, err = p.dialTCP(ctx, network, p.serverAddr)
	} else {
		var dialer net.Dialer
		conn, err = dialer.DialContext(ctx, network, p.serverAddr)
	}
	if err != nil {
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(proxyBufferSize)
		_ = tc.SetWriteBuffer(proxyBufferSize)
	}
	return &transportHolder{&tcpPacketTransport{conn: conn}}, nil
}

func (p *clientProxy) dialPacket(ctx context.Context, network string) (*transportHolder, error) {
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, network, p.serverAddr)
	if err != nil {
		return nil, err
	}
	udpConn, ok := raw.(*net.UDPConn)
	if !ok {
		_ = raw.Close()
		return nil, fmt.Errorf("tsshd: unexpected socket type %T", raw)
	}
	_ = udpConn.SetReadBuffer(proxyBufferSize)
	_ = udpConn.SetWriteBuffer(proxyBufferSize)
	return &transportHolder{&udpPacketTransport{conn: udpConn}}, nil
}

func (p *clientProxy) authTCP(ctx context.Context, holder *transportHolder) error {
	if err := p.sendAuthPacket(ctx, holder); err != nil {
		_ = holder.Close()
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = holder.Close() })
	buf := make([]byte, 256)
	n, err := holder.Read(buf)
	stopped := stop()
	if err != nil {
		_ = holder.Close()
		if !stopped && ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if !p.isAuthValid(buf[:n]) {
		_ = holder.Close()
		return errors.New("tsshd: proxy authentication failed")
	}
	return nil
}

func (p *clientProxy) authUDP(ctx context.Context, holder *transportHolder) error {
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { _ = holder.Close() })
	defer stop()

	go func() {
		buf := make([]byte, 0xffff)
		for ctx.Err() == nil {
			n, err := holder.Read(buf)
			if err != nil {
				done <- err
				return
			}
			if p.isAuthValid(buf[:n]) {
				done <- nil
				return
			}
		}
	}()

	if err := p.sendAuthPacket(ctx, holder); err != nil {
		_ = holder.Close()
		return err
	}

	retry := time.NewTimer(100 * time.Millisecond)
	defer retry.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				_ = holder.Close()
				return err
			}
			return nil
		case <-retry.C:
			if err := p.sendAuthPacket(ctx, holder); err != nil {
				_ = holder.Close()
				return err
			}
			retry.Reset(100 * time.Millisecond)
		case <-ctx.Done():
			_ = holder.Close()
			return ctx.Err()
		}
	}
}

func (p *clientProxy) racePath(
	parentCtx context.Context,
	networks []string,
	dial func(context.Context, string) (*transportHolder, error),
	auth func(context.Context, *transportHolder) error,
) (*transportHolder, error) {
	if len(networks) == 0 {
		return nil, errors.New("tsshd: no networks configured")
	}
	if err := parentCtx.Err(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	winnerCh := make(chan *transportHolder, 1)
	errCh := make(chan error, len(networks))
	var won atomic.Bool

	for _, network := range networks {
		go func(netName string) {
			holder, err := dial(ctx, netName)
			if err != nil {
				errCh <- fmt.Errorf("%s: %w", netName, err)
				return
			}
			if err := ctx.Err(); err != nil {
				_ = holder.Close()
				errCh <- fmt.Errorf("%s: %w", netName, err)
				return
			}
			if err := auth(ctx, holder); err != nil {
				errCh <- fmt.Errorf("%s: %w", netName, err)
				return
			}
			if !won.CompareAndSwap(false, true) {
				_ = holder.Close()
				return
			}
			winnerCh <- holder
		}(network)
	}

	var errs []error
	for len(errs) < len(networks) {
		select {
		case holder := <-winnerCh:
			cancel()
			return holder, nil
		case err := <-errCh:
			errs = append(errs, err)
		case <-parentCtx.Done():
			return nil, fmt.Errorf("tsshd: connect to %s: %w", p.serverAddr, parentCtx.Err())
		}
	}
	return nil, fmt.Errorf("tsshd: connect to %s: %w", p.serverAddr, errors.Join(errs...))
}

func (p *clientProxy) sendAuthPacket(ctx context.Context, transport packetTransport) error {
	data := make([]byte, 16, 20+clientNonceSize)
	binary.BigEndian.PutUint64(data[0:8], p.clientID)
	binary.BigEndian.PutUint64(data[8:16], p.serialNumber.Load())
	if p.protoVersion >= protocolSeparateKeys {
		data = binary.BigEndian.AppendUint32(data, uint32(p.protoVersion))
		data = append(data, p.clientNonce...)
	}
	nonce := make([]byte, p.aead.NonceSize())
	if _, err := crypto_rand.Read(nonce); err != nil {
		return err
	}
	sealed := p.aead.Seal(nonce, nonce, data, nil)
	return transport.WriteWithContext(ctx, sealed)
}

func (p *clientProxy) isAuthValid(packet []byte) bool {
	ns := p.aead.NonceSize()
	if len(packet) < ns {
		return false
	}
	plain, err := p.aead.Open(nil, packet[:ns], packet[ns:], nil)
	if err != nil {
		return false
	}
	if p.protoVersion >= protocolSeparateKeys {
		if len(plain) != 16+clientNonceSize || !bytes.Equal(plain[16:], p.clientNonce) {
			return false
		}
	} else if len(plain) != 16 {
		return false
	}
	serverID := binary.BigEndian.Uint64(plain[0:8])
	if serverID != p.serverID {
		return false
	}
	serial := binary.BigEndian.Uint64(plain[8:16])
	return serial == p.serialNumber.Load()
}

func (p *clientProxy) ReadFrom(buf []byte) (int, net.Addr, error) {
	p.readMu.Lock()
	defer p.readMu.Unlock()
	for {
		if p.closed.Load() {
			return 0, nil, io.EOF
		}
		if holder := p.backend.Load(); holder != nil {
			n, err := holder.Read(buf)
			if err != nil {
				p.clearBackend(holder)
				continue
			}
			p.serverHealth.touchNow()
			return n, p.remoteAddr, nil
		}
		p.backendMu.Lock()
		for p.backend.Load() == nil && !p.closed.Load() {
			p.backendCond.Wait()
		}
		p.backendMu.Unlock()
	}
}

func (p *clientProxy) WriteTo(buf []byte, _ net.Addr) (int, error) {
	if p.closed.Load() {
		return 0, io.EOF
	}
	if holder := p.backend.Load(); holder != nil {
		if err := holder.Write(buf); err != nil {
			p.clearBackend(holder)
		}
	}
	// Do not return transient transport write errors to QUIC; the proxy
	// renews the path while QUIC handles retransmission.
	return len(buf), nil
}

func (p *clientProxy) Close() error {
	if !p.closed.CompareAndSwap(false, true) {
		return nil
	}
	p.backendMu.Lock()
	p.backendCond.Broadcast()
	p.backendMu.Unlock()
	p.clearBackend(nil)
	p.serverHealth.close()
	return nil
}

func (p *clientProxy) LocalAddr() net.Addr              { return &net.UDPAddr{} }
func (p *clientProxy) SetDeadline(time.Time) error      { return nil }
func (p *clientProxy) SetReadDeadline(time.Time) error  { return nil }
func (p *clientProxy) SetWriteDeadline(time.Time) error { return nil }
func (p *clientProxy) SetReadBuffer(int) error          { return nil }
func (p *clientProxy) SetWriteBuffer(int) error         { return nil }
