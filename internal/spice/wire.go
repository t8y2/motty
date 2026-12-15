package spice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
)

// Limits on what a server may make the client allocate.
const (
	maxMessageSize = 32 << 20
	maxSubMessages = 4096
)

func protocolError(format string, args ...any) error {
	return fmt.Errorf("spice: "+format, args...)
}

// channelConn is one channel's connection: framing, acknowledgements and the
// dispatch of common messages. Channel-specific messages go to handle.
type channelConn struct {
	client *Client
	kind   channelType
	id     uint8
	conn   net.Conn

	wmu    sync.Mutex
	serial uint64
	mini   bool

	ackMu     sync.Mutex
	ackWindow uint32
	ackLeft   uint32

	handle func(typ uint16, data []byte) error

	closeOnce sync.Once
	closed    atomic.Bool
	done      chan struct{}
}

func newChannelConn(client *Client, kind channelType, id uint8, conn net.Conn) *channelConn {
	return &channelConn{client: client, kind: kind, id: id, conn: conn, done: make(chan struct{})}
}

func (c *channelConn) String() string {
	return fmt.Sprintf("%s[%d]", c.kind, c.id)
}

func (c *channelConn) close() {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		_ = c.conn.Close()
		close(c.done)
	})
}

// writeFrame writes one message with the negotiated header form: SpiceDataHeader
// (18 bytes packed) or SpiceMiniDataHeader (6 bytes packed).
func (c *channelConn) writeFrame(typ uint16, payload []byte) error {
	if c.closed.Load() {
		return errors.New("spice: connection closed")
	}
	var hdr [18]byte
	n := 6
	if c.mini {
		binary.LittleEndian.PutUint16(hdr[0:2], typ)
		binary.LittleEndian.PutUint32(hdr[2:6], uint32(len(payload)))
	} else {
		n = 18
		serial := atomic.AddUint64(&c.serial, 1)
		binary.LittleEndian.PutUint64(hdr[0:8], serial)
		binary.LittleEndian.PutUint16(hdr[8:10], typ)
		binary.LittleEndian.PutUint32(hdr[10:14], uint32(len(payload)))
		binary.LittleEndian.PutUint32(hdr[14:18], 0) // sub_list
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := writeFull(c.conn, hdr[:n]); err != nil {
		return err
	}
	return writeFull(c.conn, payload)
}

func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

// readLoop reads messages until the connection ends. Common messages are
// answered here; the rest go to the channel handler.
func (c *channelConn) readLoop() {
	for {
		typ, data, err := c.readMessage()
		if err != nil {
			c.client.channelEnded(c, err)
			return
		}
		if typ == msgList {
			// The container message carries only the sub-message list.
			c.acknowledge()
			continue
		}
		if err := c.dispatch(typ, data); err != nil {
			c.client.channelEnded(c, err)
			return
		}
		c.acknowledge()
	}
}

func (c *channelConn) dispatch(typ uint16, data []byte) error {
	if err := c.processCommon(typ, data); err != nil {
		return err
	}
	if c.handle != nil {
		return c.handle(typ, data)
	}
	return nil
}

func (c *channelConn) readMessage() (uint16, []byte, error) {
	var typ uint16
	var size uint32
	var subList uint32
	if c.mini {
		var hdr [6]byte
		if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
			return 0, nil, err
		}
		typ = binary.LittleEndian.Uint16(hdr[0:2])
		size = binary.LittleEndian.Uint32(hdr[2:6])
	} else {
		var hdr [18]byte
		if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
			return 0, nil, err
		}
		typ = binary.LittleEndian.Uint16(hdr[8:10])
		size = binary.LittleEndian.Uint32(hdr[10:14])
		subList = binary.LittleEndian.Uint32(hdr[14:18])
	}
	if size > maxMessageSize {
		return 0, nil, protocolError("%s: message type %d is %d bytes, over the limit", c, typ, size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c.conn, data); err != nil {
		return 0, nil, err
	}
	if typ == msgList || subList != 0 {
		if err := c.dispatchSubMessages(data, subList); err != nil {
			return 0, nil, err
		}
	}
	return typ, data, nil
}

func (c *channelConn) dispatchSubMessages(data []byte, offset uint32) error {
	if uint64(offset)+2 > uint64(len(data)) {
		return protocolError("%s: sub-message list out of bounds", c)
	}
	count := int(binary.LittleEndian.Uint16(data[offset : offset+2]))
	if count > maxSubMessages || uint64(offset)+2+4*uint64(count) > uint64(len(data)) {
		return protocolError("%s: bad sub-message count %d", c, count)
	}
	for i := 0; i < count; i++ {
		o := int(offset) + 2 + 4*i
		subOffset := binary.LittleEndian.Uint32(data[o : o+4])
		if uint64(subOffset)+6 > uint64(len(data)) {
			return protocolError("%s: sub-message out of bounds", c)
		}
		subType := binary.LittleEndian.Uint16(data[subOffset : subOffset+2])
		subSize := binary.LittleEndian.Uint32(data[subOffset+2 : subOffset+6])
		start := uint64(subOffset) + 6
		if start+uint64(subSize) > uint64(len(data)) {
			return protocolError("%s: sub-message size out of bounds", c)
		}
		if err := c.dispatch(subType, data[start:start+uint64(subSize)]); err != nil {
			return err
		}
	}
	return nil
}

