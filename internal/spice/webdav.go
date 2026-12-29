package spice

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	msgVMCData        = 101
	msgPortInit       = 201
	msgPortEvent      = 202
	clipboardFileList = 6
	maxDAVClients     = 16
)

type fileClipboard struct {
	ctx             context.Context
	cancel          context.CancelFunc
	list            string
	handler         http.Handler
	ready           chan struct{}
	sent, requested bool
}

func (c *Client) clearFilesLocked() {
	if c.files != nil {
		c.files.cancel()
		c.files = nil
	}
}

// OfferFiles makes an explicit paste available on the guest's WebDAV port.
// The permission belongs to this copy and ends with ctx, even for reads
// through an HTTP connection the guest already has open.
func (c *Client) OfferFiles(ctx context.Context, names []string, handler http.Handler) error {
	var list strings.Builder
	list.WriteString("copy\x00")
	for _, name := range names {
		if !validFileName(name) || strings.Contains(name, "/") || list.Len()+len(name)+2 > maxAgentMessage-8 {
			return ErrWebDAVUnavailable
		}
		list.WriteByte('/')
		list.WriteString(name)
		list.WriteByte(0)
	}
	c.agentMu.Lock()
	if err := ctx.Err(); err != nil {
		c.agentMu.Unlock()
		return err
	}
	c.clearFilesLocked()
	if !c.sharing || !c.agentConnected || !c.hasAgentCap(vdAgentCapClipboardByDemand) || c.dav == nil || !c.dav.open || c.dav.cc.closed.Load() || len(names) == 0 || handler == nil {
		c.agentMu.Unlock()
		return ErrWebDAVUnavailable
	}
	permit, cancel := context.WithCancel(ctx)
	f := &fileClipboard{ctx: permit, cancel: cancel, list: list.String(), handler: handler, ready: make(chan struct{})}
	c.files = f
	c.localClipboard, c.hasLocal = "", false
	c.remoteClipboard, c.hasRemote = "", false
	err := c.flushAgentLocked()
	c.agentMu.Unlock()
	context.AfterFunc(permit, func() {
		c.agentMu.Lock()
		if c.files == f {
			c.files = nil
		}
		c.agentMu.Unlock()
	})
	if err != nil {
		cancel()
		return err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-f.ready:
		return permit.Err()
	case <-permit.Done():
		return permit.Err()
	case <-c.done:
		cancel()
		return io.ErrClosedPipe
	case <-timer.C:
		cancel()
		return context.DeadlineExceeded
	}
}

// davChannel is an in-process listener. Each spice-webdavd TCP stream
// arrives over the existing authenticated SPICE connection as a sequence
// of little-endian (uint64 id, uint16 length, data) records. No local TCP
// socket or filesystem root is exposed.
type davChannel struct {
	cc       *channelConn
	open     bool   // guarded by client.agentMu
	pending  []byte // read loop only
	incoming chan net.Conn
	mu       sync.Mutex
	streams  map[uint64]*davStream
}

