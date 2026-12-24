package sftpclient

import (
	"bufio"
	"encoding/binary"
	"io"
	"math"
	"os"

	"github.com/pkg/sftp"
)

// unreportedID is the UID and the GID of a file whose owner the server leaves
// out of its reply. It is (uid_t)-1, which no account can have.
const unreportedID = math.MaxUint32

// reportedOwner is the owner in a server's description of a file. It is nil when
// the server left it out, and on a remote whose files have no numeric owner.
func reportedOwner(info os.FileInfo) *sftp.FileStat {
	owner, _ := info.Sys().(*sftp.FileStat)
	if owner == nil || owner.UID == unreportedID || owner.GID == unreportedID {
		return nil
	}
	return owner
}

// newClientPipe is sftp.NewClientPipe for a client that can tell a file of root
// from one whose owner the server does not report. The library reads a missing
// owner as 0:0 and drops the flag that says it was missing.
func newClientPipe(replies io.Reader, requests io.WriteCloser) (*sftp.Client, error) {
	return sftp.NewClientPipe(&ownerReader{replies: bufio.NewReader(replies)}, requests)
}

// ownerReader passes on a server's replies, and adds unreportedID to every
// description of a file that has no owner. A packet that is cut short, or is not
// one at all, is left for the library to refuse.
type ownerReader struct {
	replies *bufio.Reader
	start   []byte // a packet that was read as a whole, which comes before rest
	rest    int    // how much of the current packet is still in replies
}

const (
	sftpNames = 104 // the reply to a listing
	sftpAttrs = 105 // and to a question about one path

	longestReply = 256 << 10 // the library reads nothing after a longer length
)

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

func (reader *ownerReader) next() error {
	head, err := reader.replies.Peek(4)
	if len(head) == 0 {
		return err
	}
	reader.rest = len(head)
	if len(head) < 4 {
		return nil
	}
	length := binary.BigEndian.Uint32(head)
	if length == 0 || length > longestReply {
		return nil
	}
	reader.rest += int(length)
	if head, err = reader.replies.Peek(5); err != nil || head[4] != sftpNames && head[4] != sftpAttrs {
		return nil
	}
	packet := make([]byte, reader.rest)
	n, err := io.ReadFull(reader.replies, packet)
	reader.start, reader.rest = packet[:n], 0
	if err == nil {
		reader.start = markOwners(packet)
	}
	return nil
}

// markOwners adds unreportedID to the descriptions in a reply that have no
// owner. A reply it cannot make sense of stays as it is.
func markOwners(packet []byte) []byte {
	const (
		hasSize, hasOwner, hasMode, hasTimes = 1, 2, 4, 8

		hasMore = 1 << 31
	)
	at, bad := 4+1+4, len(packet) < 4+1+4 // past the length, the type and the request id
	skip := func(n uint32) {
		if bad = bad || uint32(len(packet)-at) < n; !bad {
			at += int(n)
		}
	}
	number := func() uint32 {
		if skip(4); bad {
			return 0
		}
		return binary.BigEndian.Uint32(packet[at-4:])
	}
	listing, count := packet[4] == sftpNames, uint32(1)
	if listing {
		count = number()
	}
	var marked []byte
	copied := 0
	for ; count > 0 && !bad; count-- {
		if listing {
			skip(number()) // the name
			skip(number()) // and the line ls would print for it
		}
		flags, values := number(), at
		if flags&hasSize != 0 {
			skip(8)
		}
		if flags&hasOwner != 0 {
			skip(8)
		} else if !bad {
			marked = append(marked, packet[copied:values-4]...)
			marked = binary.BigEndian.AppendUint32(marked, flags|hasOwner)
			marked = append(marked, packet[values:at]...)
			marked = binary.BigEndian.AppendUint32(marked, unreportedID)
			marked = binary.BigEndian.AppendUint32(marked, unreportedID)
			copied = at
		}
		if flags&hasMode != 0 {
			skip(4)
		}
		if flags&hasTimes != 0 {
			skip(8)
		}
		if flags&hasMore != 0 {
			for pairs := number(); pairs > 0 && !bad; pairs-- {
				skip(number())
				skip(number())
			}
		}
	}
	marked = append(marked, packet[copied:]...)
	if bad || len(marked)-4 > longestReply {
		return packet
	}
	binary.BigEndian.PutUint32(marked, uint32(len(marked)-4))
	return marked
}
