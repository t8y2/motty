package et

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/termoutput"
)

// Config describes one Eternal Terminal session. The caller owns the network:
// it starts etterminal over its authenticated SSH connection, hands the id and
// passkey it printed to this package, and supplies the way to reach etserver, so
// the application's proxy and address policy stay in the application.
type Config struct {
	// Dial opens one TCP connection to etserver. It is called for the first
	// connection and again for every reconnect, and must honor ctx.
	Dial func(ctx context.Context) (net.Conn, error)
	// ID and Passkey are the 16-character client id and 32-character key that
	// etterminal printed.
	ID, Passkey string
	// Size is the initial terminal size.
	Size Size
	// Env is set in the remote shell's environment.
	Env []Environment
	// Notify is called after output arrives, when the link is lost or comes
	// back, and when the session ends. It may be called from any goroutine and
	// must not block.
	Notify func()
}

const (
	// connectTimeout bounds each dial, the first and every reconnect.
	connectTimeout = 10 * time.Second
	// keepAliveInterval is ET's own: a connection that has not answered the last
	// probe by the next one is given up and reopened.
	keepAliveInterval = 5 * time.Second
	reconnectInterval = time.Second
	// lostNoticeDelay is how long a link may stay down before it is reported.
	lostNoticeDelay = 3 * time.Second
	// killWait is how long closing waits for the server to confirm the shell is
	// gone before the session is dropped anyway.
	killWait = 2 * time.Second
	// maxFrame bounds one encrypted packet. ET sends terminal and forwarded data
	// in chunks of 16 KiB or less.
	maxFrame = 4 << 20
	// maxBackup is how much sent data is kept for replay, and maxBuffered how
	// much may wait while there is no link. Together, with what is in flight,
	// they have to fit the largest replay a server accepts.
	maxBackup   = 64 << 20
	maxBuffered = 64 << 20
	// maxOutputBacklog is how much output waits for the owner. The reader stops
	// here and lets TCP slow the server instead of growing without limit.
	maxOutputBacklog = 1 << 20
	// inputChunk is how much input one packet carries; ET uses the same.
	inputChunk = 16 << 10
	// sendBatch bounds one write to the socket.
	sendBatch = 256 << 10
	// maxAuthFailures ends a session whose packets keep failing their
	// authentication check across reconnects: the keys are out of step and no
	// replay can repair it.
	maxAuthFailures = 3
)

// ErrClosed is the error of an attempt that ended because the session was
// closed here.
var ErrClosed = errors.New("et: session closed")

// Client is one Eternal Terminal session. It survives the loss of its TCP
// connection: it reconnects, exchanges what each side missed and carries on.
type Client struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc

	mu   sync.Mutex
	cond *sync.Cond

	// conn is the live connection; nil while there is none, including during a
	// reconnect's handshake, so that writes made then wait in the backup.
	conn    net.Conn
	gen     int
	closing bool
	ended   bool
	err     error

	// Reader state. The cipher belongs to the goroutine that reads; rseq is how
	// many packets of the server's were taken, which is what a recovery tells
	// the server.
	reader       *cipher
	rseq         int64
	authFailures int
	output       []byte
	blocked      bool
	lastRcv      time.Time

	// Writer state. backup holds every sealed packet not yet known to have
	// arrived, oldest first; pending is how many of the newest have not been
	// written to the current connection.
	writer       *cipher
	wseq         int64
	backup       [][]byte
	backupBytes  int
	pending      int
	buffered     int
	inputBlocked bool

	waitingAlive bool
	keepTimer    *time.Timer
	lostTimer    *time.Timer
	lost         bool
	killAck      chan struct{}

	// watch, while set, takes the wakes about output and the session's end in
	// place of Config.Notify (see WatchOutput).
	watch atomic.Pointer[func()]

	done chan struct{}
}

// Dial opens the first connection, sets the session up and starts it.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Dial == nil {
		return nil, errors.New("et: no dialer")
	}
	c := &Client{cfg: cfg, done: make(chan struct{})}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	c.cond = sync.NewCond(&c.mu)
	var err error
	if c.reader, err = newCipher(cfg.Passkey, serverToClient); err != nil {
		return nil, err
	}
	if c.writer, err = newCipher(cfg.Passkey, clientToServer); err != nil {
		return nil, err
	}
	// Cancelling ctx abandons the setup; it does not end a session that is up.
	stopWatching := context.AfterFunc(ctx, c.cancel)
	defer stopWatching()
	dialCtx, stop := context.WithTimeout(ctx, connectTimeout)
	conn, response, err := c.open(dialCtx)
	stop()
	if err != nil {
		c.cancel()
		return nil, err
	}
	var reader *bufio.Reader
	switch {
	case response.status == statusReturningClient:
		err = errLegacyReattach
	case response.status != statusNewClient:
		err = statusError(response)
	default:
		reader, err = c.initialize(conn)
	}
	if err != nil {
		conn.Close()
		c.cancel()
		return nil, err
	}
	go c.send()
	go c.run(conn, reader)
	return c, nil
}

