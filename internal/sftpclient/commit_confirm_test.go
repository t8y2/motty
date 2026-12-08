package sftpclient

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// renameReplyProxy wraps the server's end of an SFTP pipe and simulates an
// audit gateway that mishandles the rename committing an upload: it can lose
// the server's reply after the rename took effect, or never pass the rename
// through so the server never executes it.
type renameReplyProxy struct {
	net.Conn

	dropRequest bool // never forward the client's rename; the server never runs it
	loseReply   bool // let the server execute the rename, then lose its reply

	mu        sync.Mutex
	clientBuf []byte // client→server bytes awaiting parsing
	serverBuf []byte // server→client bytes awaiting parsing
	outQueue  []byte // parsed client bytes to hand to the server
	renameIDs map[uint32]bool

	writeMu     sync.Mutex
	lostReplies atomic.Int32
}

func newRenameReplyProxy(conn net.Conn) *renameReplyProxy {
	return &renameReplyProxy{
		Conn:      conn,
		renameIDs: make(map[uint32]bool),
	}
}

func (p *renameReplyProxy) Read(dst []byte) (int, error) {
	for {
		p.mu.Lock()
		if len(p.outQueue) > 0 {
			n := copy(dst, p.outQueue)
			p.outQueue = p.outQueue[n:]
			p.mu.Unlock()
			return n, nil
		}
		p.mu.Unlock()

		tmp := make([]byte, 64*1024)
		n, err := p.Conn.Read(tmp)
		if n > 0 {
			p.mu.Lock()
			p.clientBuf = append(p.clientBuf, tmp[:n]...)
			for len(p.clientBuf) >= 4 {
				pktLen := int(binary.BigEndian.Uint32(p.clientBuf[:4]))
				if len(p.clientBuf) < 4+pktLen {
					break
				}
				full := p.clientBuf[:4+pktLen]
				if !p.dropClientPacketLocked(full[4:]) {
					p.outQueue = append(p.outQueue, full...)
				}
				p.clientBuf = p.clientBuf[4+pktLen:]
			}
			hasOut := len(p.outQueue) > 0
			p.mu.Unlock()
			if hasOut {
				continue
			}
		}
		if err != nil {
			return 0, err
		}
	}
}

// dropClientPacketLocked reports whether the packet must not reach the server.
// Either way a rename is noted so its reply can be recognized and lost.
func (p *renameReplyProxy) dropClientPacketLocked(pkt []byte) bool {
	if len(pkt) < 5 {
		return false
	}
	id := binary.BigEndian.Uint32(pkt[1:5])
	switch pkt[0] {
	case 18: // SSH_FXP_RENAME: id(4) + old path(string) + new path(string)
		p.renameIDs[id] = true
		return p.dropRequest
	case 200: // SSH_FXP_EXTENDED: id(4) + request name(string)
		if len(pkt) < 9 {
			return false
		}
		nameLen := int(binary.BigEndian.Uint32(pkt[5:9]))
		if len(pkt) < 9+nameLen || string(pkt[9:9+nameLen]) != posixRenameExtension {
			return false
		}
		p.renameIDs[id] = true
		return p.dropRequest
	}
	return false
}

func (p *renameReplyProxy) Write(src []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	p.mu.Lock()
	p.serverBuf = append(p.serverBuf, src...)
	var forward []byte
	for len(p.serverBuf) >= 4 {
		pktLen := int(binary.BigEndian.Uint32(p.serverBuf[:4]))
		if len(p.serverBuf) < 4+pktLen {
			break
		}
		full := p.serverBuf[:4+pktLen]
		pkt := full[4:]
		if p.loseReply && len(pkt) >= 5 && pkt[0] == 101 && p.renameIDs[binary.BigEndian.Uint32(pkt[1:5])] {
			p.lostReplies.Add(1)
		} else {
			forward = append(forward, full...)
		}
		p.serverBuf = p.serverBuf[4+pktLen:]
	}
	p.mu.Unlock()

	if len(forward) > 0 {
		if _, err := p.Conn.Write(forward); err != nil {
			return 0, err
		}
	}
	return len(src), nil
}