func (c *channelConn) processCommon(typ uint16, data []byte) error {
	switch typ {
	case msgSetAck:
		if len(data) < 8 {
			return protocolError("%s: short SET_ACK", c)
		}
		gen := binary.LittleEndian.Uint32(data[0:4])
		window := binary.LittleEndian.Uint32(data[4:8])
		c.ackMu.Lock()
		c.ackWindow = window
		c.ackLeft = window
		c.ackMu.Unlock()
		var reply [4]byte
		binary.LittleEndian.PutUint32(reply[:], gen)
		return c.writeFrame(msgcAckSync, reply[:])
	case msgPing:
		// Pong echoes the first 12 bytes: id and timestamp.
		n := min(len(data), 12)
		return c.writeFrame(msgcPong, data[:n])
	case msgDisconnecting:
		reason := uint32(0)
		if len(data) >= 12 {
			reason = binary.LittleEndian.Uint32(data[8:12])
		}
		return fmt.Errorf("spice: server disconnected (%s)", linkErrorText(reason))
	case msgNotify:
		// A server notice is informational; the connection continues.
		return nil
	case msgMigrate, msgMigrateData:
		return protocolError("%s: server migration is not supported", c)
	}
	return nil
}

func (c *channelConn) acknowledge() {
	c.ackMu.Lock()
	defer c.ackMu.Unlock()
	if c.ackWindow == 0 {
		return
	}
	if c.ackLeft > 0 {
		c.ackLeft--
	}
	if c.ackLeft == 0 {
		_ = c.writeFrame(msgcAck, nil)
		c.ackLeft = c.ackWindow
	}
}

// msgReader reads little-endian fields out of a message body. Once a read
// fails, later reads keep failing and err reports the first failure.
type msgReader struct {
	buf []byte
	off int
	err error
}

func newMsgReader(buf []byte) *msgReader { return &msgReader{buf: buf} }

func (r *msgReader) fail() {
	if r.err == nil {
		r.err = io.ErrUnexpectedEOF
	}
}

func (r *msgReader) need(n int) bool {
	if r.err != nil {
		return false
	}
	if n < 0 || r.off < 0 || r.off+n > len(r.buf) {
		r.fail()
		return false
	}
	return true
}

func (r *msgReader) u8() uint8 {
	if !r.need(1) {
		return 0
	}
	v := r.buf[r.off]
	r.off++
	return v
}

func (r *msgReader) u16() uint16 {
	if !r.need(2) {
		return 0
	}
	v := binary.LittleEndian.Uint16(r.buf[r.off : r.off+2])
	r.off += 2
	return v
}

func (r *msgReader) u32() uint32 {
	if !r.need(4) {
		return 0
	}
	v := binary.LittleEndian.Uint32(r.buf[r.off : r.off+4])
	r.off += 4
	return v
}

func (r *msgReader) u64() uint64 {
	if !r.need(8) {
		return 0
	}
	v := binary.LittleEndian.Uint64(r.buf[r.off : r.off+8])
	r.off += 8
	return v
}

func (r *msgReader) i16() int16 { return int16(r.u16()) }
func (r *msgReader) i32() int32 { return int32(r.u32()) }

func (r *msgReader) skip(n int) {
	if r.need(n) {
		r.off += n
	}
}

func (r *msgReader) remaining() int {
	if r.err != nil {
		return 0
	}
	return len(r.buf) - r.off
}

func (r *msgReader) bytes(n int) []byte {
	if !r.need(n) {
		return nil
	}
	b := r.buf[r.off : r.off+n]
	r.off += n
	return b
}

func (r *msgReader) rest() []byte {
	if r.err != nil {
		return nil
	}
	b := r.buf[r.off:]
	r.off = len(r.buf)
	return b
}

// at returns a reader starting at an offset from the start of the message,
// which is how SPICE encodes pointers. An invalid offset leaves the reader
// in its failed state.
func (r *msgReader) at(offset uint32) *msgReader {
	if r.err != nil {
		return &msgReader{err: r.err}
	}
	if uint64(offset) >= uint64(len(r.buf)) {
		r.fail()
		return &msgReader{err: r.err}
	}
	return &msgReader{buf: r.buf, off: int(offset)}
}

func (r *msgReader) ptr() uint32 { return r.u32() }

type point struct{ x, y int32 }

func (r *msgReader) point() point { return point{r.i32(), r.i32()} }

func (r *msgReader) point16() (int16, int16) { return r.i16(), r.i16() }

type rect struct{ top, left, bottom, right int32 }

func (r *msgReader) rect() rect {
	var v rect
	v.top = r.i32()
	v.left = r.i32()
	v.bottom = r.i32()
	v.right = r.i32()
	return v
}

func linkErrorText(code uint32) string {
	switch code {
	case linkOK:
		return "ok"
	case linkError:
		return "link error"
	case linkInvalidMagic:
		return "invalid magic"
	case linkInvalidData:
		return "invalid data"
	case linkVersionMismatch:
		return "version mismatch"
	case linkNeedSecured:
		return "the server requires TLS"
	case linkNeedUnsecured:
		return "the server accepts only plain connections"
	case linkPermissionDenied:
		return "permission denied"
	case linkBadConnectionID:
		return "bad connection id"
	case linkChannelUnavailable:
		return "channel not available"
	default:
		return fmt.Sprintf("error %d", code)
	}
}