// initialize sends the payload that describes the session and waits for the
// server's answer, which says whether the terminal could be started.
func (c *Client) initialize(raw net.Conn) (*bufio.Reader, error) {
	conn := idleConn{raw, idleTimeout}
	stop := context.AfterFunc(c.ctx, func() { raw.Close() })
	defer stop()

	c.mu.Lock()
	c.sealLocked(packetInitialPayload, marshalInitialPayload(c.cfg.Env))
	first := c.backup[0]
	c.mu.Unlock()
	if err := writeFrame(conn, first); err != nil {
		return nil, err
	}
	frame, err := readFrame(conn)
	if err != nil {
		return nil, err
	}
	header, payload, err := c.openFrame(frame)
	if err != nil {
		return nil, err
	}
	if header != packetInitialResponse {
		return nil, errors.New("et: the server did not answer the session setup")
	}
	if text, err := parseInitialResponse(payload); err != nil {
		return nil, err
	} else if text != "" {
		return nil, fmt.Errorf("et: the server could not start the session: %s", text)
	}
	// The session continues on the plain socket; the idle wrapper was for the
	// handshake, and a quiet terminal is not a stalled one.
	_ = raw.SetReadDeadline(time.Time{})
	_ = raw.SetWriteDeadline(time.Time{})
	// Both counts include the payload and its answer; they are packets like any
	// other as far as a recovery is concerned.
	c.mu.Lock()
	c.rseq++
	c.conn = raw
	c.gen++
	c.buffered = 0
	c.lastRcv = time.Now()
	c.sealLocked(packetTerminalInfo, marshalTerminalInfo(c.cfg.Size))
	c.armKeepAliveLocked()
	c.mu.Unlock()
	return bufio.NewReaderSize(raw, 64<<10), nil
}

func writeFrame(w io.Writer, packet []byte) error {
	buf := make([]byte, 4, 4+len(packet))
	binary.BigEndian.PutUint32(buf, uint32(len(packet)))
	_, err := w.Write(append(buf, packet...))
	return err
}

func readFrame(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length < 2 || length > maxFrame {
		return nil, fmt.Errorf("et: invalid packet size %d", length)
	}
	frame := make([]byte, length)
	if _, err := io.ReadFull(r, frame); err != nil {
		return nil, err
	}
	return frame, nil
}

// openFrame decrypts a packet read from the server: [encrypted][header][payload].
func (c *Client) openFrame(frame []byte) (header byte, payload []byte, err error) {
	if len(frame) < 2 || frame[0] == 0 {
		return 0, nil, errors.New("et: received an unencrypted packet")
	}
	payload, err = c.reader.open(frame[2:])
	return frame[1], payload, err
}

// sealLocked encrypts one packet and keeps it for replay. With a connection it
// is queued for the sender; without one it waits for the recovery to carry it.
func (c *Client) sealLocked(header byte, payload []byte) {
	sealed := c.writer.seal(payload)
	packet := make([]byte, 2+len(sealed))
	packet[0], packet[1] = 1, header
	copy(packet[2:], sealed)
	c.backup = append(c.backup, packet)
	c.backupBytes += len(packet)
	c.wseq++
	if c.conn == nil {
		c.buffered += len(packet)
	} else {
		c.pending++
		c.trimLocked()
	}
	c.cond.Broadcast()
}

// trimLocked forgets the oldest sent packets beyond the replay limit. Packets
// that have not been written yet are never forgotten.
func (c *Client) trimLocked() {
	for c.backupBytes > maxBackup && len(c.backup) > c.pending {
		c.backupBytes -= len(c.backup[0])
		c.backup[0] = nil
		c.backup = c.backup[1:]
	}
}

func (c *Client) roomLocked(n int) bool { return c.conn != nil || c.buffered+n <= maxBuffered }

// Write sends terminal input. It reports false when the session has ended or
// the input buffered during a long outage is full.
func (c *Client) Write(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended || c.closing {
		return false
	}
	if !c.roomLocked(len(p)) {
		c.inputBlocked = true
		return false
	}
	for len(p) > 0 {
		n := min(len(p), inputChunk)
		c.sealLocked(packetTerminalBuffer, marshalTerminalBuffer(p[:n]))
		p = p[n:]
	}
	return true
}