// A gateway that executes the rename but loses its reply must not record a
// completed upload as failed: the commit is confirmed from the directory, the
// subsystem stays in use, and a second operation still goes through.
func TestUploadCommitConfirmedDespiteLostRenameReply(t *testing.T) {
	var proxy *renameReplyProxy
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn {
		proxy = newRenameReplyProxy(conn)
		proxy.loseReply = true
		return proxy
	}, nil)
	worker.finalizeTimeout = 100 * time.Millisecond
	worker.commitGrace = time.Second

	content := bytes.Repeat([]byte("gateway-proof\n"), 512)
	source := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueUpload(source, "report.csv", false, ExistingFail)
	if !queued {
		t.Fatal("transfer was not queued")
	}
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id {
		t.Fatalf("result transfer = %d, want %d", result.TransferID, id)
	}
	if result.Err != nil {
		t.Fatalf("a rename that landed but lost its reply must be confirmed, not failed: %v (lost replies: %d)", result.Err, proxy.lostReplies.Load())
	}
	if result.Bytes != int64(len(content)) {
		t.Fatalf("result bytes = %d, want %d", result.Bytes, len(content))
	}
	if proxy.lostReplies.Load() == 0 {
		t.Fatal("the reply was never actually lost; the test no longer exercises confirmation")
	}
	if got, err := os.ReadFile(filepath.Join(root, "report.csv")); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("remote file: err=%v len=%d want=%d", err, len(got), len(content))
	}
	requireExists(t, filepath.Join(root, remotePartialPath("report.csv", source)), false)

	// The subsystem answered the confirmation queries, so it must have been
	// kept: the next operation still works on the same worker.
	if !worker.List("/") {
		t.Fatal("list after the confirmed commit was not queued")
	}
	if listResult := resultWithin(t, worker, 10*time.Second); listResult.Err != nil {
		t.Fatalf("subsystem was discarded after a confirmed commit: %v", listResult.Err)
	}
}

// A gateway that swallows the rename request itself never commits anything:
// the confirmation must fail, the record keeps the finalization timeout, and
// the partial stays for a resume. Success may never be claimed for this.
func TestUploadCommitFailsWhenRenameNeverRuns(t *testing.T) {
	var proxy *renameReplyProxy
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn {
		proxy = newRenameReplyProxy(conn)
		proxy.dropRequest = true
		return proxy
	}, nil)
	worker.finalizeTimeout = 100 * time.Millisecond
	worker.commitGrace = time.Second

	content := []byte("payload that must survive an unexecuted rename\n")
	source := filepath.Join(t.TempDir(), "payload.txt")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}

	id, _ := worker.QueueUpload(source, "payload.txt", false, ExistingFail)
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id || !errors.Is(result.Err, ErrUploadFinalizeTimeout) {
		t.Fatalf("result = %+v, want finalization timeout", result)
	}
	if errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("timeout was reported as cancellation: %v", result.Err)
	}
	requireExists(t, filepath.Join(root, "payload.txt"), false)
	requireExists(t, filepath.Join(root, remotePartialPath("payload.txt", source)), true)
}

// Replacing an existing file whose rename request is swallowed must also stay
// a failure even though the old file still answers the confirmation with the
// right name: its size does not match the upload.
func TestUploadReplaceCommitFailsWhenRenameNeverRuns(t *testing.T) {
	var proxy *renameReplyProxy
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn {
		proxy = newRenameReplyProxy(conn)
		proxy.dropRequest = true
		return proxy
	}, nil)
	worker.finalizeTimeout = 100 * time.Millisecond
	worker.commitGrace = time.Second

	if err := os.WriteFile(filepath.Join(root, "app.jar"), []byte("old content"), 0o644); err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("new build "), 256)
	source := filepath.Join(t.TempDir(), "app.jar")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}

	id, _ := worker.QueueUpload(source, "app.jar", false, ExistingReplace)
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id || !errors.Is(result.Err, ErrUploadFinalizeTimeout) {
		t.Fatalf("result = %+v, want finalization timeout", result)
	}
	if got, err := os.ReadFile(filepath.Join(root, "app.jar")); err != nil || string(got) != "old content" {
		t.Fatalf("the old file must keep its name and content: %q, %v", got, err)
	}
	requireExists(t, filepath.Join(root, remotePartialPath("app.jar", source)), true)
}

// Replacing an existing file whose posix-rename reply is lost must be
// confirmed too: the final name holds the new size and the time the partial
// carried, which the old file cannot have.
func TestUploadReplaceCommitConfirmedDespiteLostRenameReply(t *testing.T) {
	var proxy *renameReplyProxy
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn {
		proxy = newRenameReplyProxy(conn)
		proxy.loseReply = true
		return proxy
	}, nil)
	worker.finalizeTimeout = 100 * time.Millisecond
	worker.commitGrace = time.Second

	if err := os.WriteFile(filepath.Join(root, "app.jar"), []byte("old content"), 0o644); err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("new build "), 256)
	source := filepath.Join(t.TempDir(), "app.jar")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueUpload(source, "app.jar", false, ExistingReplace)
	if !queued {
		t.Fatal("transfer was not queued")
	}
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id {
		t.Fatalf("result transfer = %d, want %d", result.TransferID, id)
	}
	if result.Err != nil {
		t.Fatalf("a replacement that landed but lost its reply must be confirmed: %v (lost replies: %d)", result.Err, proxy.lostReplies.Load())
	}
	if proxy.lostReplies.Load() == 0 {
		t.Fatal("the reply was never actually lost; the test no longer exercises confirmation")
	}
	if got, err := os.ReadFile(filepath.Join(root, "app.jar")); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("remote file: err=%v len=%d want=%d", err, len(got), len(content))
	}
	requireExists(t, filepath.Join(root, remotePartialPath("app.jar", source)), false)
}