func newDAVChannel(cc *channelConn) *davChannel {
	d := &davChannel{cc: cc, incoming: make(chan net.Conn, maxDAVClients), streams: make(map[uint64]*davStream)}
	server := &http.Server{Handler: d, ReadTimeout: 20 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	go func() {
		_ = server.Serve(d)
		_ = server.Close()
	}()
	return d
}

func (d *davChannel) Accept() (net.Conn, error) {
	select {
	case conn := <-d.incoming:
		return conn, nil
	case <-d.cc.done:
		return nil, net.ErrClosed
	}
}

func (d *davChannel) Addr() net.Addr { return d.cc.conn.LocalAddr() }
func (d *davChannel) Close() error   { d.cc.close(); return nil }

func (d *davChannel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const allow = "OPTIONS, PROPFIND, HEAD, GET"
	w.Header().Set("Allow", allow)
	switch r.Method {
	case "OPTIONS":
		w.Header().Set("DAV", "1")
		w.WriteHeader(http.StatusOK)
		return
	case "PROPFIND", "HEAD", "GET":
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	c := d.cc.client
	c.agentMu.Lock()
	files := c.files
	if files != nil && !files.requested {
		files = nil
	}
	c.agentMu.Unlock()
	if files == nil || files.ctx.Err() != nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	files.handler.ServeHTTP(w, r.WithContext(files.ctx))
}

func (d *davChannel) setOpen(open bool) {
	c := d.cc.client
	c.agentMu.Lock()
	d.open = open
	if !open {
		c.clearFilesLocked()
	}
	c.agentMu.Unlock()
	if !open {
		d.pending = nil
		d.mu.Lock()
		for _, s := range d.streams {
			s.peer.Close()
		}
		clear(d.streams)
		d.mu.Unlock()
	}
}

func (d *davChannel) handle(typ uint16, data []byte) error {
	switch typ {
	case msgPortInit:
		if len(data) < 9 {
			return io.ErrUnexpectedEOF
		}
		size, offset := binary.LittleEndian.Uint32(data), binary.LittleEndian.Uint32(data[4:])
		if offset < 9 || uint64(offset)+uint64(size) > uint64(len(data)) || strings.TrimSuffix(string(data[offset:offset+size]), "\x00") != "org.spice-space.webdav.0" {
			return protocolError("invalid WebDAV port")
		}
		d.setOpen(data[8] != 0)
	case msgPortEvent:
		if len(data) != 1 {
			return io.ErrUnexpectedEOF
		}
		if data[0] <= 1 {
			d.setOpen(data[0] == 0)
		}
	case msgVMCData:
		if !d.open {
			return nil
		}
		if len(d.pending) > 0 {
			data = append(d.pending, data...)
			d.pending = nil
		}
		for len(data) >= 10 {
			id, n := binary.LittleEndian.Uint64(data), int(binary.LittleEndian.Uint16(data[8:]))
			if len(data) < 10+n {
				break
			}
			if err := d.deliver(id, data[10:10+n]); err != nil {
				return err
			}
			data = data[10+n:]
		}
		if len(data) > 0 {
			// Avoid retaining an entire SPICE frame for a partial record.
			if cap(data) > 1<<17 {
				data = append([]byte(nil), data...)
			}
			d.pending = data
		}
	}
	return nil
}

func (d *davChannel) deliver(id uint64, data []byte) error {
	d.mu.Lock()
	s := d.streams[id]
	if len(data) == 0 {
		if s != nil {
			delete(d.streams, id)
			s.peer.Close()
		}
		d.mu.Unlock()
		return nil
	}
	if s == nil {
		if len(d.streams) >= maxDAVClients {
			d.mu.Unlock()
			return d.send(id, nil)
		}
		local, peer := net.Pipe()
		s = &davStream{Conn: local, peer: peer, d: d, id: id}
		d.streams[id] = s
		select {
		case d.incoming <- s:
		case <-d.cc.done:
			local.Close()
			peer.Close()
			d.mu.Unlock()
			return net.ErrClosed
		}
	}
	d.mu.Unlock()
	// Bound backpressure from a client that pipelines while ignoring replies.
	s.peer.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.peer.Write(data); err != nil {
		s.Close()
	}
	return nil
}

func (d *davChannel) send(id uint64, b []byte) error {
	frame := make([]byte, 10+len(b))
	binary.LittleEndian.PutUint64(frame, id)
	binary.LittleEndian.PutUint16(frame[8:], uint16(len(b)))
	copy(frame[10:], b)
	return d.cc.writeFrame(msgVMCData, frame)
}

type davStream struct {
	net.Conn
	peer net.Conn
	d    *davChannel
	id   uint64
}

func (s *davStream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := min(32<<10, len(p))
		s.d.mu.Lock()
		current := s.d.streams[s.id] == s
		s.d.mu.Unlock()
		if !current {
			return written, net.ErrClosed
		}
		if err := s.d.send(s.id, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (s *davStream) Close() error {
	s.Conn.Close()
	s.peer.Close()
	s.d.mu.Lock()
	current := s.d.streams[s.id] == s
	if current {
		delete(s.d.streams, s.id)
	}
	s.d.mu.Unlock()
	if current {
		return s.d.send(s.id, nil)
	}
	return nil
}
