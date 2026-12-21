// Package websession carries the browser workbench's SSH sessions over one
// byte stream (a WebSocket on the relay) to a server-side session service.
//
// The stream is framed so JSON requests, responses and events share it with
// terminal and network bytes. The browser keeps the workbench UI; the relay
// owns sshconn, SFTP and forwarding (ADR 0042).
package websession

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// Frame kinds on the session stream.
const (
	frameJSON byte = 1
	frameData byte = 2
)

// maxFrameBytes bounds one frame so a corrupt or hostile peer cannot make the
// other side allocate unboundedly.
const maxFrameBytes = 4 << 20

// Envelope is one JSON request, response or event on the session stream.
type Envelope struct {
	// ID matches a request to its response; zero for a fire-and-forget request
	// and for events.
	ID uint64 `json:"id,omitempty"`
	// Op names a request ("connect", "open_shell", "sftp_read", ...) or a
	// control message that expects no response.
	Op string `json:"op,omitempty"`
	// Args is the request's operation-specific payload.
	Args json.RawMessage `json:"args,omitempty"`
	// Result is a response's operation-specific payload.
	Result json.RawMessage `json:"result,omitempty"`
	// Error is set when the request failed.
	Error *WireError `json:"error,omitempty"`
	// Event names a server-pushed event; Data is its payload.
	Event string          `json:"event,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// WireError is an error carried across the session protocol.
type WireError struct {
	Message string `json:"message"`
	// Kind names a known sshconn sentinel so errors.Is keeps working on the
	// browser side.
	Kind string `json:"kind,omitempty"`
}

// Error makes WireError satisfy error for callers that only need the text.
func (e *WireError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Error code names. They are part of the wire protocol.
const (
	errCanceled               = "canceled"
	errHostKeyRejected        = "host_key_rejected"
	errHostKeyChanged         = "host_key_changed"
	errAuthFailed             = "auth_failed"
	errDisconnected           = "disconnected"
	errKeepAliveTimeout       = "keepalive_timeout"
	errHandshakeTimeout       = "handshake_timeout"
	errTooManyAuth            = "too_many_auth_attempts"
	errInteractiveOnly        = "interactive_only"
	errCommandTooLarge        = "command_output_too_large"
	errCommandRefused         = "command_refused"
	errIntegrationUnavailable = "integration_unavailable"
	errIntegrationUnsupported = "integration_unsupported"
	errUserRCTooLarge         = "user_rc_too_large"
	errUserRCInvalid          = "user_rc_invalid"
	errEOF                    = "io_eof"
	errNotExist               = "os_not_exist"
	errPermission             = "os_permission"
	errExist                  = "os_exist"
)

// SentinelForKind returns the sshconn error a wire error kind stands for.
func SentinelForKind(kind string) error {
	switch kind {
	case errCanceled:
		return sshconnCanceled
	case errHostKeyRejected:
		return sshconnHostKeyRejected
	case errHostKeyChanged:
		return sshconnHostKeyChanged
	case errAuthFailed:
		return sshconnAuthFailed
	case errDisconnected:
		return sshconnDisconnected
	case errKeepAliveTimeout:
		return sshconnKeepAliveTimeout
	case errHandshakeTimeout:
		return sshconnHandshakeTimeout
	case errTooManyAuth:
		return sshconnTooManyAuthAttempts
	case errInteractiveOnly:
		return sshconnInteractiveOnly
	case errCommandTooLarge:
		return sshconnCommandOutputTooLarge
	case errCommandRefused:
		return sshconnCommandRefused
	case errIntegrationUnavailable:
		return sshconnIntegrationUnavailable
	case errIntegrationUnsupported:
		return sshconnIntegrationUnsupported
	case errUserRCTooLarge:
		return sshconnUserRCTooLarge
	case errUserRCInvalid:
		return sshconnUserRCInvalid
	case errEOF:
		return io.EOF
	case errNotExist:
		return os.ErrNotExist
	case errPermission:
		return os.ErrPermission
	case errExist:
		return os.ErrExist
	}
	return nil
}

// remoteError keeps the original message and unwraps to the known sentinel.
type remoteError struct {
	message  string
	sentinel error
}

func (e remoteError) Error() string {
	return e.message
}

func (e remoteError) Unwrap() error {
	if e.sentinel == nil {
		return nil
	}
	return e.sentinel
}

// DecodeError reconstructs an error from the wire.
func DecodeError(e *WireError) error {
	if e == nil {
		return nil
	}
	if sentinel := SentinelForKind(e.Kind); sentinel != nil {
		return remoteError{message: e.Message, sentinel: sentinel}
	}
	return errors.New(e.Message)
}

// Framer reads and writes length-prefixed frames over one stream. Writes are
// serialized so several goroutines may send stream bytes and JSON messages.
type Framer struct {
	rw io.ReadWriter

	mu     sync.Mutex
	reader *frameReader
}

// NewFramer wraps rw (usually a WebSocket byte stream).
func NewFramer(rw io.ReadWriter) *Framer {
	return &Framer{rw: rw}
}

// WriteJSON writes one envelope.
func (f *Framer) WriteJSON(envelope Envelope) error {
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	return f.writeFrame(frameJSON, payload)
}

// WriteData writes stream bytes for stream id. An empty payload is a no-op.
func (f *Framer) WriteData(id uint32, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	payload := make([]byte, 4+len(data))
	binary.BigEndian.PutUint32(payload[:4], id)
	copy(payload[4:], data)
	return f.writeFrame(frameData, payload)
}

func (f *Framer) writeFrame(kind byte, payload []byte) error {
	if len(payload) > maxFrameBytes {
		return fmt.Errorf("websession: frame of %d bytes exceeds the limit", len(payload))
	}
	header := make([]byte, 5+len(payload))
	header[0] = kind
	binary.BigEndian.PutUint32(header[1:5], uint32(len(payload)))
	copy(header[5:], payload)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.rw.Write(header)
	return err
}

// ReadFrame reads the next JSON envelope or stream data frame. Stream data
// frames call onData with the stream id and bytes. The returned Envelope is
// zero for a data frame. onData must not block the reader for long; a slow
// consumer should copy the bytes.
func (f *Framer) ReadFrame(onData func(id uint32, data []byte)) (Envelope, error) {
	if f.reader == nil {
		f.reader = &frameReader{r: f.rw}
	}
	kind, payload, err := f.reader.read()
	if err != nil {
		return Envelope{}, err
	}
	switch kind {
	case frameJSON:
		var envelope Envelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return Envelope{}, fmt.Errorf("websession: bad envelope: %w", err)
		}
		return envelope, nil
	case frameData:
		if len(payload) < 4 {
			return Envelope{}, errors.New("websession: short data frame")
		}
		id := binary.BigEndian.Uint32(payload[:4])
		if onData != nil {
			onData(id, payload[4:])
		}
		return Envelope{}, nil
	default:
		return Envelope{}, fmt.Errorf("websession: unknown frame kind %d", kind)
	}
}

type frameReader struct {
	r   io.Reader
	buf []byte
}

func (f *frameReader) read() (byte, []byte, error) {
	header := make([]byte, 5)
	if _, err := io.ReadFull(f.r, header); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[1:5])
	if length > maxFrameBytes {
		return 0, nil, fmt.Errorf("websession: frame of %d bytes exceeds the limit", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(f.r, payload); err != nil {
		return 0, nil, err
	}
	return header[0], payload, nil
}
