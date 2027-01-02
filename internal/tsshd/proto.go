//go:build !js

package tsshd

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/trzsz/quic-go"
)

const (
	clientVersion = "0.1.12"

	protocolVersion      = 4
	protocolCompressZSTD = 2
	protocolSeparateKeys = 3
	protocolStartCommand = 4

	modeQUIC     = "QUIC"
	modeKCP      = "KCP"
	proxyModeTCP = "TCP"

	defaultMTU           = 1400
	clientNonceSize      = 16
	safeToDropPacketLen  = 16
	proxyBufferSize      = 1024 * 1024
	noErrorMsg           = "_TSSHD_NO_ERROR_"
	maxWireMessageLength = 16 << 20
)

var quicConfig = quic.Config{
	HandshakeIdleTimeout: 30 * time.Second,
	MaxIdleTimeout:       365 * 24 * time.Hour,
	EnableDatagrams:      true,
}

type tsshdStream interface {
	io.ReadWriteCloser
	CloseWrite() error
	SetDeadline(t time.Time) error
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
}

type quicStream struct {
	*quic.Stream
	conn *quic.Conn
}

func (s *quicStream) LocalAddr() net.Addr  { return s.conn.LocalAddr() }
func (s *quicStream) RemoteAddr() net.Addr { return s.conn.RemoteAddr() }

func (s *quicStream) CloseWrite() error {
	return s.Stream.Close()
}

func (s *quicStream) Close() error {
	s.CancelRead(0)
	s.CancelWrite(0)
	return nil
}

type errorMessage struct {
	Code ErrCode `json:",omitempty"`
	Msg  string  `json:",omitempty"`
}

type debugMessage struct {
	Msg  string `json:",omitempty"`
	Time int64  `json:",omitempty"`
}

type busMessage struct {
	ClientVer        string        `json:",omitempty"`
	ProtoVer         int           `json:",omitempty"`
	AliveTimeout     time.Duration `json:",omitempty"`
	IntervalTime     time.Duration `json:",omitempty"`
	HeartbeatTimeout time.Duration `json:",omitempty"`
	SessionName      string        `json:",omitempty"`
}

type busResponse struct {
	errorMessage
	NextSessionID uint64 `json:",omitempty"`
}

func (d *busResponse) getErrorMessage() *errorMessage { return &d.errorMessage }

type startMessage struct {
	ID          uint64            `json:",omitempty"`
	Pty         bool              `json:",omitempty"`
	Shell       bool              `json:",omitempty"`
	Command     string            `json:",omitempty"`
	Name        string            `json:",omitempty"`
	Args        []string          `json:",omitempty"`
	Cols        int               `json:",omitempty"`
	Rows        int               `json:",omitempty"`
	Envs        map[string]string `json:",omitempty"`
	Subs        string            `json:",omitempty"`
	Compression string            `json:",omitempty"`
}

type exitMessage struct {
	ID       uint64 `json:",omitempty"`
	ExitCode int    `json:",omitempty"`
}

type quitMessage struct {
	Msg string `json:",omitempty"`
}

type aliveMessage struct {
	Time int64 `json:",omitempty"`
}

type resizeMessage struct {
	ID     uint64 `json:",omitempty"`
	Cols   int    `json:",omitempty"`
	Rows   int    `json:",omitempty"`
	Redraw bool   `json:",omitempty"`
	Marker []byte `json:",omitempty"`
}

type stderrMessage struct {
	ID uint64 `json:",omitempty"`
}

type dialMessage struct {
	Net     string        `json:",omitempty"`
	Addr    string        `json:",omitempty"`
	Timeout time.Duration `json:",omitempty"`
}

type dialResponse struct {
	errorMessage
	RemoteAddr *net.TCPAddr `json:",omitempty"`
}

func (d *dialResponse) getErrorMessage() *errorMessage { return &d.errorMessage }

type listenMessage struct {
	Net  string `json:",omitempty"`
	Addr string `json:",omitempty"`
}

type acceptMessage struct {
	ID uint64 `json:",omitempty"`
}

type discardMessage struct {
	DiscardMarker        []byte `json:",omitempty"`
	DiscardedInput       []byte `json:",omitempty"`
	DiscardedOutputLines uint64 `json:",omitempty"`
	DiscardedOutputBytes uint64 `json:",omitempty"`
}

type errorResponder interface {
	getErrorMessage() *errorMessage
}

func writeAll(dst io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := dst.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func sendCommand(w io.Writer, command string) error {
	if len(command) == 0 {
		return errors.New("tsshd: empty command")
	}
	if len(command) > 255 {
		return fmt.Errorf("tsshd: command too long: %s", command)
	}
	buf := make([]byte, 1+len(command))
	buf[0] = byte(len(command))
	copy(buf[1:], command)
	return writeAll(w, buf)
}

func recvCommand(r io.Reader) (string, error) {
	var lenBuf [1]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return "", err
	}
	cmd := make([]byte, lenBuf[0])
	if _, err := io.ReadFull(r, cmd); err != nil {
		return "", err
	}
	return string(cmd), nil
}

func sendMessage(w io.Writer, msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	buf := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(payload)))
	copy(buf[4:], payload)
	return writeAll(w, buf)
}

func recvMessage(r io.Reader, msg any) error {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(lenBuf[:])
	if size > maxWireMessageLength {
		return fmt.Errorf("tsshd: message too large (%d bytes)", size)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return err
	}
	if msg == nil {
		return nil
	}
	return json.Unmarshal(payload, msg)
}

func sendCommandAndMessage(w io.Writer, command string, msg any) error {
	if len(command) == 0 {
		return errors.New("tsshd: empty command")
	}
	if len(command) > 255 {
		return fmt.Errorf("tsshd: command too long: %s", command)
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	buf := make([]byte, 1+len(command)+4+len(payload))
	buf[0] = byte(len(command))
	copy(buf[1:], command)
	binary.BigEndian.PutUint32(buf[1+len(command):], uint32(len(payload)))
	copy(buf[1+len(command)+4:], payload)
	return writeAll(w, buf)
}

func recvError(r io.Reader) error {
	var errMsg errorMessage
	if err := recvMessage(r, &errMsg); err != nil {
		return err
	}
	if errMsg.Msg != noErrorMsg {
		return &Error{Code: errMsg.Code, Msg: errMsg.Msg}
	}
	return nil
}

func recvResponse(r io.Reader, resp errorResponder) error {
	if err := recvMessage(r, resp); err != nil {
		return err
	}
	if errMsg := resp.getErrorMessage(); errMsg.Msg != noErrorMsg {
		return &Error{Code: errMsg.Code, Msg: errMsg.Msg}
	}
	return nil
}

type version [3]uint64

func parseVersion(raw string) (version, error) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 {
		return version{}, fmt.Errorf("tsshd: invalid server version %q", raw)
	}
	var v version
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return version{}, fmt.Errorf("tsshd: invalid server version %q", raw)
		}
		v[i] = n
	}
	return v, nil
}

func (v version) lessThan(other version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] < other[i]
		}
	}
	return false
}