// Resize tells the server the terminal's new size.
func (c *Client) Resize(size Size) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended || c.closing || !c.roomLocked(32) {
		return
	}
	c.sealLocked(packetTerminalInfo, marshalTerminalInfo(size))
}

// Drain appends the output received since the last call to dst.
func (c *Client) Drain(dst []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	empty := len(c.output) == 0
	dst = append(dst, c.output...)
	c.output = termoutput.AfterDrain(c.output)
	if empty {
		return dst
	}
	c.cond.Broadcast()
	return dst
}

// LastRecv is when the server was last heard from; zero if never.
func (c *Client) LastRecv() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastRcv
}

// Lost reports that the connection has been down long enough to say so. The
// session keeps trying; this is information, not a failure.
func (c *Client) Lost() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost
}

// Done is closed once the session has ended and its output is drainable.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err says why the session ended; nil when the remote shell exited or the
// session was closed here.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the session on the server too, so that closing a tab does not
// leave a shell behind, and returns at once. Done closes when the server has
// confirmed, or after a short wait.
func (c *Client) Close() {
	c.mu.Lock()
	if c.ended || c.closing {
		c.mu.Unlock()
		return
	}
	c.closing = true
	ack := make(chan struct{})
	c.killAck = ack
	c.sealLocked(packetTerminalInfo, marshalKillSession())
	c.mu.Unlock()
	go func() {
		timer := time.NewTimer(killWait)
		defer timer.Stop()
		select {
		case <-ack:
		case <-timer.C:
		case <-c.done:
		}
		c.finish(nil)
	}()
}

// finish ends the session once.
func (c *Client) finish(err error) {
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return
	}
	c.ended = true
	c.err = err
	conn := c.conn
	c.conn = nil
	if c.keepTimer != nil {
		c.keepTimer.Stop()
	}
	if c.lostTimer != nil {
		c.lostTimer.Stop()
	}
	c.cond.Broadcast()
	c.mu.Unlock()
	c.cancel()
	if conn != nil {
		conn.Close()
	}
	close(c.done)
	c.notifyOwner()
}

func (c *Client) notify() {
	if c.cfg.Notify != nil {
		c.cfg.Notify()
	}
}

// notifyOwner wakes whoever is reading the output: the watcher while one is
// set, otherwise Config.Notify.
func (c *Client) notifyOwner() {
	if watch := c.watch.Load(); watch != nil && *watch != nil {
		(*watch)()
		return
	}
	c.notify()
}

// WatchOutput hands output wakes to fn until it is called with nil. fn may run
// on the reader goroutine and must not block. Bytes already waiting are
// reported before it returns.
func (c *Client) WatchOutput(fn func()) {
	if fn == nil {
		c.watch.Store(nil)
		c.mu.Lock()
		pending := len(c.output) > 0
		c.mu.Unlock()
		if pending {
			c.notify()
		}
		return
	}
	c.watch.Store(&fn)
	c.mu.Lock()
	pending := len(c.output) > 0
	c.mu.Unlock()
	if pending {
		fn()
		return
	}
	select {
	case <-c.done:
		fn()
	default:
	}
}

// send writes queued packets to the live connection, one goroutine for the
// session, so that no caller of Write waits on the network.
func (c *Client) send() {
	var buf []byte
	for {
		c.mu.Lock()
		for !c.ended && (c.conn == nil || c.pending == 0) {
			c.cond.Wait()
		}
		if c.ended {
			c.mu.Unlock()
			return
		}
		conn, gen := c.conn, c.gen
		queued := c.backup[len(c.backup)-c.pending:]
		buf = buf[:0]
		taken := 0
		for _, packet := range queued {
			if taken > 0 && len(buf) >= sendBatch {
				break
			}
			buf = binary.BigEndian.AppendUint32(buf, uint32(len(packet)))
			buf = append(buf, packet...)
			taken++
		}
		c.pending -= taken
		c.mu.Unlock()

		_ = conn.SetWriteDeadline(time.Now().Add(idleTimeout))
		if _, err := conn.Write(buf); err != nil {
			// What did not get out is carried by the recovery, which asks the
			// server how much it has.
			c.dropConn(gen)
		}
	}
}

