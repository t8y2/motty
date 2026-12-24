package sftpclient

import (
	"bufio"
	"encoding/binary"
	"io"
	"math"

	"github.com/pkg/sftp"
)

// unreportedID is the UID and the GID of a file whose owner the server leaves
// out of its reply. It is (uid_t)-1, which no account can have.
const unreportedID = math.MaxUint32

// newClientPipe is sftp.NewClientPipe for a client that can tell a file of root
// from one whose owner the server does not report. The library reads a missing
// owner as 0:0 and drops the flag that says it was missing.
func newClientPipe(replies io.Reader, requests io.WriteCloser) (*sftp.Client, error) {
	return sftp.NewClientPipe(&ownerReader{replies: bufio.NewReader(replies)}, requests)
}

// ownerReader passes on a server's replies, and adds unreportedID to the ones
// that describe a single path without its owner. The entries of a listing stay
// as they are: an upload asks about the path before it relies on one.
type ownerReader struct {
	replies *bufio.Reader
	start   []byte // a rewritten start of the packet, which comes before rest
	rest    int    // how much of the packet is still in replies
}

func (reader *ownerReader) Read(buffer []byte) (int, error) {
	if len(reader.start) == 0 && reader.rest == 0 {
		if err := reader.next(); err != nil {
			return 0, err
		}
	}
	if len(reader.start) > 0 {
		n := copy(buffer, reader.start)
		reader.start = reader.start[n:]
		return n, nil
	}
	n, err := reader.replies.Read(buffer[:min(len(buffer), reader.rest)])
	reader.rest -= n
	return n, err
}

// next starts on the packet that follows: its length, type and request id, and
// for a description the flags of the attributes it has, which come in the order
// size, owner and the rest. A packet that is cut short, or is not one at all, is
// left for the library to refuse.
func (reader *ownerReader) next() error {
	const (
		longest   = 256 << 10 // the library reads nothing after a longer length
		attrs     = 105
		hasSize   = 1
		hasOwner  = 2
		flagsAt   = 4 + 1 + 4
		firstAttr = flagsAt + 4
	)
	packet, err := reader.replies.Peek(4)
	if len(packet) == 0 {
		return err
	}
	reader.rest = 4
	if len(packet) < 4 {
		return nil
	}
	length := binary.BigEndian.Uint32(packet)
	if length > longest {
		return nil
	}
	reader.rest += int(length)
	if reader.rest < firstAttr {
		return nil
	}
	if packet, err = reader.replies.Peek(firstAttr); err != nil || packet[4] != attrs {
		return nil
	}
	flags, owner := binary.BigEndian.Uint32(packet[flagsAt:]), firstAttr
	if flags&hasSize != 0 {
		owner += 8
	}
	if flags&hasOwner != 0 || reader.rest < owner {
		return nil
	}
	if packet, err = reader.replies.Peek(owner); err != nil {
		return nil
	}
	start := binary.BigEndian.AppendUint32(nil, length+8)
	start = append(start, packet[4:flagsAt]...)
	start = binary.BigEndian.AppendUint32(start, flags|hasOwner)
	start = append(start, packet[firstAttr:]...)
	start = binary.BigEndian.AppendUint32(start, unreportedID)
	reader.start = binary.BigEndian.AppendUint32(start, unreportedID)
	reader.rest -= owner
	_, err = reader.replies.Discard(owner)
	return err
}
