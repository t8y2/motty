//go:build !js

package tsshd

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/trzsz/quic-go"
)

// fakeServer implements the tsshd QUIC wire protocol on loopback for testing.
type fakeServer struct {
	t         *testing.T
	info      *ServerInfo
	addr      string
	tcpMode   bool
	aead      cipher.AEAD
	serverID  uint64
	proxyPipe *fakeServerProxy
	listener  *quic.Listener

	mu          sync.Mutex
	busStream   tsshdStream
	resizes     []resizeMessage
	closedByBus bool
	dropUDP     atomic.Bool
	blockedAddr atomic.Pointer[string]
	authCount   atomic.Int32
	stderrPipes map[uint64]tsshdStream
	acceptCh    map[uint64]net.Conn
	nextAccept  atomic.Uint64

	done chan struct{}
	once sync.Once
}

func startFakeServer(t *testing.T, tcpMode bool) *fakeServer {
	t.Helper()
	serverCertPEM, serverKeyPEM := generateSelfSignedCert(t, "tsshd")
	clientCertPEM, clientKeyPEM := generateSelfSignedCert(t, "tsshd-client")

	proxyKey := make([]byte, 32)
	if _, err := rand.Read(proxyKey); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(proxyKey)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}

	serverID := uint64(0x1122334455667788)
	s := &fakeServer{
		t:           t,
		tcpMode:     tcpMode,
		aead:        aead,
		serverID:    serverID,
		stderrPipes: make(map[uint64]tsshdStream),
		acceptCh:    make(map[uint64]net.Conn),
		done:        make(chan struct{}),
	}

	var port int
	if tcpMode {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = ln.Addr().(*net.TCPAddr).Port
		s.addr = ln.Addr().String()
		s.proxyPipe = newFakeServerProxyTCP(s, ln)
	} else {
		pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = pc.LocalAddr().(*net.UDPAddr).Port
		s.addr = pc.LocalAddr().String()
		s.proxyPipe = newFakeServerProxyUDP(s, pc.(*net.UDPConn))
	}

	serverTLSCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	clientPool := x509.NewCertPool()
	clientPool.AppendCertsFromPEM(clientCertPEM)
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{serverTLSCert},
		ClientCAs:    clientPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}

	qln, err := quic.Listen(s.proxyPipe, tlsCfg, &quicConfig)
	if err != nil {
		t.Fatal(err)
	}
	s.listener = qln

	mode := ""
	if tcpMode {
		mode = proxyModeTCP
	}
	s.info = &ServerInfo{
		ServerVer:  clientVersion,
		ProtoVer:   protocolVersion,
		Port:       port,
		Mode:       modeQUIC,
		ServerCert: hex.EncodeToString(serverCertPEM),
		ClientCert: hex.EncodeToString(clientCertPEM),
		ClientKey:  hex.EncodeToString(clientKeyPEM),
		ProxyKey:   hex.EncodeToString(proxyKey),
		ServerID:   serverID,
		ProxyMode:  mode,
	}

	go s.serve()
	t.Cleanup(s.Close)
	return s
}

func (s *fakeServer) Close() {
	s.once.Do(func() {
		close(s.done)
		if s.listener != nil {
			_ = s.listener.Close()
		}
		if s.proxyPipe != nil {
			_ = s.proxyPipe.Close()
		}
	})
}

func (s *fakeServer) serve() {
	conn, err := s.listener.Accept(context.Background())
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseWithError(0, "") }()
	for {
		raw, err := conn.AcceptStream(context.Background())
		if err != nil {
			return
		}
		go s.handleStream(&quicStream{Stream: raw, conn: conn})
	}
}

