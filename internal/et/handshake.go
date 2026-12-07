package et

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// The connection setup and the recovery exchange are not packets: each message
// is a protobuf behind a little-endian 64-bit length, and nothing in them is
// encrypted. Both are bounded before anything is allocated, because the peer
// has not yet proven it knows the key.
const (
	maxHandshakeProto = 4 << 10
	// maxCatchupProto bounds the replay a peer may announce before it has
	// authenticated a single packet. A session whose replay is larger cannot be
	// resumed; it is cut well below what the server's buffers can hold so that
	// an unauthenticated peer cannot make this client buffer that much.
	maxCatchupProto = 40 << 20
	// sendCatchupProto is the largest replay this client sends: the server
	// accepts what its own buffers can hold, and ours are smaller.
	sendCatchupProto = 144 << 20

	// idleTimeout is how long the handshake and the recovery wait for the peer
	// to make progress. A large replay over a slow link keeps going as long as
	// bytes keep moving.
	idleTimeout = 30 * time.Second
)

var (
	errSessionEnded    = errors.New("et: the server has no such session")
	errLegacyReattach  = errors.New("et: the server does not support session reattach; upgrade etserver")
	errProtocolVersion = errors.New("et: the server speaks another protocol version")
	errTooFarBehind    = errors.New("et: the session is too far behind to be resumed")
)

// idleConn gives every read and write its own deadline, so that a transfer is
// cut when it stalls and not when it is long.
type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(p)
}

func writeProto(w io.Writer, message []byte, limit int) error {
	if len(message) > limit {
		return errors.New("et: message too large")
	}
	buf := make([]byte, 8, 8+len(message))
	binary.LittleEndian.PutUint64(buf, uint64(len(message)))
	_, err := w.Write(append(buf, message...))
	return err
}

func readProto(r io.Reader, limit int) ([]byte, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	length := int64(binary.LittleEndian.Uint64(header[:]))
	if length < 0 || length > int64(limit) {
		return nil, fmt.Errorf("et: invalid message size %d", length)
	}
	var out bytes.Buffer
	if length > 0 {
		// Grow with what arrives, not with what was announced.
		if _, err := io.CopyN(&out, r, length); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

// setup runs the connection handshake over conn. The returned response is
// final, and the challenge it answered is kept for the reset proof.
func (c *Client) setup(conn net.Conn) (*connectResponse, error) {
	request := connectRequest{clientID: c.cfg.ID, version: protocolVersion, supportsChallenge: true, software: "motty"}
	if err := writeProto(conn, request.marshal(), maxHandshakeProto); err != nil {
		return nil, err
	}
	raw, err := readProto(conn, maxHandshakeProto)
	if err != nil {
		return nil, err
	}
	var first connectResponse
	if err := first.unmarshal(raw); err != nil {
		return nil, err
	}
	if !first.hasChallenge {
		// A server without the challenge answers once, and that is final.
		return &first, nil
	}
	if len(first.challenge) != challengeBytes {
		return nil, errors.New("et: invalid authentication challenge")
	}
	if err := writeProto(conn, marshalConnectAuth(connectionProof(c.cfg.Passkey, c.cfg.ID, first.challenge)), maxHandshakeProto); err != nil {
		return nil, err
	}
	if raw, err = readProto(conn, maxHandshakeProto); err != nil {
		return nil, err
	}
	var final connectResponse
	if err := final.unmarshal(raw); err != nil {
		return nil, err
	}
	if final.status == statusNewClient || final.status == statusReturningClient {
		// The success must carry the server's proof of the reset decision, so
		// that a replayed or forged answer cannot steer the recovery.
		if !final.hasResetProof || !verifyResetDecision(final.resetProof, c.cfg.Passkey, c.cfg.ID, first.challenge, final.status, final.resetRequired, final.resetSalt) {
			return nil, errors.New("et: the connection answer has no valid reset proof")
		}
	}
	return &final, nil
}

// statusError turns a refusal into the error the caller reports.
func statusError(response *connectResponse) error {
	switch response.status {
	case statusInvalidKey:
		return errSessionEnded
	case statusMismatchedVersion:
		return errProtocolVersion
	case statusRetryLater:
		return errors.New("et: the server is recovering; retry later")
	}
	if response.errText != "" {
		return fmt.Errorf("et: the server refused the connection: %s", response.errText)
	}
	return fmt.Errorf("et: the server refused the connection (status %d)", response.status)
}

// open dials etserver and runs the handshake. The context bounds only the
// dial; once the socket is up, progress is bounded by the idle timeout, and
// ending the session closes the socket.
func (c *Client) open(dialCtx context.Context) (net.Conn, *connectResponse, error) {
	conn, err := c.cfg.Dial(dialCtx)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(c.ctx, func() { conn.Close() })
	response, err := c.setup(idleConn{conn, idleTimeout})
	if !stop() || err != nil {
		conn.Close()
		if c.ctx.Err() != nil {
			err = ErrClosed
		}
		return nil, nil, err
	}
	return conn, response, nil
}
