//go:build js && wasm

package websession

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/wsconn"
)

// StreamHandler receives bytes for one data stream and its end. Data callbacks
// run on the WebSocket reader; they must not block it for long.
type StreamHandler struct {
	Data func([]byte)
	Done func(*WireError)
}

// Client is the browser half of one session stream. It multiplexes JSON
// requests, events and byte streams over a single WebSocket.
type Client struct {
	stream *wsconn.Conn
	framer *Framer

	nextID atomic.Uint64

	mu           sync.Mutex
	closed       bool
	err          error
	pending      map[uint64]chan Envelope
	handlers     map[uint32]StreamHandler
	pendingData  map[uint32][][]byte
	pendingDone  map[uint32]*WireError
	eventHandler func(string, json.RawMessage)

	done      chan struct{}
	closeOnce sync.Once
}

// Connect opens url and returns a client reading its frames. The underlying
// WebSocket is dialed the way the spike's TCP relay dials its streams.
func Connect(url string, openTimeout time.Duration) (*Client, error) {
	stream, err := wsconn.Dial(url, openTimeout)
	if err != nil {
		return nil, err
	}
	client := &Client{
		stream:      stream,
		framer:      NewFramer(stream),
		pending:     map[uint64]chan Envelope{},
		handlers:    map[uint32]StreamHandler{},
		pendingData: map[uint32][][]byte{},
		pendingDone: map[uint32]*WireError{},
		done:        make(chan struct{}),
	}
	go client.readLoop()
	return client, nil
}

// SetEventHandler installs the callback for connection events (status, shell
// exit, accepted listener connections).
func (client *Client) SetEventHandler(fn func(string, json.RawMessage)) {
	client.mu.Lock()
	client.eventHandler = fn
	client.mu.Unlock()
}

// Done is closed when the stream ends.
func (client *Client) Done() <-chan struct{} { return client.done }

// Err reports why the stream ended.
func (client *Client) Err() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.err
}

// Close ends the stream.
func (client *Client) Close() error {
	var err error
	client.closeOnce.Do(func() {
		err = client.stream.Close()
		client.fail(io.EOF)
	})
	return err
}

func (client *Client) fail(err error) {
	client.mu.Lock()
	if client.closed {
		client.mu.Unlock()
		return
	}
	client.closed = true
	client.err = err
	pending := client.pending
	client.pending = map[uint64]chan Envelope{}
	handlers := client.handlers
	client.handlers = map[uint32]StreamHandler{}
	client.mu.Unlock()

	wire := EncodeError(err)
	for _, ch := range pending {
		ch <- Envelope{Error: wire}
	}
	for _, handler := range handlers {
		if handler.Done != nil {
			handler.Done(wire)
		}
	}
	close(client.done)
}

func (client *Client) readLoop() {
	for {
		envelope, err := client.framer.ReadFrame(client.onData)
		if err != nil {
			client.fail(err)
			return
		}
		switch {
		case envelope.Event == EventStreamDone:
			var event StreamDoneEvent
			if json.Unmarshal(envelope.Data, &event) != nil {
				continue
			}
			client.mu.Lock()
			handler, ok := client.handlers[event.Stream]
			if ok {
				delete(client.handlers, event.Stream)
			} else {
				client.pendingDone[event.Stream] = event.Error
			}
			eventHandler := client.eventHandler
			client.mu.Unlock()
			if ok {
				if handler.Done != nil {
					handler.Done(event.Error)
				}
				continue
			}
			// The id may name a listener rather than a stream. Tell the event
			// handler too; a future RegisterStream still sees the buffered done.
			if eventHandler != nil {
				eventHandler(envelope.Event, envelope.Data)
			}
		case envelope.Event != "":
			client.mu.Lock()
			eventHandler := client.eventHandler
			client.mu.Unlock()
			if eventHandler != nil {
				eventHandler(envelope.Event, envelope.Data)
			}
		case envelope.ID != 0:
			client.mu.Lock()
			ch := client.pending[envelope.ID]
			delete(client.pending, envelope.ID)
			client.mu.Unlock()
			if ch != nil {
				ch <- envelope
			}
		}
	}
}