func (s *fakeServer) handleStream(st tsshdStream) {
	cmd, err := recvCommand(st)
	if err != nil {
		return
	}
	_ = sendMessage(st, errorMessage{Msg: noErrorMsg})

	switch cmd {
	case "bus":
		s.handleBus(st)
	case "session":
		s.handleSession(st)
	case "stderr":
		var msg stderrMessage
		if err := recvMessage(st, &msg); err != nil {
			return
		}
		s.mu.Lock()
		s.stderrPipes[msg.ID] = st
		s.mu.Unlock()
		_ = sendMessage(st, errorMessage{Msg: noErrorMsg})
	case "dial":
		var msg dialMessage
		if err := recvMessage(st, &msg); err != nil {
			return
		}
		d := net.Dialer{Timeout: msg.Timeout}
		conn, err := d.Dial(msg.Net, msg.Addr)
		if err != nil {
			_ = sendMessage(st, errorMessage{Msg: err.Error()})
			return
		}
		defer conn.Close()
		resp := dialResponse{errorMessage: errorMessage{Msg: noErrorMsg}}
		if ta, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
			resp.RemoteAddr = ta
		}
		_ = sendMessage(st, &resp)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = io.Copy(conn, st); _ = conn.Close() }()
		go func() { defer wg.Done(); _, _ = io.Copy(st, conn); _ = st.CloseWrite() }()
		wg.Wait()
	case "listen":
		var msg listenMessage
		if err := recvMessage(st, &msg); err != nil {
			return
		}
		ln, err := net.Listen(msg.Net, msg.Addr)
		if err != nil {
			_ = sendMessage(st, errorMessage{Msg: err.Error()})
			return
		}
		defer ln.Close()
		_ = sendMessage(st, errorMessage{Msg: noErrorMsg})
		go func() {
			_, _ = io.Copy(io.Discard, st)
			_ = ln.Close()
		}()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			id := s.nextAccept.Add(1)
			s.mu.Lock()
			s.acceptCh[id] = c
			s.mu.Unlock()
			if err := sendMessage(st, acceptMessage{ID: id}); err != nil {
				_ = c.Close()
				return
			}
		}
	case "accept":
		var msg acceptMessage
		if err := recvMessage(st, &msg); err != nil {
			return
		}
		s.mu.Lock()
		c, ok := s.acceptCh[msg.ID]
		delete(s.acceptCh, msg.ID)
		s.mu.Unlock()
		if !ok {
			_ = sendMessage(st, errorMessage{Msg: "unknown accept id"})
			return
		}
		defer c.Close()
		_ = sendMessage(st, errorMessage{Msg: noErrorMsg})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = io.Copy(c, st); _ = c.Close() }()
		go func() { defer wg.Done(); _, _ = io.Copy(st, c); _ = st.CloseWrite() }()
		wg.Wait()
	}
}

func (s *fakeServer) handleBus(st tsshdStream) {
	var msg busMessage
	if err := recvMessage(st, &msg); err != nil {
		return
	}
	s.mu.Lock()
	s.busStream = st
	s.mu.Unlock()
	_ = sendMessage(st, &busResponse{
		errorMessage:  errorMessage{Msg: noErrorMsg},
		NextSessionID: 1,
	})

	for {
		cmd, err := recvCommand(st)
		if err != nil {
			return
		}
		switch cmd {
		case "alive":
			var alive aliveMessage
			if err := recvMessage(st, &alive); err != nil {
				return
			}
			s.sendBus("alive", alive)
		case "resize":
			var resize resizeMessage
			if err := recvMessage(st, &resize); err != nil {
				return
			}
			s.mu.Lock()
			s.resizes = append(s.resizes, resize)
			s.mu.Unlock()
		case "exit":
			var ex exitMessage
			if err := recvMessage(st, &ex); err != nil {
				return
			}
			s.sendBus("exit", exitMessage{ID: ex.ID, ExitCode: 0})
		case "close":
			s.mu.Lock()
			s.closedByBus = true
			s.mu.Unlock()
			_ = st.CloseWrite()
			return
		default:
			_ = recvMessage(st, nil)
		}
	}
}

func (s *fakeServer) sendBus(cmd string, msg any) {
	s.mu.Lock()
	bus := s.busStream
	s.mu.Unlock()
	if bus != nil {
		_ = sendCommandAndMessage(bus, cmd, msg)
	}
}

func (s *fakeServer) wrapOut(compression string, st tsshdStream) (io.WriteCloser, func()) {
	if compression != compressionZstd {
		return st, func() { _ = st.CloseWrite() }
	}
	enc, err := zstd.NewWriter(st, zstd.WithWindowSize(zstdCompressWindow), zstd.WithEncoderConcurrency(1))
	if err != nil {
		s.t.Errorf("zstd writer: %v", err)
		return st, func() { _ = st.CloseWrite() }
	}
	return &flushingZstd{enc: enc}, func() {
		_ = enc.Close()
		_ = st.CloseWrite()
	}
}

type flushingZstd struct {
	enc *zstd.Encoder
}