// dropConn closes a connection that is no longer worth keeping; the reader sees
// the end and reconnects.
func (c *Client) dropConn(gen int) {
	c.mu.Lock()
	conn := c.conn
	if c.gen != gen {
		conn = nil
	}
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (c *Client) armKeepAliveLocked() {
	if c.ended {
		return
	}
	if c.keepTimer == nil {
		c.keepTimer = time.AfterFunc(keepAliveInterval, c.keepAliveTick)
		return
	}
	c.keepTimer.Reset(keepAliveInterval)
}

// keepAliveTick probes a connection that has been silent. A probe nobody
// answered by the next tick means the link is dead, though TCP has not said
// so. A connection that is carrying output is proof enough and is not probed.
func (c *Client) keepAliveTick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended || c.conn == nil {
		return // the reconnect arms it again
	}
	if quiet := time.Since(c.lastRcv); quiet < keepAliveInterval && !c.blocked {
		c.keepTimer.Reset(keepAliveInterval - quiet)
		return
	}
	if c.blocked {
		// The reader is not taking packets because the owner has not taken the
		// output; silence from the server is then our doing.
		c.armKeepAliveLocked()
		return
	}
	if c.waitingAlive {
		c.waitingAlive = false
		c.conn.Close()
		return
	}
	c.waitingAlive = true
	c.sealLocked(packetKeepAlive, nil)
	c.armKeepAliveLocked()
}

// run reads the session, and reconnects when the connection ends.
func (c *Client) run(conn net.Conn, reader *bufio.Reader) {
	for {
		err := c.serve(reader)
		conn.Close()
		c.mu.Lock()
		if c.ended {
			c.mu.Unlock()
			return
		}
		c.conn = nil
		c.waitingAlive = false
		c.gen++
		if c.keepTimer != nil {
			c.keepTimer.Stop()
		}
		if c.lostTimer == nil {
			c.lostTimer = time.AfterFunc(lostNoticeDelay, c.noteLost)
		} else {
			c.lostTimer.Reset(lostNoticeDelay)
		}
		c.mu.Unlock()
		if errors.Is(err, errAuthentication) && c.authFailed() {
			c.finish(err)
			return
		}

		var attachErr error
		for attempt := 0; ; attempt++ {
			if attempt > 0 {
				select {
				case <-c.ctx.Done():
					return
				case <-time.After(reconnectInterval):
				}
			}
			if conn, reader, attachErr = c.reattach(); attachErr == nil {
				break
			}
			switch {
			case c.ctx.Err() != nil:
				return
			case errors.Is(attachErr, errSessionEnded):
				// etserver forgets a session when its shell exits, so this is
				// how a shell that ended while the link was down is told.
				c.finish(nil)
				return
			case errors.Is(attachErr, errProtocolVersion), errors.Is(attachErr, errLegacyReattach), errors.Is(attachErr, errTooFarBehind):
				c.finish(attachErr)
				return
			case errors.Is(attachErr, errAuthentication):
				if c.authFailed() {
					c.finish(attachErr)
					return
				}
			}
		}
	}
}

// authFailed counts a packet that failed its check and reports whether there
// have been too many in a row for the session to be worth continuing.
func (c *Client) authFailed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.authFailures++
	return c.authFailures >= maxAuthFailures
}

func (c *Client) noteLost() {
	c.mu.Lock()
	if c.ended || c.conn != nil || c.lost {
		c.mu.Unlock()
		return
	}
	c.lost = true
	c.mu.Unlock()
	c.notify()
}

// serve takes packets from the connection until it fails.
func (c *Client) serve(reader *bufio.Reader) error {
	for {
		frame, err := readFrame(reader)
		if err != nil {
			return err
		}
		header, payload, err := c.openFrame(frame)
		if err != nil {
			return err
		}
		if err := c.accept(header, payload); err != nil {
			return err
		}
	}
}

// accept applies one authenticated packet from the server.
func (c *Client) accept(header byte, payload []byte) error {
	var data []byte
	if header == packetTerminalBuffer {
		var err error
		if data, err = parseTerminalBuffer(payload); err != nil {
			return err
		}
	}
	c.mu.Lock()
	for len(c.output) >= maxOutputBacklog && !c.ended && !c.closing {
		c.blocked = true
		c.cond.Wait()
	}
	c.blocked = false
	c.rseq++
	c.authFailures = 0
	c.lastRcv = time.Now()
	c.waitingAlive = false
	switch header {
	case packetTerminalBuffer:
		c.output = append(c.output, data...)
	case packetKeepAlive:
		if string(payload) == sessionKilledAck && c.killAck != nil {
			close(c.killAck)
			c.killAck = nil
		}
	}
	c.mu.Unlock()
	if header == packetTerminalBuffer && len(data) > 0 {
		c.notifyOwner()
	}
	return nil
}

