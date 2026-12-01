package et

import (
	"encoding/binary"
	"errors"
)

// The messages of the Eternal Terminal wire protocol, hand-encoded: they are a
// dozen small proto2 messages, and a generated runtime would be the only
// reflection-based code in the binary. Unknown fields are skipped, so a newer
// server that adds fields still talks to this client.

const (
	wireVarint = 0
	wire64     = 1
	wireBytes  = 2
	wire32     = 5
)

var errTruncated = errors.New("et: truncated protobuf message")

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendUint(b []byte, field int, v uint64) []byte {
	b = appendVarint(b, uint64(field)<<3|wireVarint)
	return appendVarint(b, v)
}

func appendBool(b []byte, field int, v bool) []byte {
	if v {
		return appendUint(b, field, 1)
	}
	return appendUint(b, field, 0)
}

func appendBytes(b []byte, field int, data []byte) []byte {
	b = appendVarint(b, uint64(field)<<3|wireBytes)
	b = appendVarint(b, uint64(len(data)))
	return append(b, data...)
}

func appendString(b []byte, field int, s string) []byte {
	b = appendVarint(b, uint64(field)<<3|wireBytes)
	b = appendVarint(b, uint64(len(s)))
	return append(b, s...)
}

// walk calls visit with each field of a message. value is the varint of a
// varint field and data the payload of a length-delimited one.
func walk(b []byte, visit func(field int, value uint64, data []byte)) error {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return errTruncated
		}
		b = b[n:]
		field, wtype := int(tag>>3), int(tag&7)
		switch wtype {
		case wireVarint:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errTruncated
			}
			b = b[n:]
			visit(field, v, nil)
		case wireBytes:
			length, n := binary.Uvarint(b)
			if n <= 0 || length > uint64(len(b)-n) {
				return errTruncated
			}
			visit(field, 0, b[n:n+int(length)])
			b = b[n+int(length):]
		case wire64:
			if len(b) < 8 {
				return errTruncated
			}
			b = b[8:]
		case wire32:
			if len(b) < 4 {
				return errTruncated
			}
			b = b[4:]
		default:
			return errors.New("et: unsupported protobuf wire type")
		}
	}
	return nil
}

// Handshake statuses (ET.proto ConnectStatus).
const (
	statusNewClient         = 1
	statusReturningClient   = 2
	statusInvalidKey        = 3
	statusMismatchedVersion = 4
	statusRetryLater        = 5
)

type connectRequest struct {
	clientID          string
	version           int
	supportsChallenge bool
	software          string
}

func (m connectRequest) marshal() []byte {
	b := appendString(nil, 1, m.clientID)
	b = appendUint(b, 2, uint64(m.version))
	b = appendBool(b, 3, false) // resetIntent: this client never attaches to a saved session
	b = appendBool(b, 4, m.supportsChallenge)
	return appendString(b, 5, m.software)
}

type connectResponse struct {
	status        int
	errText       string
	challenge     []byte
	hasChallenge  bool
	resetRequired bool
	resetProof    []byte
	hasResetProof bool
	resetSalt     []byte
}

func (m *connectResponse) unmarshal(b []byte) error {
	*m = connectResponse{}
	return walk(b, func(field int, v uint64, data []byte) {
		switch field {
		case 1:
			m.status = int(v)
		case 2:
			m.errText = string(data)
		case 3:
			m.challenge, m.hasChallenge = append([]byte(nil), data...), true
		case 4:
			m.resetRequired = v != 0
		case 5:
			m.resetProof, m.hasResetProof = append([]byte(nil), data...), true
		case 6:
			m.resetSalt = append([]byte(nil), data...)
		}
	})
}

func marshalConnectAuth(proof []byte) []byte { return appendBytes(nil, 1, proof) }

type sequenceHeader struct {
	sequence int64
	reset    bool
	salt     []byte
}

func (m sequenceHeader) marshal() []byte {
	b := appendUint(nil, 1, uint64(m.sequence))
	if m.reset {
		b = appendBool(b, 2, true)
		b = appendBytes(b, 3, m.salt)
	}
	return b
}

func (m *sequenceHeader) unmarshal(b []byte) error {
	*m = sequenceHeader{}
	return walk(b, func(field int, v uint64, data []byte) {
		switch field {
		case 1:
			m.sequence = int64(int32(v))
		case 2:
			m.reset = v != 0
		case 3:
			m.salt = append([]byte(nil), data...)
		}
	})
}

func marshalCatchup(entries [][]byte) []byte {
	size := 0
	for _, entry := range entries {
		size += len(entry) + 6
	}
	b := make([]byte, 0, size)
	for _, entry := range entries {
		b = appendBytes(b, 1, entry)
	}
	return b
}

func unmarshalCatchup(b []byte) ([][]byte, error) {
	var entries [][]byte
	err := walk(b, func(field int, _ uint64, data []byte) {
		if field == 1 {
			entries = append(entries, data)
		}
	})
	return entries, err
}

// Packet types, shared by the connection setup (ET.proto) and the terminal
// session (ETerminal.proto).
const (
	packetKeepAlive        = 0
	packetTerminalBuffer   = 1
	packetTerminalInfo     = 2
	packetInitialResponse  = 252
	packetInitialPayload   = 253
	infoKillSession        = 1
	killCommandVersion     = 1
	sessionKilledAck       = "ET_SESSION_KILLED_V1"
	fieldInfoRow           = 2
	fieldInfoColumn        = 3
	fieldInfoWidth         = 4
	fieldInfoHeight        = 5
	fieldInfoCommand       = 6
	fieldInfoCommandVer    = 7
	fieldPayloadEnv        = 3
	fieldBufferData        = 1
	fieldInitialRespError  = 1
	fieldEnvironmentKey    = 1
	fieldEnvironmentValue  = 2
	fieldBufferIsStderr    = 2
	fieldPayloadSupportsXS = 6
)

// Environment is one variable the server sets for the remote shell.
type Environment struct{ Name, Value string }

func marshalInitialPayload(env []Environment) []byte {
	var b []byte
	for _, variable := range env {
		entry := appendString(nil, fieldEnvironmentKey, variable.Name)
		entry = appendString(entry, fieldEnvironmentValue, variable.Value)
		b = appendBytes(b, fieldPayloadEnv, entry)
	}
	return b
}

func parseInitialResponse(b []byte) (string, error) {
	var text string
	err := walk(b, func(field int, _ uint64, data []byte) {
		if field == fieldInitialRespError {
			text = string(data)
		}
	})
	return text, err
}

func marshalTerminalBuffer(data []byte) []byte { return appendBytes(nil, fieldBufferData, data) }

func parseTerminalBuffer(b []byte) ([]byte, error) {
	var out []byte
	err := walk(b, func(field int, _ uint64, data []byte) {
		if field == fieldBufferData {
			out = data
		}
	})
	return out, err
}

// Size is a terminal's size as ET carries it: the grid in cells and the text
// area in device pixels.
type Size struct{ Cols, Rows, Width, Height int }

func marshalTerminalInfo(size Size) []byte {
	b := appendUint(nil, fieldInfoRow, uint64(size.Rows))
	b = appendUint(b, fieldInfoColumn, uint64(size.Cols))
	b = appendUint(b, fieldInfoWidth, uint64(size.Width))
	return appendUint(b, fieldInfoHeight, uint64(size.Height))
}

func marshalKillSession() []byte {
	b := appendUint(nil, fieldInfoCommand, infoKillSession)
	return appendUint(b, fieldInfoCommandVer, killCommandVersion)
}