func (f *flushingZstd) Write(p []byte) (int, error) {
	n, err := f.enc.Write(p)
	if err != nil {
		return n, err
	}
	return n, f.enc.Flush()
}

func (f *flushingZstd) Close() error { return f.enc.Close() }

func (s *fakeServer) handleSession(st tsshdStream) {
	var msg startMessage
	if err := recvMessage(st, &msg); err != nil {
		return
	}
	if msg.Subs == "missing" {
		_ = sendMessage(st, errorMessage{Msg: "subsystem missing not found"})
		return
	}
	_ = sendMessage(st, errorMessage{Msg: noErrorMsg})

	out, finishOut := s.wrapOut(msg.Compression, st)

	switch {
	case msg.Shell:
		_, _ = fmt.Fprintf(out, "welcome TERM=%s %dx%d\n", msg.Envs["TERM"], msg.Cols, msg.Rows)
		buf := make([]byte, 4096)
		for {
			n, err := st.Read(buf)
			if n > 0 {
				line := string(buf[:n])
				_, _ = fmt.Fprintf(out, "echo:%s", line)
				if strings.Contains(line, "exit") {
					finishOut()
					s.sendBus("exit", exitMessage{ID: msg.ID, ExitCode: 0})
					return
				}
			}
			if err != nil {
				finishOut()
				s.sendBus("exit", exitMessage{ID: msg.ID, ExitCode: 0})
				return
			}
		}
	case msg.Subs != "":
		// Echo back subsystem name and any input until EOF.
		_, _ = fmt.Fprintf(out, "sub:%s:", msg.Subs)
		buf := make([]byte, 4096)
		for {
			n, err := st.Read(buf)
			if n > 0 {
				_, _ = out.Write(buf[:n])
			}
			if err != nil {
				break
			}
		}
		finishOut()
		s.sendBus("exit", exitMessage{ID: msg.ID, ExitCode: 0})
	default:
		s.mu.Lock()
		errSt := s.stderrPipes[msg.ID]
		delete(s.stderrPipes, msg.ID)
		s.mu.Unlock()
		exitCode := 0
		if strings.HasPrefix(msg.Command, "fail:") {
			exitCode = 7
			_, _ = fmt.Fprintf(out, "out:%s", msg.Command)
			if errSt != nil {
				errOut, finishErr := s.wrapOut(msg.Compression, errSt)
				_, _ = fmt.Fprintf(errOut, "err:%s", msg.Command)
				finishErr()
			}
		} else {
			_, _ = fmt.Fprintf(out, "cmd:%s", msg.Command)
			if errSt != nil {
				_, finishErr := s.wrapOut(msg.Compression, errSt)
				finishErr()
			}
		}
		finishOut()
		s.sendBus("exit", exitMessage{ID: msg.ID, ExitCode: exitCode})
	}
}

// fakeServerProxy bridges UDP or TCP proxy auth + packet delivery to quic.Listen.
type fakeServerProxy struct {
	server *fakeServer
	udp    *net.UDPConn
	tcpLn  net.Listener

	mu         sync.Mutex
	clientAddr net.Addr
	tcpConn    *tcpPacketTransport
	inCh       chan []byte
	closed     atomic.Bool
	closeCh    chan struct{}
}

func newFakeServerProxyUDP(s *fakeServer, conn *net.UDPConn) *fakeServerProxy {
	p := &fakeServerProxy{
		server:  s,
		udp:     conn,
		inCh:    make(chan []byte, 256),
		closeCh: make(chan struct{}),
	}
	go p.readUDP()
	return p
}

func newFakeServerProxyTCP(s *fakeServer, ln net.Listener) *fakeServerProxy {
	p := &fakeServerProxy{
		server:  s,
		tcpLn:   ln,
		inCh:    make(chan []byte, 256),
		closeCh: make(chan struct{}),
	}
	go p.acceptTCP()
	return p
}

func (p *fakeServerProxy) tryAuth(packet []byte) ([]byte, bool) {
	ns := p.server.aead.NonceSize()
	if len(packet) < ns {
		return nil, false
	}
	plain, err := p.server.aead.Open(nil, packet[:ns], packet[ns:], nil)
	if err != nil {
		return nil, false
	}
	if len(plain) != 16 && len(plain) != 20+clientNonceSize {
		return nil, false
	}
	serial := binary.BigEndian.Uint64(plain[8:16])
	resp := make([]byte, 16, 16+clientNonceSize)
	binary.BigEndian.PutUint64(resp[0:8], p.server.serverID)
	binary.BigEndian.PutUint64(resp[8:16], serial)
	if len(plain) == 20+clientNonceSize {
		resp = append(resp, plain[20:]...)
	}
	nonce := make([]byte, ns)
	_, _ = rand.Read(nonce)
	p.server.authCount.Add(1)
	return p.server.aead.Seal(nonce, nonce, resp, nil), true
}

