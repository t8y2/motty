package sftpclient

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/pkg/sftp"
)

type closeErrWriter struct {
	err error
}

func (writer closeErrWriter) Write(p []byte) (int, error) { return len(p), nil }
func (writer closeErrWriter) Close() error                { return writer.err }

// sftpVersionReader answers the SFTP client handshake with protocol version 3
// and then ends, as a server that closes the channel right after its last reply.
func sftpVersionReader() io.Reader {
	payload := []byte{2, 0, 0, 0, 3}
	var packet bytes.Buffer
	_ = binary.Write(&packet, binary.BigEndian, uint32(len(payload)))
	packet.Write(payload)
	return bytes.NewReader(packet.Bytes())
}

func TestRemoteCloseTreatsEOFAsACleanSessionEnd(t *testing.T) {
	opened, err := sftp.NewClientPipe(sftpVersionReader(), closeErrWriter{err: io.EOF})
	if err != nil {
		t.Fatal(err)
	}
	client := remote{Client: opened}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() = %v, want nil: a channel that already ended is a clean close", err)
	}
}

func TestRemoteCloseKeepsOtherErrors(t *testing.T) {
	boom := errors.New("write failed")
	opened, err := sftp.NewClientPipe(sftpVersionReader(), closeErrWriter{err: boom})
	if err != nil {
		t.Fatal(err)
	}
	client := remote{Client: opened}
	if err := client.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close() = %v, want %v", err, boom)
	}
}

type sessionCloseResult struct {
	err error
}

func (session sessionCloseResult) Close() error { return session.err }

func TestSudoRemoteCloseTreatsEOFAsACleanSessionEnd(t *testing.T) {
	opened, err := sftp.NewClientPipe(sftpVersionReader(), closeErrWriter{})
	if err != nil {
		t.Fatal(err)
	}
	client := sudoRemote{remote: remote{Client: opened}, session: sessionCloseResult{err: io.EOF}}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() = %v, want nil: a privileged session that already ended is a clean close", err)
	}
}

func TestSudoRemoteCloseKeepsOtherSessionErrors(t *testing.T) {
	boom := errors.New("session close failed")
	opened, err := sftp.NewClientPipe(sftpVersionReader(), closeErrWriter{})
	if err != nil {
		t.Fatal(err)
	}
	client := sudoRemote{remote: remote{Client: opened}, session: sessionCloseResult{err: boom}}
	if err := client.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close() = %v, want %v", err, boom)
	}
}