// reattach opens a new connection to the session and exchanges what each side
// missed. On success the connection is live and the packets written while it
// was down are on their way.
func (c *Client) reattach() (net.Conn, *bufio.Reader, error) {
	dialCtx, stop := context.WithTimeout(c.ctx, connectTimeout)
	raw, response, err := c.open(dialCtx)
	stop()
	if err != nil {
		return nil, nil, err
	}
	if response.status != statusReturningClient {
		raw.Close()
		return nil, nil, statusError(response)
	}
	closeOnEnd := context.AfterFunc(c.ctx, func() { raw.Close() })
	defer closeOnEnd()
	conn := idleConn{raw, idleTimeout}
	if response.resetRequired {
		err = c.recoverReset(conn, response.resetSalt)
	} else {
		err = c.recoverCatchup(conn)
	}
	if err != nil {
		raw.Close()
		return nil, nil, err
	}
	return raw, bufio.NewReaderSize(raw, 64<<10), nil
}

// recoverReset restarts both directions from nothing, as the server asked: it
// lost its history, so there is nothing to replay and the key moves on to a
// new epoch. Whatever this side had not delivered is gone with it.
func (c *Client) recoverReset(conn idleConn, salt []byte) error {
	if err := writeProto(conn, sequenceHeader{reset: true, salt: salt}.marshal(), maxHandshakeProto); err != nil {
		return err
	}
	raw, err := readProto(conn, maxHandshakeProto)
	if err != nil {
		return err
	}
	var remote sequenceHeader
	if err := remote.unmarshal(raw); err != nil {
		return err
	}
	if !remote.reset || string(remote.salt) != string(salt) {
		return errors.New("et: the reset request does not match the negotiated salt")
	}
	if err := writeProto(conn, marshalCatchup(nil), sendCatchupProto); err != nil {
		return err
	}
	if _, err := readProto(conn, maxCatchupProto); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return ErrClosed
	}
	if err := c.writer.rekey(salt); err != nil {
		return err
	}
	if err := c.reader.rekey(salt); err != nil {
		return err
	}
	c.backup, c.backupBytes, c.wseq, c.rseq, c.pending, c.buffered = nil, 0, 0, 0, 0, 0
	c.goLiveLocked(conn.Conn)
	return nil
}

// recoverCatchup resumes the session: each side says how many of the other's
// packets it has, and sends the rest, still sealed as they were.
func (c *Client) recoverCatchup(conn idleConn) error {
	c.mu.Lock()
	mine := c.rseq
	c.mu.Unlock()
	if err := writeProto(conn, sequenceHeader{sequence: mine}.marshal(), maxHandshakeProto); err != nil {
		return err
	}
	raw, err := readProto(conn, maxHandshakeProto)
	if err != nil {
		return err
	}
	var remote sequenceHeader
	if err := remote.unmarshal(raw); err != nil {
		return err
	}
	if remote.reset || len(remote.salt) > 0 {
		return errors.New("et: unexpected reset request")
	}

	c.mu.Lock()
	missing := c.wseq - remote.sequence
	if missing < 0 {
		c.mu.Unlock()
		return errors.New("et: the server claims to have packets that were never sent")
	}
	if missing > int64(len(c.backup)) {
		c.mu.Unlock()
		return errTooFarBehind
	}
	replay := append([][]byte(nil), c.backup[len(c.backup)-int(missing):]...)
	sealedAt := c.wseq
	c.mu.Unlock()

	// The server sends its replay first, and ours follows.
	if raw, err = readProto(conn, maxCatchupProto); err != nil {
		return err
	}
	entries, err := unmarshalCatchup(raw)
	if err != nil {
		return err
	}
	if err := writeProto(conn, marshalCatchup(replay), sendCatchupProto); err != nil {
		return err
	}
	// What the server missed of ours is on its way; apply what we missed of its.
	// A packet that fails its check ends the attempt with the count of what was
	// taken, and the next recovery asks for the rest.
	for _, entry := range entries {
		header, payload, err := c.openFrame(entry)
		if err != nil {
			return err
		}
		if err := c.accept(header, payload); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return ErrClosed
	}
	// Packets sealed while this ran were not in the replay.
	c.pending = int(c.wseq - sealedAt)
	c.buffered = 0
	c.goLiveLocked(conn.Conn)
	return nil
}

// goLiveLocked makes conn the session's connection.
func (c *Client) goLiveLocked(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Time{})
	c.conn = conn
	c.gen++
	c.waitingAlive = false
	wake := c.lost || c.inputBlocked
	c.lost, c.inputBlocked = false, false
	if c.lostTimer != nil {
		c.lostTimer.Stop()
	}
	c.trimLocked()
	c.armKeepAliveLocked()
	c.cond.Broadcast()
	if wake {
		go c.notify()
	}
}