func (p *fakeServerProxy) readUDP() {
	buf := make([]byte, 0xffff)
	for {
		n, addr, err := p.udp.ReadFrom(buf)
		if err != nil {
			return
		}
		if p.server.dropUDP.Load() {
			continue
		}
		if blocked := p.server.blockedAddr.Load(); blocked != nil && *blocked == addr.String() {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		if ack, ok := p.tryAuth(pkt); ok {
			p.mu.Lock()
			p.clientAddr = addr
			p.mu.Unlock()
			_, _ = p.udp.WriteTo(ack, addr)
			continue
		}
		if len(pkt) <= safeToDropPacketLen {
			// Dummy wake-up packet: update client address without forwarding to QUIC.
			p.mu.Lock()
			p.clientAddr = addr
			p.mu.Unlock()
			continue
		}
		select {
		case p.inCh <- pkt:
		case <-p.closeCh:
			return
		}
	}
}

func (p *fakeServerProxy) acceptTCP() {
	for {
		conn, err := p.tcpLn.Accept()
		if err != nil {
			return
		}
		go p.serveTCPConn(&tcpPacketTransport{conn: conn})
	}
}

func (p *fakeServerProxy) serveTCPConn(tc *tcpPacketTransport) {
	buf := make([]byte, 0xffff)
	n, err := tc.Read(buf)
	if err != nil {
		_ = tc.Close()
		return
	}
	ack, ok := p.tryAuth(buf[:n])
	if !ok {
		_ = tc.Close()
		return
	}
	if err := tc.Write(ack); err != nil {
		_ = tc.Close()
		return
	}
	p.mu.Lock()
	old := p.tcpConn
	p.tcpConn = tc
	p.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	for {
		n, err := tc.Read(buf)
		if err != nil {
			return
		}
		pkt := append([]byte(nil), buf[:n]...)
		select {
		case p.inCh <- pkt:
		case <-p.closeCh:
			return
		}
	}
}

func (p *fakeServerProxy) ReadFrom(buf []byte) (int, net.Addr, error) {
	select {
	case pkt := <-p.inCh:
		n := copy(buf, pkt)
		return n, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, nil
	case <-p.closeCh:
		return 0, nil, net.ErrClosed
	}
}

func (p *fakeServerProxy) WriteTo(buf []byte, _ net.Addr) (int, error) {
	if p.closed.Load() {
		return 0, net.ErrClosed
	}
	if p.server.dropUDP.Load() {
		return len(buf), nil
	}
	p.mu.Lock()
	udpAddr := p.clientAddr
	tc := p.tcpConn
	p.mu.Unlock()
	if p.udp != nil && udpAddr != nil {
		return p.udp.WriteTo(buf, udpAddr)
	}
	if tc != nil {
		if err := tc.Write(buf); err != nil {
			return 0, err
		}
	}
	return len(buf), nil
}

func (p *fakeServerProxy) Close() error {
	if !p.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(p.closeCh)
	if p.udp != nil {
		_ = p.udp.Close()
	}
	if p.tcpLn != nil {
		_ = p.tcpLn.Close()
	}
	p.mu.Lock()
	tc := p.tcpConn
	p.mu.Unlock()
	if tc != nil {
		_ = tc.Close()
	}
	return nil
}

func (p *fakeServerProxy) LocalAddr() net.Addr {
	if p.udp != nil {
		return p.udp.LocalAddr()
	}
	return p.tcpLn.Addr()
}
func (p *fakeServerProxy) SetDeadline(time.Time) error      { return nil }
func (p *fakeServerProxy) SetReadDeadline(time.Time) error  { return nil }
func (p *fakeServerProxy) SetWriteDeadline(time.Time) error { return nil }

func generateSelfSignedCert(t *testing.T, cn string) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	var certBuf, keyBuf bytes.Buffer
	_ = pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	_ = pem.Encode(&keyBuf, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certBuf.Bytes(), keyBuf.Bytes()
}
