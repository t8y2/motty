package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// The forwarding protocol carries one listener per WebSocket. The page asks
// for a listener with a text message and receives the bound address; every
// accepted TCP connection becomes a stream inside binary frames:
//
//	[1][id:u32]              open
//	[2][id:u32][payload...]  bytes
//	[3][id:u32]              the whole stream is closed
//	[4][id:u32]              the writer will send no more bytes
//
// A page cannot listen for itself, so its forwards listen here, on the machine
// that serves it. The peer of a stream is the page's SSH connection: the relay
// never dials the forward's destination.
const (
	forwardOpen      byte = 1
	forwardData      byte = 2
	forwardClose     byte = 3
	forwardHalfClose byte = 4

	// forwardQueueBytes bounds what one stream may hold while its TCP peer is
	// not reading. A stream that exceeds it is closed, so one stalled
	// connection cannot hold up the others on the same listener.
	forwardQueueBytes = 4 << 20
)

type forwardRequest struct {
	Listen string `json:"listen"`
}

type forwardReply struct {
	Listening string `json:"listening,omitempty"`
	Error     string `json:"error,omitempty"`
}

// forwardStream is one accepted TCP connection and what each side has finished
// sending.
type forwardStream struct {
	conn      net.Conn
	queue     chan []byte
	done      chan struct{}
	closeOnce sync.Once
	queued    int
	readDone  bool // the TCP peer sent EOF
	writeDone bool // the page sent CloseWrite
}

func (stream *forwardStream) stop() {
	stream.closeOnce.Do(func() {
		close(stream.done)
		_ = stream.conn.Close()
	})
}

type forwardBridge struct {
	conn     *websocket.Conn
	listener net.Listener
	writeMu  sync.Mutex

	mu      sync.Mutex
	streams map[uint32]*forwardStream
	nextID  atomic.Uint32
	closed  bool
	wait    sync.WaitGroup
}

// serveForward accepts the page's request, binds the listener and bridges
// accepted connections until the page closes the socket.
func serveForward(conn *websocket.Conn, remote string) {
	defer conn.Close()
	bridge := &forwardBridge{conn: conn, streams: make(map[uint32]*forwardStream)}

	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	kind, message, err := conn.ReadMessage()
	if err != nil || kind != websocket.TextMessage {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var request forwardRequest
	if err := json.Unmarshal(message, &request); err != nil || request.Listen == "" {
		_ = bridge.sendReply(forwardReply{Error: "invalid listen request"})
		return
	}
	listener, err := net.Listen("tcp", request.Listen)
	if err != nil {
		log.Printf("forward %s for %s: %v", request.Listen, remote, err)
		_ = bridge.sendReply(forwardReply{Error: err.Error()})
		return
	}
	bridge.listener = listener
	if err := bridge.sendReply(forwardReply{Listening: listener.Addr().String()}); err != nil {
		_ = listener.Close()
		return
	}
	log.Printf("forward listening on %s for %s", listener.Addr(), remote)

	bridge.wait.Add(1)
	go func() {
		defer bridge.wait.Done()
		bridge.accept()
	}()
	bridge.read()
	bridge.shutdown()
}

func (b *forwardBridge) sendReply(reply forwardReply) error {
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	return b.conn.WriteMessage(websocket.TextMessage, data)
}

func (b *forwardBridge) send(kind byte, id uint32, payload []byte) error {
	frame := make([]byte, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:5], id)
	copy(frame[5:], payload)
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	return b.conn.WriteMessage(websocket.BinaryMessage, frame)
}

func (b *forwardBridge) accept() {
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		id := b.nextID.Add(1)
		stream := &forwardStream{
			conn:  conn,
			queue: make(chan []byte, 128),
			done:  make(chan struct{}),
		}
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			stream.stop()
			return
		}
		b.streams[id] = stream
		b.mu.Unlock()
		if err := b.send(forwardOpen, id, nil); err != nil {
			b.drop(id)
			return
		}
		b.wait.Add(2)
		go func() {
			defer b.wait.Done()
			b.fromTCP(id, stream)
		}()
		go func() {
			defer b.wait.Done()
			b.toTCP(id, stream)
		}()
	}
}

// fromTCP copies one accepted connection's bytes to the page.
func (b *forwardBridge) fromTCP(id uint32, stream *forwardStream) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := stream.conn.Read(buffer)
		if n > 0 {
			if sendErr := b.send(forwardData, id, buffer[:n]); sendErr != nil {
				b.drop(id)
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				// The peer finished sending. The page may still write its half.
				b.mu.Lock()
				stream.readDone = true
				closeNow := stream.writeDone
				b.mu.Unlock()
				_ = b.send(forwardHalfClose, id, nil)
				if closeNow {
					b.drop(id)
				}
				return
			}
			b.drop(id)
			return
		}
	}
}

// toTCP writes the page's bytes into the accepted connection, one stream at a
// time, so a peer that stops reading cannot block the socket for every stream.
func (b *forwardBridge) toTCP(id uint32, stream *forwardStream) {
	for {
		select {
		case payload := <-stream.queue:
			b.mu.Lock()
			stream.queued -= len(payload)
			b.mu.Unlock()
			if _, err := stream.conn.Write(payload); err != nil {
				b.drop(id)
				return
			}
		case <-stream.done:
			return
		}
	}
}

// read dispatches the page's frames until the socket ends.
func (b *forwardBridge) read() {
	for {
		kind, frame, err := b.conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.BinaryMessage || len(frame) < 5 {
			continue
		}
		id := binary.BigEndian.Uint32(frame[1:5])
		payload := frame[5:]
		switch frame[0] {
		case forwardData:
			b.mu.Lock()
			stream := b.streams[id]
			overflow := stream != nil && stream.queued+len(payload) > forwardQueueBytes
			if stream != nil && !overflow {
				stream.queued += len(payload)
			}
			b.mu.Unlock()
			switch {
			case stream == nil:
				continue
			case overflow:
				// The destination is not draining this stream; drop it rather
				// than stall every other stream on the listener.
				b.drop(id)
				continue
			}
			select {
			case stream.queue <- payload:
			case <-stream.done:
			default:
				// The queue is full: this stream is not moving, and blocking
				// here would stall every other stream on the listener.
				b.drop(id)
			}
		case forwardHalfClose:
			b.mu.Lock()
			stream := b.streams[id]
			var closeNow bool
			if stream != nil && !stream.writeDone {
				stream.writeDone = true
				closeNow = stream.readDone
			}
			b.mu.Unlock()
			if stream == nil {
				continue
			}
			if tcp, ok := stream.conn.(*net.TCPConn); ok {
				_ = tcp.CloseWrite()
			}
			if closeNow {
				b.drop(id)
			}
		case forwardClose:
			b.drop(id)
		}
	}
}

func (b *forwardBridge) drop(id uint32) {
	b.mu.Lock()
	stream := b.streams[id]
	delete(b.streams, id)
	b.mu.Unlock()
	if stream != nil {
		stream.stop()
	}
}

func (b *forwardBridge) shutdown() {
	_ = b.listener.Close()
	b.mu.Lock()
	b.closed = true
	open := make([]*forwardStream, 0, len(b.streams))
	for _, stream := range b.streams {
		open = append(open, stream)
	}
	b.streams = map[uint32]*forwardStream{}
	b.mu.Unlock()
	for _, stream := range open {
		stream.stop()
	}
	b.wait.Wait()
}