func (client *Client) onData(id uint32, data []byte) {
	client.mu.Lock()
	handler, ok := client.handlers[id]
	if !ok {
		client.pendingData[id] = append(client.pendingData[id], append([]byte(nil), data...))
	}
	client.mu.Unlock()
	if ok && handler.Data != nil {
		handler.Data(data)
	}
}

// RegisterStream routes stream bytes to handler. Bytes and the end event that
// arrived before registration are delivered in order.
func (client *Client) RegisterStream(id uint32, handler StreamHandler) {
	client.mu.Lock()
	if client.closed {
		err := client.err
		client.mu.Unlock()
		if handler.Done != nil {
			handler.Done(EncodeError(err))
		}
		return
	}
	client.handlers[id] = handler
	pending := client.pendingData[id]
	delete(client.pendingData, id)
	pendingErr, done := client.pendingDone[id]
	if done {
		delete(client.pendingDone, id)
	}
	client.mu.Unlock()
	for _, chunk := range pending {
		if handler.Data != nil {
			handler.Data(chunk)
		}
	}
	if done && handler.Done != nil {
		handler.Done(pendingErr)
	}
}

// UnregisterStream stops routing stream bytes to a handler.
func (client *Client) UnregisterStream(id uint32) {
	client.mu.Lock()
	delete(client.handlers, id)
	delete(client.pendingData, id)
	delete(client.pendingDone, id)
	client.mu.Unlock()
}

// Call sends one request and waits for its response. result may be returned
// together with err when the server attached a partial result.
func (client *Client) Call(ctx context.Context, op string, args any) (json.RawMessage, error) {
	var payload []byte
	if args != nil {
		var err error
		payload, err = json.Marshal(args)
		if err != nil {
			return nil, err
		}
	}
	id := client.nextID.Add(1)
	reply := make(chan Envelope, 1)
	client.mu.Lock()
	if client.closed {
		err := client.err
		client.mu.Unlock()
		if err == nil {
			err = io.EOF
		}
		return nil, err
	}
	client.pending[id] = reply
	client.mu.Unlock()
	if err := client.framer.WriteJSON(Envelope{ID: id, Op: op, Args: payload}); err != nil {
		client.mu.Lock()
		delete(client.pending, id)
		client.mu.Unlock()
		return nil, err
	}
	select {
	case envelope := <-reply:
		var resultErr error
		if envelope.Error != nil {
			resultErr = DecodeError(envelope.Error)
		}
		return envelope.Result, resultErr
	case <-ctx.Done():
		client.mu.Lock()
		delete(client.pending, id)
		client.mu.Unlock()
		return nil, ctx.Err()
	case <-client.done:
		client.mu.Lock()
		delete(client.pending, id)
		err := client.err
		client.mu.Unlock()
		if err == nil {
			err = io.EOF
		}
		return nil, err
	}
}

// Send writes a fire-and-forget operation.
func (client *Client) Send(op string, args any) {
	var payload []byte
	if args != nil {
		var err error
		payload, err = json.Marshal(args)
		if err != nil {
			return
		}
	}
	client.mu.Lock()
	closed := client.closed
	client.mu.Unlock()
	if closed {
		return
	}
	_ = client.framer.WriteJSON(Envelope{Op: op, Args: payload})
}

// SendData writes stream bytes for id.
func (client *Client) SendData(id uint32, data []byte) {
	client.mu.Lock()
	closed := client.closed
	client.mu.Unlock()
	if closed {
		return
	}
	_ = client.framer.WriteData(id, data)
}

// DecodeResult unmarshals a response result into target.
func DecodeResult(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return errors.New("websession: empty result")
	}
	return json.Unmarshal(raw, target)
}
