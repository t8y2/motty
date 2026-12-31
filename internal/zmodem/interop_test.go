//go:build !windows

package zmodem

import (
	"bytes"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// These tests run the engines against lrzsz's sz and rz, the programs that sit at
// the other end of a real transfer. They are skipped where lrzsz is not installed.

// pipeProc runs a program whose standard input and output are the transfer.
type pipeProc struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	chunks chan []byte
	wait   chan struct{}
}

func startProc(t *testing.T, dir string, name string, args ...string) *pipeProc {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	proc := &pipeProc{cmd: cmd, in: in, chunks: make(chan []byte, 64), wait: make(chan struct{})}
	go func() {
		defer close(proc.chunks)
		buffer := make([]byte, 4096)
		for {
			n, err := out.Read(buffer)
			if n > 0 {
				proc.chunks <- append([]byte(nil), buffer[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { cmd.Wait(); close(proc.wait) }()
	t.Cleanup(func() { cmd.Process.Kill() })
	return proc
}

// pump moves bytes between an engine and the program until the engine settles.
func (proc *pipeProc) pump(t *testing.T, engine Engine) {
	t.Helper()
	var mu sync.Mutex
	deadline := time.After(60 * time.Second)
	idle := time.NewTimer(3 * time.Second)
	defer idle.Stop()
	flush := func() {
		mu.Lock()
		defer mu.Unlock()
		if out := engine.TakeOutput(nil); len(out) > 0 {
			proc.in.Write(out)
		}
	}
	flush()
	for !engine.Finished() || !engine.Settled() {
		select {
		case chunk, ok := <-proc.chunks:
			if !ok {
				if !engine.Finished() {
					t.Fatalf("the program ended before the transfer did (engine err %v)", engine.Err())
				}
				return
			}
			engine.Feed(chunk)
			flush()
			idle.Reset(3 * time.Second)
		case <-idle.C:
			if engine.Finished() {
				return
			}
			engine.Timeout()
			flush()
			idle.Reset(3 * time.Second)
		case <-deadline:
			t.Fatalf("timed out; engine finished=%v err=%v", engine.Finished(), engine.Err())
		}
	}
}

func TestReceivingFromLrzszSz(t *testing.T) {
	dir := t.TempDir()
	random := rand.New(rand.NewSource(7))
	want := map[string][]byte{}
	var names []string
	for _, size := range []int{0, 1, 4095, 100000, 700000} {
		data := make([]byte, size)
		random.Read(data)
		name := filepath.Join(dir, "f"+string(rune('a'+len(names)))+".bin")
		os.WriteFile(name, data, 0o644)
		want[filepath.Base(name)] = data
		names = append(names, name)
	}
	target := &memTarget{}
	receiver := NewReceiver(target)
	proc := startProc(t, dir, "sz", append([]string{"--binary", "--zmodem", "--quiet"}, names...)...)
	proc.pump(t, receiver)
	if receiver.Err() != nil {
		t.Fatalf("receiver: %v", receiver.Err())
	}
	for name, data := range want {
		got := target.files[name]
		if got == nil || !bytes.Equal(got.Bytes(), data) {
			t.Errorf("%s differs from what sz sent", name)
		}
	}
}

func TestSendingToLrzszRz(t *testing.T) {
	dir := t.TempDir()
	random := rand.New(rand.NewSource(8))
	files := testFiles(random, 0, 1, 5000, 123456, 600000)
	receiver := startProc(t, dir, "rz", "--binary", "--zmodem", "--quiet", "--overwrite")
	sender := NewSender(files, SendOptions{})
	// rz speaks first (its ZRINIT), which pump delivers as the first chunk.
	receiver.pump(t, sender)
	if sender.Err() != nil {
		t.Fatalf("sender: %v", sender.Err())
	}
	select {
	case <-receiver.wait:
	case <-time.After(5 * time.Second):
		t.Fatal("rz did not exit")
	}
	for _, file := range files {
		got, err := os.ReadFile(filepath.Join(dir, file.Name))
		if err != nil || !bytes.Equal(got, contentOf(file)) {
			t.Errorf("%s: rz wrote %d bytes (%v), want %d", file.Name, len(got), err, file.Size)
		}
	}
}

// Lose one complete window acknowledgement, including when it arrives in
// several reads. Ask the real receiver for that position again immediately.
type lostWindowAck struct {
	*Sender
	parser parser
	lost   bool
}

func (s *lostWindowAck) Feed(data []byte) {
	for i, b := range data {
		if s.lost {
			s.Sender.Feed(data[i:])
			return
		}
		if !s.waitAck {
			s.Sender.Feed(data[i : i+1])
			continue
		}
		if s.parser.step(b) == evHeader && s.parser.hdr.kind == zACK {
			s.lost = true
			s.Timeout()
		}
	}
}

func TestLrzszRepeatsALostWindowAcknowledgement(t *testing.T) {
	dir := t.TempDir()
	files := testFiles(rand.New(rand.NewSource(915)), 100000)
	peer := startProc(t, dir, "rz", "--binary", "--zmodem", "--quiet")
	s := &lostWindowAck{Sender: NewSender(files, SendOptions{})}
	peer.pump(t, s)
	got, err := os.ReadFile(filepath.Join(dir, files[0].Name))
	if !s.lost || s.Err() != nil || err != nil || !bytes.Equal(got, contentOf(files[0])) {
		t.Fatalf("lost ack: %v, sender: %v, file: %v (%d bytes)", s.lost, s.Err(), err, len(got))
	}
}

// Lose every reply for the 32 KiB position, including answers to repeated
// probes for that same offset. No other traffic in either direction is lost.
type missingBoundaryAck struct {
	*Sender
	decoder parser
	header  []byte
	dropped int
}

func (s *missingBoundaryAck) Feed(data []byte) {
	for _, b := range data {
		if !s.waitAck {
			s.Sender.Feed([]byte{b})
			continue
		}
		s.header = append(s.header, b)
		if s.decoder.step(b) != evHeader {
			continue
		}
		if h := s.decoder.hdr; h.kind == zACK && h.position == 32<<10 {
			s.dropped++
			if s.Progress().Done == 32<<10 {
				// Run the quiet clock immediately if nothing else can be sent.
				s.Timeout()
			}
		} else {
			s.Sender.Feed(s.header)
		}
		s.header = s.header[:0]
	}
}

func TestLrzszKeepsSendingWithoutTheFirstBoundaryAck(t *testing.T) {
	dir := t.TempDir()
	files := testFiles(rand.New(rand.NewSource(4071)), 100000)
	peer := startProc(t, dir, "rz", "--binary", "--zmodem", "--quiet")
	s := &missingBoundaryAck{Sender: NewSender(files, SendOptions{})}
	peer.pump(t, s)
	got, err := os.ReadFile(filepath.Join(dir, files[0].Name))
	if s.dropped == 0 || s.Err() != nil || err != nil || !bytes.Equal(got, contentOf(files[0])) {
		t.Fatalf("dropped %d replies, sender: %v at %d, file: %v (%d bytes)", s.dropped, s.Err(), s.Progress().Done, err, len(got))
	}
}

// TestLrzszRecoversInterruptedLargeWindow drops the first ZDATA frame of a
// 512 KiB window and delivers every remaining out-of-sync ZDATA header in
// that window to real rz before the sender retransmits. With the old 2 KiB
// span, the window carried 256 ZDATA headers and exhausted lrzsz's 20-entry
// error budget before recovery could arrive.
func TestLrzszRecoversInterruptedLargeWindow(t *testing.T) {
	dir := t.TempDir()
	files := testFiles(rand.New(rand.NewSource(4649)), 700<<10)
	peer := startProc(t, dir, "rz", "--binary", "--zmodem", "--quiet", "--overwrite")
	s := NewSender(files, SendOptions{BlockSize: 1024, Window: 512 << 10})
	marker := []byte{zpad, zdle, zbin32, zDATA}
	interrupted := false
	zdataInWindow := 0
	staleExpected := 0
	var staleReplies []byte
	var replyParser parser
	deadline := time.After(60 * time.Second)
	idle := time.NewTimer(3 * time.Second)
	defer idle.Stop()
	// extractZDATAHeaders copies each binary CRC-32 ZDATA header so the test
	// isolates lrz's 20-header error budget from payload garbage.
	extractZDATAHeaders := func(chunk []byte) []byte {
		var out []byte
		for i := 0; ; {
			idx := bytes.Index(chunk[i:], marker)
			if idx < 0 {
				break
			}
			start := i + idx
			end := start
			var hdr parser
			for _, b := range chunk[start:min(start+24, len(chunk))] {
				end++
				if hdr.step(b) == evHeader {
					break
				}
			}
			end = min(end, len(chunk))
			out = append(out, chunk[start:end]...)
			i = start + 4
		}
		return out
	}
	toPeer := make(chan []byte, 64)
	go func() {
		for b := range toPeer {
			if _, err := peer.in.Write(b); err != nil {
				return
			}
		}
	}()
	defer close(toPeer)
	stalePending := false
	flush := func() {
		out := s.TakeOutput(nil)
		if len(out) == 0 {
			return
		}
		if !interrupted && len(out) > 1024 {
			if cut := bytes.Index(out[1024:], marker); cut >= 0 {
				interrupted = true
				zdataInWindow = bytes.Count(out, marker)
				stalePending = true
				staleExpected = bytes.Count(out[1024+cut:], marker)
				toPeer <- extractZDATAHeaders(out[1024+cut:])
				idle.Reset(150 * time.Millisecond)
				return
			}
		}
		toPeer <- out
	}
	for !s.Finished() || !s.Settled() {
		select {
		case chunk, ok := <-peer.chunks:
			if !ok {
				if !s.Finished() {
					t.Fatalf("rz ended early (zdataInWindow=%d, err=%v)", zdataInWindow, s.Err())
				}
				goto done
			}
			if stalePending {
				staleReplies = append(staleReplies, chunk...)
				for _, b := range chunk {
					if replyParser.step(b) == evHeader && replyParser.hdr.kind == zRPOS {
						staleExpected--
					}
				}
				if staleExpected <= 0 {
					stalePending = false
					s.Feed(staleReplies)
					staleReplies = nil
					flush()
					idle.Reset(3 * time.Second)
				} else {
					idle.Reset(150 * time.Millisecond)
				}
				continue
			}
			s.Feed(chunk)
			flush()
			idle.Reset(3 * time.Second)
		case <-idle.C:
			if s.Finished() {
				goto done
			}
			if stalePending {
				stalePending = false
				if len(staleReplies) > 0 {
					s.Feed(staleReplies)
					staleReplies = nil
					flush()
					idle.Reset(3 * time.Second)
					continue
				}
			}
			s.Timeout()
			flush()
			idle.Reset(3 * time.Second)
		case <-deadline:
			t.Fatalf("timed out; zdataInWindow=%d finished=%v err=%v", zdataInWindow, s.Finished(), s.Err())
		}
	}
done:
	got, err := os.ReadFile(filepath.Join(dir, files[0].Name))
	if !interrupted || zdataInWindow > 4 || s.Err() != nil || err != nil || !bytes.Equal(got, contentOf(files[0])) {
		t.Fatalf("interrupted=%v zdataInWindow=%d sender=%v file=%v (%d bytes)", interrupted, zdataInWindow, s.Err(), err, len(got))
	}
}
