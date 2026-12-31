package zmodem

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestKnownVectors(t *testing.T) {
	if got := crc16Fast(0, []byte("123456789")); got != 0x31C3 {
		t.Errorf("CRC-16 = %#x", got)
	}
	if got := crc32Update(0, []byte("123456789")); got != 0xCBF43926 {
		t.Errorf("CRC-32 = %#x", got)
	}
	// The ZRINIT every rz prints: flags 0x23, check 0xbe50.
	got := appendHexHeader(nil, zRINIT, [4]byte{0, 0, 0, 0x23})
	if want := "**\x18B0100000023be50\r\x8a\x11"; string(got) != want {
		t.Errorf("ZRINIT = %q, want %q", got, want)
	}
	// ZRQINIT as sz sends it.
	if want, got := "**\x18B00000000000000\r\x8a\x11", string(appendHexHeader(nil, zRQINIT, [4]byte{})); want != got {
		t.Errorf("ZRQINIT = %q, want %q", got, want)
	}
}

func TestHeadersRoundTripInEveryForm(t *testing.T) {
	for _, wide := range []bool{false, true} {
		for kind := byte(0); kind <= zCOMMAND; kind++ {
			args := [4]byte{0x18, 0x11, 0x0d, 0xff}
			var p parser
			for _, b := range appendBinaryHeader(nil, kind, args, wide, false) {
				if event := p.step(b); event == evHeader {
					if p.hdr.kind != kind || p.hdr.flags != args || p.hdr.crc32 != wide {
						t.Fatalf("binary wide=%v kind %d: %+v", wide, kind, p.hdr)
					}
					goto next
				} else if event != evNone {
					t.Fatalf("binary wide=%v kind %d: event %d", wide, kind, event)
				}
			}
			t.Fatalf("binary wide=%v kind %d: no header", wide, kind)
		next:
		}
	}
	var p parser
	events := 0
	for _, b := range appendHexHeader(nil, zRPOS, positionBytes(0x01020304)) {
		if p.step(b) == evHeader {
			events++
			if p.hdr.kind != zRPOS || p.hdr.position != 0x01020304 {
				t.Fatalf("hex header = %+v", p.hdr)
			}
		}
	}
	if events != 1 {
		t.Fatalf("%d hex headers", events)
	}
}

func TestEveryByteSurvivesASubpacket(t *testing.T) {
	data := make([]byte, 256*3)
	for index := range data {
		data[index] = byte(index)
	}
	for _, wide := range []bool{false, true} {
		for _, end := range []byte{zcrce, zcrcg, zcrcq, zcrcw} {
			var p parser
			p.wantData(wide)
			encoded := appendSubpacket(nil, data, end, wide, false)
			var got event
			for _, b := range encoded {
				if e := p.step(b); e != evNone {
					got = e
				}
			}
			if got != evData || !bytes.Equal(p.data, data) || p.end != end {
				t.Fatalf("wide=%v end=%c: event %d, %d bytes", wide, end, got, len(p.data))
			}
		}
	}
}

// memTarget collects received files in memory.
type memTarget struct {
	files map[string]*bytes.Buffer
	order []string
	skip  map[string]bool
	infos map[string]FileInfo
}

type bufferCloser struct{ *bytes.Buffer }

func (bufferCloser) Close() error { return nil }

func (target *memTarget) Open(info FileInfo) (io.WriteCloser, error) {
	if target.skip[info.Name] {
		return nil, nil
	}
	if target.files == nil {
		target.files, target.infos = map[string]*bytes.Buffer{}, map[string]FileInfo{}
	}
	buffer := &bytes.Buffer{}
	target.files[info.Name] = buffer
	target.infos[info.Name] = info
	target.order = append(target.order, info.Name)
	return bufferCloser{buffer}, nil
}

// link connects two engines, cutting every transfer between them at random
// places, and optionally damaging bytes on the way to the receiver.
type link struct {
	random *rand.Rand
	// damage is the chance, per byte, of flipping it on the way to the receiver.
	damage float64
	// damaged counts them.
	damaged int
}

func (l *link) chop(data []byte) [][]byte {
	var pieces [][]byte
	for len(data) > 0 {
		n := 1 + l.random.Intn(97)
		if n > len(data) {
			n = len(data)
		}
		pieces = append(pieces, data[:n])
		data = data[n:]
	}
	return pieces
}

// run moves bytes between a sender and a receiver until both are done.
func (l *link) run(t *testing.T, sender, receiver Engine, receiverFirst []byte) {
	t.Helper()
	toReceiver := append([]byte(nil), receiverFirst...)
	var toSender []byte
	for step := 0; step < 200000; step++ {
		if sender.Finished() && receiver.Finished() && sender.Settled() && receiver.Settled() {
			return
		}
		toSender = receiver.TakeOutput(toSender)
		toReceiver = sender.TakeOutput(toReceiver)
		if len(toReceiver) == 0 && len(toSender) == 0 {
			if sender.Finished() && receiver.Finished() {
				return
			}
			// Both sides are waiting: the quiet that the owner turns into timeouts.
			sender.Timeout()
			receiver.Timeout()
			continue
		}
		for _, piece := range l.chop(toReceiver) {
			if l.damage > 0 {
				piece = append([]byte(nil), piece...)
				for index := range piece {
					if l.random.Float64() < l.damage {
						piece[index] ^= 1 << uint(l.random.Intn(8))
						l.damaged++
					}
				}
			}
			receiver.Feed(piece)
		}
		toReceiver = toReceiver[:0]
		for _, piece := range l.chop(toSender) {
			sender.Feed(piece)
		}
		toSender = toSender[:0]
	}
	t.Fatal("the transfer never ended")
}

func testFiles(random *rand.Rand, sizes ...int) []SendFile {
	var files []SendFile
	for index, size := range sizes {
		data := make([]byte, size)
		random.Read(data)
		if size > 600 {
			for value := 0; value < 256; value++ { // every byte, so every escape is hit
				data[value*2] = byte(value)
			}
		}
		files = append(files, SendFile{
			Name: fmt.Sprintf("file%d.bin", index), Size: int64(size), ModTime: time.Unix(1700000000+int64(index), 0), Mode: 0o644,
			Source: bytes.NewReader(data),
		})
	}
	return files
}

func contentOf(file SendFile) []byte {
	data := make([]byte, file.Size)
	file.Source.ReadAt(data, 0)
	return data
}

// start is what an rz prints when it waits to receive: a ZRINIT.
func start() []byte {
	return appendHexHeader(nil, zRINIT, [4]byte{0, 0, 0, canFDX | canOVIO | canFC32})
}

func TestAFullTransferInBothDirections(t *testing.T) {
	for name, damage := range map[string]float64{"clean": 0, "noisy": 0.0004} {
		t.Run(name, func(t *testing.T) {
			random := rand.New(rand.NewSource(2))
			files := testFiles(random, 0, 1, 1023, 1024, 1025, 70000, 200000)
			target := &memTarget{}
			sender, receiver := NewSender(files, SendOptions{BlockSize: 1024, Window: 8192}), NewReceiver(target)
			sender.Feed(start()) // rz waiting to receive
			l := &link{random: random, damage: damage}
			l.run(t, sender, receiver, nil)
			if sender.Err() != nil || receiver.Err() != nil {
				t.Fatalf("sender %v receiver %v (damaged %d bytes)", sender.Err(), receiver.Err(), l.damaged)
			}
			if damage > 0 && l.damaged == 0 {
				t.Fatal("the test damaged nothing")
			}
			if len(target.order) != len(files) {
				t.Fatalf("received %v", target.order)
			}
			for _, file := range files {
				got := target.files[file.Name]
				if got == nil || !bytes.Equal(got.Bytes(), contentOf(file)) {
					t.Errorf("%s differs (damaged %d bytes in all)", file.Name, l.damaged)
				}
				if info := target.infos[file.Name]; info.Size != file.Size || !info.ModTime.Equal(file.ModTime) || info.Mode&0o777 != 0o644 {
					t.Errorf("%s info = %+v", file.Name, info)
				}
			}
			if sender.Progress().Files != len(files) || receiver.Progress().Files != len(files) {
				t.Errorf("files done: sender %d receiver %d", sender.Progress().Files, receiver.Progress().Files)
			}
		})
	}
}

func TestSkippedFilesAreNotSent(t *testing.T) {
	random := rand.New(rand.NewSource(3))
	files := testFiles(random, 5000, 6000, 7000)
	target := &memTarget{skip: map[string]bool{"file1.bin": true}}
	sender, receiver := NewSender(files, SendOptions{}), NewReceiver(target)
	sender.Feed(start())
	(&link{random: random}).run(t, sender, receiver, nil)
	if sender.Err() != nil || receiver.Err() != nil {
		t.Fatalf("%v %v", sender.Err(), receiver.Err())
	}
	if len(target.order) != 2 || target.files["file0.bin"] == nil || target.files["file2.bin"] == nil {
		t.Fatalf("received %v", target.order)
	}
}

func TestThePeerHandsTheTransferBackToTheTerminal(t *testing.T) {
	random := rand.New(rand.NewSource(4))
	files := testFiles(random, 3000)
	sender, receiver := NewSender(files, SendOptions{}), NewReceiver(&memTarget{})
	sender.Feed(start())
	(&link{random: random}).run(t, sender, receiver, nil)
	// What follows the sender's "OO" is the shell's again.
	receiver.Feed([]byte("\r\n$ "))
	if got := string(receiver.Leftover()); got != "\r\n$ " {
		t.Fatalf("leftover = %q", got)
	}
}

func TestOOIsSwallowedEvenWhenItArrivesLate(t *testing.T) {
	receiver := NewReceiver(&memTarget{})
	receiver.Feed(appendHexHeader(nil, zFIN, [4]byte{}))
	if !receiver.Finished() || receiver.Settled() {
		t.Fatalf("finished %v settled %v", receiver.Finished(), receiver.Settled())
	}
	receiver.Feed([]byte("O"))
	receiver.Feed([]byte("O$ "))
	if !receiver.Settled() || string(receiver.Leftover()) != "$ " {
		t.Fatalf("settled %v leftover %q", receiver.Settled(), receiver.Leftover())
	}
}

// The uploading terminal gets the shell back after the receiver's ZFIN, and the
// ZFIN is a hex header: its CR LF is the protocol's, not text to draw.
func TestTheUploadingTerminalComesBackClean(t *testing.T) {
	random := rand.New(rand.NewSource(6))
	files := testFiles(random, 3000)
	sender, receiver := NewSender(files, SendOptions{}), NewReceiver(&memTarget{})
	sender.Feed(start())
	(&link{random: random}).run(t, sender, receiver, nil)
	if sender.Err() != nil {
		t.Fatalf("sender: %v", sender.Err())
	}
	if got := sender.Leftover(); len(got) != 0 {
		t.Fatalf("the closing header's terminator leaked into the terminal: %q", got)
	}
	sender.Feed([]byte("\r\n$ "))
	if got := string(sender.Leftover()); got != "\r\n$ " {
		t.Fatalf("leftover = %q", got)
	}
}

// awaitingClosingHeader drives a sender to the point where only the receiver's
// closing ZFIN is missing.
func awaitingClosingHeader(t *testing.T) *Sender {
	t.Helper()
	sender := NewSender([]SendFile{{Name: "f", Source: bytes.NewReader(nil)}}, SendOptions{})
	sender.Feed(start())                                       // the file is offered
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0))) // its (empty) body is sent
	sender.Feed(start())                                       // the receiver takes it: ZFIN is out
	sender.TakeOutput(nil)
	if sender.Finished() {
		t.Fatal("the transfer finished before the closing header")
	}
	return sender
}

// The header's CR LF may be cut anywhere from the header itself; neither byte
// may reach the terminal, and the transfer is settled once both have arrived.
func TestTheClosingHeaderTerminatorIsSwallowedHoweverItIsCut(t *testing.T) {
	sender := awaitingClosingHeader(t)
	closing := appendHexHeader(nil, zFIN, [4]byte{})
	trailer := closing[len(closing)-2:]
	sender.Feed(closing[:len(closing)-2])
	if !sender.Finished() || sender.Settled() {
		t.Fatalf("finished %v settled %v before the header ended", sender.Finished(), sender.Settled())
	}
	sender.Feed(trailer[:1])
	if sender.Settled() {
		t.Fatal("settled in the middle of the header's terminator")
	}
	sender.Feed(trailer[1:])
	if !sender.Settled() {
		t.Fatal("the transfer never settled once the header ended")
	}
	if got := sender.Leftover(); len(got) != 0 {
		t.Fatalf("leftover = %q", got)
	}
	sender.Feed([]byte("$ "))
	if got := string(sender.Leftover()); got != "$ " {
		t.Fatalf("leftover = %q", got)
	}
}

func TestCancellingEitherSideEndsBothWithTheRightReason(t *testing.T) {
	random := rand.New(rand.NewSource(5))
	files := testFiles(random, 100000)
	target := &memTarget{}
	sender, receiver := NewSender(files, SendOptions{Window: 4096}), NewReceiver(target)
	sender.Feed(start())
	// Run a few exchanges, then cancel the receiver.
	var toSender, toReceiver []byte
	for range 6 {
		toSender = receiver.TakeOutput(toSender)
		toReceiver = sender.TakeOutput(toReceiver)
		receiver.Feed(toReceiver)
		sender.Feed(toSender)
		toSender, toReceiver = toSender[:0], toReceiver[:0]
	}
	receiver.Cancel()
	if !errors.Is(receiver.Err(), ErrCancelled) {
		t.Fatalf("receiver err = %v", receiver.Err())
	}
	sender.Feed(receiver.TakeOutput(nil))
	if !errors.Is(sender.Err(), ErrPeerCancelled) {
		t.Fatalf("sender err = %v", sender.Err())
	}
}

// The receiver answers the window that was on its way before it reads the
// cancellation. That answer is the protocol's; what rz prints next is not.
func TestACancelledUploadKeepsTheReceiversLastAnswerOffTheTerminal(t *testing.T) {
	ack := append(appendHexHeader(nil, zACK, positionBytes(32<<10)), xon)
	for _, tc := range []struct {
		name, before, after, want string
	}{
		{"answer", "", string(ack) + string(cancelSequence) + "\r\nrz: f removed.\r\n$ ", "\r\nrz: f removed.\r\n$ "},
		{"answer already started", string(ack[:9]), string(ack[9:]) + string(cancelSequence) + "$ ", "$ "},
		{"several answers", "", string(ack) + string(ack) + "$ ", "$ "},
		{"no answer", "", string(cancelSequence) + "$ ", "$ "},
		{"text that begins like a header", "", string(ack) + "**bold** $ ", "**bold** $ "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The bytes may be cut anywhere.
			for cut := range len(tc.after) {
				sender := NewSender(testFiles(rand.New(rand.NewSource(9)), 100000), SendOptions{})
				sender.Feed(start())
				sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
				sender.Feed([]byte(tc.before))
				sender.TakeOutput(nil)
				sender.Cancel()
				if out := sender.TakeOutput(nil); !bytes.Equal(out, cancelSequence) {
					t.Fatalf("cancelling sent %q", out)
				}
				if !sender.Finished() || sender.Settled() {
					t.Fatalf("finished %v settled %v before the receiver answered", sender.Finished(), sender.Settled())
				}
				// Once it has settled, the owner gives later reads to the terminal itself.
				sender.Feed([]byte(tc.after[:cut]))
				sender.Feed([]byte(tc.after[cut:]))
				if got := string(sender.Leftover()); !sender.Settled() || got != tc.want {
					t.Fatalf("cut at %d: settled %v leftover %q, want %q", cut, sender.Settled(), got, tc.want)
				}
				if out := sender.TakeOutput(nil); len(out) != 0 || !errors.Is(sender.Err(), ErrCancelled) {
					t.Fatalf("after the cancellation: sent %q, err %v", out, sender.Err())
				}
			}
		})
	}
}

func TestAPeerNeverGetsToChooseWhereAFileGoesOrRunACommand(t *testing.T) {
	var names []string
	target := targetFunc(func(info FileInfo) (io.WriteCloser, error) {
		names = append(names, info.Name)
		return nil, nil
	})
	receiver := NewReceiver(target)
	for _, name := range []string{"../../etc/passwd", `C:\Windows\evil.exe`, "/abs/path/x", "a\x01b\x7fc", "..", "", strings.Repeat("n", 500)} {
		info := fmt.Sprintf("%s\x00123 0 644", name)
		receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false))
		receiver.Feed(appendSubpacket(nil, []byte(info), zcrcw, true, false))
	}
	want := []string{"passwd", "evil.exe", "x", "a_b_c", "download", "download"}
	for index, w := range want {
		if names[index] != w {
			t.Errorf("name %d = %q, want %q", index, names[index], w)
		}
	}
	if len(names[len(names)-1]) > 200 {
		t.Errorf("a %d byte name was accepted", len(names[len(names)-1]))
	}
	// A command is answered with failure and nothing else.
	receiver = NewReceiver(target)
	receiver.Feed(appendBinaryHeader(nil, zCOMMAND, [4]byte{}, false, false))
	receiver.Feed(appendSubpacket(nil, []byte("rm -rf /\x00"), zcrcw, false, false))
	out := receiver.TakeOutput(nil)
	var p parser
	var kinds []byte
	for _, b := range out {
		if p.step(b) == evHeader {
			kinds = append(kinds, p.hdr.kind)
		}
	}
	if len(kinds) != 1 || kinds[0] != zCOMPL || p.hdr.flags[0] != 1 {
		t.Fatalf("answered %v", kinds)
	}
}

type targetFunc func(FileInfo) (io.WriteCloser, error)

func (f targetFunc) Open(info FileInfo) (io.WriteCloser, error) { return f(info) }

func TestASenderThatLiesAboutSizeCostsNothing(t *testing.T) {
	target := &memTarget{}
	receiver := NewReceiver(target)
	receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false))
	receiver.Feed(appendSubpacket(nil, []byte("big\x0099999999999999 0 644"), zcrcw, true, false))
	if receiver.Finished() || len(target.files) != 0 {
		t.Fatal("a file larger than a position can hold was accepted")
	}
	// ...and a stream that never ends a subpacket is bounded.
	receiver = NewReceiver(&memTarget{})
	receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, false, false))
	receiver.Feed(bytes.Repeat([]byte("x"), 10<<20))
	if len(receiver.p.data) > maxSubpacket {
		t.Fatalf("buffered %d bytes", len(receiver.p.data))
	}
}

func TestAStreamOfGarbageEndsTheTransfer(t *testing.T) {
	receiver := NewReceiver(&memTarget{})
	for range 100 {
		receiver.Feed([]byte("**\x18Bzz\r\n"))
	}
	if !receiver.Finished() || !errors.Is(receiver.Err(), ErrTooManyErrors) {
		t.Fatalf("finished %v err %v", receiver.Finished(), receiver.Err())
	}
}

func TestFiveCancelsFromThePeerEndTheTransfer(t *testing.T) {
	receiver := NewReceiver(&memTarget{})
	receiver.Feed(append(bytes.Repeat([]byte{zdle}, 8), bytes.Repeat([]byte{8}, 10)...))
	receiver.Feed([]byte("$ "))
	if !errors.Is(receiver.Err(), ErrPeerCancelled) || string(receiver.Leftover()) != "$ " {
		t.Fatalf("err %v leftover %q", receiver.Err(), receiver.Leftover())
	}
}

func TestReceiverDiscardsPendingRepliesOnPeerCancellation(t *testing.T) {
	file := appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false)
	file = appendSubpacket(file, []byte("a.bin\x003 0 644"), zcrcw, true, false)
	data := appendBinaryHeader(nil, zDATA, positionBytes(0), true, false)
	data = appendSubpacket(data, []byte("abc"), zcrcw, true, false)
	for _, tc := range []struct {
		name   string
		before []byte
		input  []byte
	}{
		{"file", nil, append(bytes.Clone(file), cancelSequence...)},
		{"data", file, append(data, cancelSequence...)},
		{"ZABORT", nil, appendBinaryHeader(bytes.Clone(file), zABORT, [4]byte{}, true, false)},
		{"ZFERR", nil, appendBinaryHeader(bytes.Clone(file), zFERR, [4]byte{}, true, false)},
		{"ZCAN", nil, appendBinaryHeader(bytes.Clone(file), zCAN, [4]byte{}, true, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewReceiver(&memTarget{})
			if tc.before != nil {
				r.Feed(tc.before)
				r.TakeOutput(nil) // ZRPOS has already been sent.
			}
			r.Feed(append(tc.input, "$ "...))
			if !errors.Is(r.Err(), ErrPeerCancelled) || string(r.Leftover()) != "$ " {
				t.Fatalf("err %v leftover %q", r.Err(), r.Leftover())
			}
			if out := r.TakeOutput(nil); len(out) != 0 {
				t.Fatalf("queued %d bytes after cancellation", len(out))
			}
			// Both ZRPOS and ZACK with its trailing XON take 21 bytes.
			if !strings.Contains(strings.Join(r.Trace(), "\n"), "discarded unsent bytes 21\n") {
				t.Fatalf("missing discarded reply in trace %v", r.Trace())
			}
		})
	}
}

// A buffered ready and cancellation can reach the sender in one read after
// the file picker closes. The shell must not receive the pending offer.
func TestPeerCancellationDiscardsUnsentOutput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply []byte
	}{
		{"offer", append(start(), cancelSequence...)},
		{"data", append(appendHexHeader(start(), zRPOS, positionBytes(0)), cancelSequence...)},
		{"abort", appendBinaryHeader(start(), zABORT, [4]byte{}, true, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSender(testFiles(rand.New(rand.NewSource(1)), 1024), SendOptions{})
			s.Feed(append(tc.reply, "$ "...))
			if !errors.Is(s.Err(), ErrPeerCancelled) || string(s.Leftover()) != "$ " {
				t.Fatalf("err %v leftover %q", s.Err(), s.Leftover())
			}
			if out := s.TakeOutput(nil); len(out) != 0 {
				t.Fatalf("queued %d bytes after cancellation", len(out))
			}
			if s.Progress().Done != 0 || !strings.Contains(strings.Join(s.Trace(), "\n"), "discarded unsent bytes") {
				t.Fatalf("cancelled before any output: %+v, trace %v", s.Progress(), s.Trace())
			}
		})
	}
}

func TestPeerCancellationOnlyDiscountsPendingData(t *testing.T) {
	for _, tc := range []struct {
		reply  byte
		offset uint32
		take   bool
		want   int64
	}{
		{zACK, 4096, false, 4096}, // last window still queued
		{zACK, 4096, true, 5000},  // last window already taken
		{zRPOS, 512, false, 512},  // retransmission from a new offset
	} {
		s := NewSender(testFiles(rand.New(rand.NewSource(1)), 5000), SendOptions{Window: 4096})
		s.Feed(appendHexHeader(start(), zRPOS, positionBytes(0)))
		s.TakeOutput(nil)
		s.Feed(appendHexHeader(nil, tc.reply, positionBytes(tc.offset)))
		if tc.take {
			s.TakeOutput(nil)
		}
		queued := len(s.out)
		s.Feed(cancelSequence)
		trace := strings.Join(s.Trace(), "\n")
		if got := s.Progress().Done; got != tc.want {
			t.Fatalf("done=%d, want %d, trace %s", got, tc.want, trace)
		}
		if tc.take && strings.Contains(trace, "discarded unsent bytes") {
			t.Fatalf("no pending output, trace %s", trace)
		}
		if !tc.take && !strings.Contains(trace, fmt.Sprintf("discarded unsent bytes %d\n", queued)) {
			t.Fatalf("queued=%d, trace %s", queued, trace)
		}
	}
}

func TestASenderStopsWhenItsFileShrinks(t *testing.T) {
	file := SendFile{Name: "f", Size: 5000, Source: bytes.NewReader(make([]byte, 100))}
	sender := NewSender([]SendFile{file}, SendOptions{})
	sender.Feed(start())
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
	if !sender.Finished() || sender.Err() == nil {
		t.Fatalf("finished %v err %v", sender.Finished(), sender.Err())
	}
}

func TestAReceiverAsksAgainWhereADamagedBlockWas(t *testing.T) {
	random := rand.New(rand.NewSource(6))
	files := testFiles(random, 20000)
	target := &memTarget{}
	receiver := NewReceiver(target)
	receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false))
	receiver.Feed(appendSubpacket(nil, []byte("file0.bin\x0020000 0 644"), zcrcw, true, false))
	receiver.TakeOutput(nil)
	data := contentOf(files[0])
	receiver.Feed(appendBinaryHeader(nil, zDATA, positionBytes(0), true, false))
	good := appendSubpacket(nil, data[:1024], zcrcg, true, false)
	receiver.Feed(good)
	bad := appendSubpacket(nil, data[1024:2048], zcrcg, true, false)
	bad[10] ^= 0x01
	receiver.Feed(bad)
	out := receiver.TakeOutput(nil)
	var p parser
	var asked uint32
	for _, b := range out {
		if p.step(b) == evHeader && p.hdr.kind == zRPOS {
			asked = p.hdr.position
		}
	}
	if asked != 1024 {
		t.Fatalf("asked to resume at %d", asked)
	}
	if got := target.files["file0.bin"].Len(); got != 1024 {
		t.Fatalf("%d bytes written; a damaged block must not be", got)
	}
}

// A ZCRCW subpacket ends with an XON, as the protocol says and lrzsz sends,
// so a flow-control stop on the receiver's side cannot hold back its answer.
func TestZCRCWSubpacketIsFollowedByXON(t *testing.T) {
	for _, wide := range []bool{false, true} {
		encoded := appendSubpacket(nil, []byte("payload"), zcrcw, wide, false)
		if encoded[len(encoded)-1] != xon {
			t.Fatalf("wide=%v: ZCRCW ends in %#x, want XON", wide, encoded[len(encoded)-1])
		}
		var p parser
		p.wantData(wide)
		var got event
		index := 0
		for ; index < len(encoded); index++ {
			if e := p.step(encoded[index]); e == evData {
				got = e
				index++
				break
			}
		}
		if got != evData || p.end != zcrcw || string(p.data) != "payload" {
			t.Fatalf("wide=%v: event=%v end=%q data=%q", wide, got, p.end, p.data)
		}
		for ; index < len(encoded); index++ {
			if e := p.step(encoded[index]); e != evNone {
				t.Fatalf("wide=%v: trailing XON gave event %v", wide, e)
			}
		}
	}
}

// The answer to a ZCRCW subpacket is followed by an XON too, as lrzsz's rz
// does, so the sender is not left waited on.
func TestReceiverAcknowledgesZCRCWWithXON(t *testing.T) {
	receiver := NewReceiver(&memTarget{})
	receiver.Feed(appendHexHeader(nil, zRQINIT, [4]byte{}))
	receiver.TakeOutput(nil)
	receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false))
	receiver.Feed(appendSubpacket(nil, []byte("a.bin\x005\x00"), zcrcw, true, false))
	receiver.TakeOutput(nil)
	receiver.Feed(appendBinaryHeader(nil, zDATA, positionBytes(0), true, false))
	receiver.Feed(appendSubpacket(nil, []byte("hello"), zcrcw, true, false))
	out := receiver.TakeOutput(nil)
	if len(out) == 0 || out[len(out)-1] != xon {
		t.Fatalf("answer %x does not end with XON", out)
	}
	var p parser
	sawAck := false
	for _, b := range out {
		if p.step(b) == evHeader && p.hdr.kind == zACK && p.hdr.position == 5 {
			sawAck = true
		}
	}
	if !sawAck || receiver.Err() != nil {
		t.Fatalf("ack=%v err=%v out=%x", sawAck, receiver.Err(), out)
	}
}

func FuzzReceiver(f *testing.F) {
	f.Add(appendHexHeader(nil, zRQINIT, [4]byte{}))
	f.Add(append(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false), appendSubpacket(nil, []byte("a\x0012 0 644"), zcrcw, true, false)...))
	f.Add([]byte("**\x18B\x18\x18\x18\x18\x18"))
	f.Fuzz(func(t *testing.T, data []byte) {
		receiver := NewReceiver(&memTarget{})
		receiver.Feed(data)
		receiver.Feed(data)
		receiver.TakeOutput(nil)
		receiver.Progress()
		receiver.Cancel()
	})
}

func FuzzSender(f *testing.F) {
	f.Add(start())
	f.Add(appendHexHeader(nil, zRPOS, positionBytes(5)))
	f.Fuzz(func(t *testing.T, data []byte) {
		sender := NewSender([]SendFile{{Name: "x", Size: 3000, Source: bytes.NewReader(make([]byte, 3000))}}, SendOptions{})
		sender.Feed(start())
		sender.Feed(data)
		sender.TakeOutput(nil)
		sender.Progress()
	})
}

// FuzzSenderAcrossReads splits a reply at every width, including a ZRPOS and a
// ZNAK. A header that arrives in pieces has to resume the same way a whole one does.
func FuzzSenderAcrossReads(f *testing.F) {
	zrpos := appendHexHeader(nil, zRPOS, positionBytes(0))
	znak := appendHexHeader(nil, zNAK, [4]byte{})
	f.Add(append(append([]byte{}, zrpos...), znak...), byte(1))
	f.Add(append(append([]byte{}, znak...), zrpos...), byte(3))
	f.Fuzz(func(t *testing.T, data []byte, width byte) {
		payload := bytes.Repeat([]byte{0x11}, 8192)
		sender := NewSender([]SendFile{{
			Name: "a.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload),
		}}, SendOptions{BlockSize: 1024, Window: 4096})
		sender.Feed(start())
		sender.TakeOutput(nil)
		chunk := int(width)%8 + 1
		for len(data) > 0 {
			n := min(chunk, len(data))
			sender.Feed(data[:n])
			if len(sender.TakeOutput(nil)) > 8<<20 {
				t.Fatal("one read produced an unbounded answer")
			}
			data = data[n:]
			if sender.Finished() {
				return
			}
		}
		sender.Progress()
	})
}

func TestSenderProgressReportsRewindAcrossSplitInput(t *testing.T) {
	payload := make([]byte, 20000)
	sender := NewSender([]SendFile{{
		Name: "a.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload),
	}}, SendOptions{BlockSize: 1024, Window: 4096})
	sender.Feed(start())
	sender.TakeOutput(nil)
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
	sender.TakeOutput(nil)
	before := sender.Progress()

	for _, b := range appendHexHeader(nil, zRPOS, positionBytes(1024)) {
		sender.Feed([]byte{b})
	}
	after := sender.Progress()
	if after.Done <= before.Done || after.Rewinds == before.Rewinds {
		t.Fatalf("rewind followed by resend: before=%+v after=%+v", before, after)
	}
}

// fileHeaderCount counts ZFILE headers, the frame that offers one file.
func fileHeaderCount(data []byte) int {
	return bytes.Count(data, []byte{'*', 0x18, 'A', zFILE}) + bytes.Count(data, []byte{'*', 0x18, 'C', zFILE})
}

// A receiver that is still waiting for the first file sends ready again. That
// ready means the header never arrived, so it is said again.
func TestTheFirstFileIsOfferedAgainWhileTheReceiverIsStillWaiting(t *testing.T) {
	sender := NewSender([]SendFile{{Name: "only.bin", Size: 4, Source: bytes.NewReader([]byte("aaaa"))}}, SendOptions{})
	sender.Feed(start())
	if got := fileHeaderCount(sender.TakeOutput(nil)); got != 1 {
		t.Fatalf("the first offer contained %d file headers", got)
	}
	sender.Feed(start())
	if got := fileHeaderCount(sender.TakeOutput(nil)); got != 1 {
		t.Fatalf("a ready before the first file was accepted offered it %d times", got)
	}
	if sender.Progress().Name != "only.bin" {
		t.Fatalf("progress name = %q", sender.Progress().Name)
	}
}

// lrz answers a repeated end-of-file by sending ready again. That second ready
// arrives after the next file has already been offered, and offering it again
// makes lrz open another file.
func TestARepeatedReadyBetweenFilesOffersTheNextFileOnce(t *testing.T) {
	sender := NewSender([]SendFile{
		{Name: "file0.bin", Size: 4, Source: bytes.NewReader([]byte("aaaa"))},
		{Name: "file1.bin", Size: 4, Source: bytes.NewReader([]byte("bbbb"))},
	}, SendOptions{})
	sender.Feed(start())
	if got := fileHeaderCount(sender.TakeOutput(nil)); got != 1 || sender.Progress().Name != "file0.bin" {
		t.Fatalf("first offer has %d file headers, name %q", got, sender.Progress().Name)
	}
	sender.Feed(appendBinaryHeader(nil, zRPOS, positionBytes(0), true, false))
	sender.TakeOutput(nil) // the file, then its end
	sender.Feed(append(start(), start()...))
	next := sender.TakeOutput(nil)
	if got := fileHeaderCount(next); got != 1 {
		t.Fatalf("two readies between files offered the next file %d times", got)
	}
	if sender.Progress().Name != "file1.bin" {
		t.Fatalf("progress name = %q", sender.Progress().Name)
	}
	sender.Timeout()
	if got := fileHeaderCount(sender.TakeOutput(nil)); got != 1 {
		t.Fatalf("a timeout offered the waiting file %d times", got)
	}
}

// lrz counts every header that is not at the byte it has, and stops at 20.
// A window keeps a header every 2 KiB, and one read of that burst resends the
// window once.
func TestABurstOfZRPOSResendsOneWindow(t *testing.T) {
	payload := bytes.Repeat([]byte{0x11}, 20000)
	sender := NewSender([]SendFile{{
		Name: "a.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload),
	}}, SendOptions{BlockSize: 1024, Window: 4096})
	sender.Feed(start())
	sender.TakeOutput(nil)
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
	if got := dataPositions(sender.TakeOutput(nil)); fmt.Sprint(got) != fmt.Sprint([]uint32{0, 2048}) {
		t.Fatalf("a window's headers = %v", got)
	}

	complain := appendHexHeader(nil, zRPOS, positionBytes(0))
	// The resend was already taken. A later read asking for the same offset
	// has to send it again: the first copy may have been lost.
	sender.Feed(complain)
	if got := dataPositions(sender.TakeOutput(nil)); fmt.Sprint(got) != fmt.Sprint([]uint32{0, 2048}) {
		t.Fatalf("a later read of the same ZRPOS produced data headers %v", got)
	}

	again := NewSender([]SendFile{{
		Name: "a.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload),
	}}, SendOptions{BlockSize: 1024, Window: 4096})
	again.Feed(start())
	again.TakeOutput(nil)
	var burst []byte
	for range 20 {
		burst = append(burst, complain...)
	}
	again.Feed(burst)
	if got := dataPositions(again.TakeOutput(nil)); fmt.Sprint(got) != fmt.Sprint([]uint32{0, 2048}) {
		t.Fatalf("one read of 20 ZRPOS produced data headers %v", got)
	}

	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(4096)))
	if got := dataPositions(sender.TakeOutput(nil)); fmt.Sprint(got) != fmt.Sprint([]uint32{4096, 6144}) {
		t.Fatalf("a later offset produced data headers %v", got)
	}
}

// A ZRPOS or ZNAK split across reads elicits one response. Only ZRPOS
// supplies a file offset. ZNAK asks to repeat the header without advancing
// the window, so the receiver can confirm where it is.
func TestAResumeSplitAcrossReadsResendsOnce(t *testing.T) {
	payload := bytes.Repeat([]byte{0x11}, 20000)
	frames := []struct {
		name string
		raw  []byte
		want []uint32
	}{
		{"ZRPOS", appendHexHeader(nil, zRPOS, positionBytes(2048)), []uint32{2048, 4096}},
		{"ZNAK", appendHexHeader(nil, zNAK, [4]byte{}), []uint32{4096}},
	}
	for _, frame := range frames {
		for cut := 0; cut <= len(frame.raw); cut++ {
			sender := NewSender([]SendFile{{
				Name: "a.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload),
			}}, SendOptions{BlockSize: 1024, Window: 4096})
			sender.Feed(start())
			sender.TakeOutput(nil)
			sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
			sender.TakeOutput(nil)
			var got []uint32
			sender.Feed(frame.raw[:cut])
			got = append(got, dataPositions(sender.TakeOutput(nil))...)
			sender.Feed(frame.raw[cut:])
			got = append(got, dataPositions(sender.TakeOutput(nil))...)
			if frame.name == "ZNAK" && sender.Progress().Done != 4096 {
				t.Fatalf("ZNAK opened the window at cut %d", cut)
			}
			if fmt.Sprint(got) != fmt.Sprint(frame.want) {
				t.Fatalf("%s cut %d/%d produced data headers %v", frame.name, cut, len(frame.raw), got)
			}
		}
	}
}

// dataPositions is the file offset in each ZDATA header.
func dataPositions(data []byte) []uint32 {
	var p parser
	var got []uint32
	for _, b := range data {
		if p.step(b) == evHeader && p.hdr.kind == zDATA {
			got = append(got, p.hdr.position)
		}
	}
	return got
}

func TestASilentPeerEndsTheTransferAfterEnoughTimeouts(t *testing.T) {
	for name, engine := range map[string]Engine{
		"receiver": NewReceiver(&memTarget{}),
		"sender":   NewSender([]SendFile{{Name: "x", Size: 10, Source: bytes.NewReader(make([]byte, 10))}}, SendOptions{}),
	} {
		for range 20 {
			engine.Timeout()
		}
		if !engine.Finished() || !errors.Is(engine.Err(), ErrTimeout) {
			t.Errorf("%s: finished %v err %v", name, engine.Finished(), engine.Err())
		}
	}
}

// An intermediate terminal can consume signal characters even when rz
// itself has disabled signals and advertises the usual flags (0x23).
type signalTerminal struct {
	*Receiver
	t *testing.T
}

func (r *signalTerminal) Feed(data []byte) {
	if i := bytes.IndexAny(data, "\x03\x1a\x1c"); i >= 0 {
		r.t.Fatalf("terminal would consume %#x", data[i])
	}
	r.Receiver.Feed(data)
}

func TestUploadEscapesTerminalSignals(t *testing.T) {
	random := rand.New(rand.NewSource(3955))
	files := testFiles(random, 10715, 100000)
	target := &memTarget{}
	sender := NewSender(files, SendOptions{})
	receiver := &signalTerminal{NewReceiver(target), t}
	sender.Feed(start())
	(&link{random: random}).run(t, sender, receiver, nil)
	if sender.Err() != nil || receiver.Err() != nil {
		t.Fatalf("sender %v receiver %v", sender.Err(), receiver.Err())
	}
	for _, file := range files {
		if got := target.files[file.Name]; got == nil || !bytes.Equal(got.Bytes(), contentOf(file)) {
			t.Fatalf("%s did not arrive intact", file.Name)
		}
	}
}

// A receiver that asks for escaped control characters is behind something that
// takes some of them for its own, so none may be sent bare.
func TestControlCharactersAreEscapedWhenTheReceiverAsksForIt(t *testing.T) {
	data := make([]byte, 600)
	for index := range data {
		data[index] = byte(index)
	}
	sender := NewSender([]SendFile{{Name: "all.bin", Size: int64(len(data)), Source: bytes.NewReader(data)}}, SendOptions{})
	sender.Feed(appendHexHeader(nil, zRINIT, [4]byte{0, 0, 0, canFDX | canOVIO | canFC32 | escCtl}))
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
	out := sender.TakeOutput(nil)
	for index := 0; index < len(out); index++ {
		if out[index] == zdle {
			index++
			continue
		}
		// The XON that closes a ZCRCW subpacket is protocol, not file data.
		if out[index] == xon && (index+1 == len(out) || out[index+1] == zpad) {
			continue
		}
		if out[index]&0x60 == 0 || out[index] == 0x7f || out[index] == 0xff {
			t.Fatalf("control byte %#x was sent bare at offset %d", out[index], index)
		}
	}
	// What was sent is still the file, to a receiver that reads escapes.
	target := &memTarget{}
	receiver := NewReceiver(target)
	receiver.Feed(appendHexHeader(nil, zRQINIT, [4]byte{}))
	receiver.TakeOutput(nil)
	receiver.Feed(out)
	if got := target.files["all.bin"]; got == nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatal("the receiver did not get the file intact")
	}
}

// When a transfer stalls the trace is all there is to learn from, so it has to
// say what was last sent and heard, and where the sender was waiting.
func TestATraceShowsWhereAStalledTransferWaits(t *testing.T) {
	sender := NewSender([]SendFile{{Name: "x", Size: 10, Source: bytes.NewReader(make([]byte, 10))}}, SendOptions{})
	sender.Feed(start())
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
	sender.Timeout()
	text := strings.Join(sender.Trace(), "\n")
	for _, want := range []string{"rx ZRINIT", "tx ZFILE", "rx ZRPOS", "tx ZEOF", "timeout", "waiting for the receiver to take ZEOF"} {
		if !strings.Contains(text, want) {
			t.Errorf("trace lacks %q:\n%s", want, text)
		}
	}
}

// The ZFILE subpacket is two null-terminated strings, the name and the file
// information. Something between the two ends that reads the information up to
// its null must find one inside the subpacket; and a sender that ends the
// information early (with only the size, say) still has its size read.
func TestFileInformationEndsAtItsNull(t *testing.T) {
	sender := NewSender([]SendFile{{Name: "x.bin", Size: 5000, Source: bytes.NewReader(make([]byte, 5000))}}, SendOptions{})
	sender.Feed(start())
	var p parser
	var info []byte
	for _, b := range sender.TakeOutput(nil) {
		switch p.step(b) {
		case evHeader:
			if p.hdr.kind == zFILE {
				p.wantData(p.hdr.crc32)
			}
		case evData:
			info = append(info, p.data...)
		}
	}
	name, rest, ok := bytes.Cut(info, []byte{0})
	if !ok || string(name) != "x.bin" || !bytes.HasSuffix(rest, []byte{0}) || bytes.IndexByte(rest, 0) != len(rest)-1 {
		t.Fatalf("file information = %q, want name and information each ending in a null", info)
	}

	target := &memTarget{}
	receiver := NewReceiver(target)
	receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, false))
	receiver.Feed(appendSubpacket(nil, []byte("short.bin\x005000\x00"), zcrcw, true, false))
	if got := target.infos["short.bin"]; got.Size != 5000 {
		t.Fatalf("size = %d, want 5000", got.Size)
	}
}

// lrzsz sends ZSINIT (for example under sz -e) as a hex header followed by
// CR LF XON and a ZDLE-escaped subpacket. The hex header terminator must be
// consumed before reading the subpacket, otherwise its bytes corrupt the CRC
// and stall the transfer at 0 bytes until timeout.
func TestHexZSINITWithCRLFAndXONIsAccepted(t *testing.T) {
	payload := []byte("escaped control transfer payload")
	for _, tc := range []struct {
		name    string
		trailer []byte
		attn    []byte
	}{
		{name: "lrzsz_cr_lf80_xon", trailer: []byte{'\r', 0x8a, xon}, attn: []byte{0}},
		{name: "cr_lf", trailer: []byte{'\r', '\n'}, attn: []byte{0}},
		{name: "cr_only_before_cr_payload", trailer: []byte{'\r'}, attn: []byte{'\r', 0}},
		{name: "no_trailer", trailer: nil, attn: []byte{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := &memTarget{}
			receiver := NewReceiver(target)
			receiver.Feed(appendHexHeader(nil, zRQINIT, [4]byte{}))
			receiver.TakeOutput(nil)

			// Build hex ZSINIT header with TESCCTL (ZF0 = 0x40), stripping
			// appendHexHeader's default trailer so each trailer variant is tested.
			hdr := appendHexHeader(nil, zSINIT, [4]byte{0, 0, 0, escCtl})
			hdr = hdr[:len(hdr)-3] // drop \r \x8a \x11
			var wire []byte
			wire = append(wire, hdr...)
			wire = append(wire, tc.trailer...)
			wire = appendSubpacket(wire, tc.attn, zcrcw, false, true)

			// Feed byte by byte to exercise every parser state boundary.
			for _, b := range wire {
				receiver.Feed([]byte{b})
			}
			reply := receiver.TakeOutput(nil)
			var p parser
			var kinds []byte
			for _, b := range reply {
				if p.step(b) == evHeader {
					kinds = append(kinds, p.hdr.kind)
				}
			}
			if len(kinds) != 1 || kinds[0] != zACK {
				t.Fatalf("ZSINIT reply headers = %v, want [ZACK]; trace=%v", kinds, receiver.Trace())
			}

			// Follow up with a complete file transfer to confirm the receiver
			// stayed synchronized after ZSINIT.
			receiver.Feed(appendBinaryHeader(nil, zFILE, [4]byte{0, 0, 0, 1}, true, true))
			receiver.Feed(appendSubpacket(nil, []byte("ok.bin\x0032 0 100644 0 1 32\x00"), zcrcw, true, true))
			receiver.TakeOutput(nil)
			receiver.Feed(appendBinaryHeader(nil, zDATA, positionBytes(0), true, true))
			receiver.Feed(appendSubpacket(nil, payload, zcrce, true, true))
			receiver.Feed(appendBinaryHeader(nil, zEOF, positionBytes(uint32(len(payload))), true, true))
			receiver.TakeOutput(nil)
			receiver.Feed(appendHexHeader(nil, zFIN, [4]byte{}))
			receiver.Feed([]byte("OO"))
			if got := target.files["ok.bin"]; got == nil || !bytes.Equal(got.Bytes(), payload) {
				t.Fatalf("received file mismatch: got %v", got)
			}
		})
	}
}

// A burst of identical ZRPOS frames within one read must resend only once even
// when the resend reaches EOF and moves the sender into sWaitEOF.
func TestABurstOfZRPOSAtEOFResendsOnce(t *testing.T) {
	payload := make([]byte, 8192)
	sender := NewSender([]SendFile{{
		Name: "tail.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload),
	}}, SendOptions{BlockSize: 1024, Window: 4096})
	sender.Feed(start())
	sender.TakeOutput(nil)
	sender.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
	sender.TakeOutput(nil)
	sender.Feed(appendHexHeader(nil, zACK, positionBytes(4096)))
	sender.TakeOutput(nil)

	// Sender is now in sWaitEOF. Feed 8 identical ZRPOS 4096 frames in one read.
	var burst []byte
	for range 8 {
		burst = appendHexHeader(burst, zRPOS, positionBytes(4096))
	}
	sender.Feed(burst)
	got := dataPositions(sender.TakeOutput(nil))
	if want := []uint32{4096, 6144}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ZRPOS burst at EOF produced ZDATA headers %v, want %v", got, want)
	}
}

// A hex header that carries no data leaves nothing for a later resync to
// consume: after a timeout the first byte of the resent data is data, not part
// of that header's trailer.
func TestATimeoutResyncKeepsTheFirstDataByteAfterAHeaderWithoutData(t *testing.T) {
	var p parser
	var got event
	// The header completes on its last hex digit; stop there, before the
	// trailer bytes are read.
	header := appendHexHeader(nil, zEOF, positionBytes(0))
	for _, b := range header[:len(header)-3] {
		got = p.step(b)
	}
	if got != evHeader {
		t.Fatalf("hex header not parsed: %v", got)
	}
	p.resyncData(false)
	payload := []byte("\r\nhello")
	for _, b := range appendSubpacket(nil, payload, zcrcw, false, false) {
		if e := p.step(b); e != evNone {
			got = e
		}
	}
	if got != evData || !bytes.Equal(p.data, payload) {
		t.Fatalf("got event %v data %q, want %q", got, p.data, payload)
	}
}

func TestWindowTimeoutAsksForTheMissingAckWithoutSendingMoreFileData(t *testing.T) {
	for _, drop := range []string{"ack", "window"} {
		t.Run(drop, func(t *testing.T) {
			random := rand.New(rand.NewSource(915))
			files := testFiles(random, 100000)
			target := &memTarget{}
			sender, receiver := NewSender(files, SendOptions{}), NewReceiver(target)
			sender.Feed(start())
			receiver.Feed(sender.TakeOutput(nil))
			sender.Feed(receiver.TakeOutput(nil))
			window := sender.TakeOutput(nil)
			if drop == "ack" {
				receiver.Feed(window)
				receiver.TakeOutput(nil)
			}
			sent, received := sender.Progress().Done, receiver.Progress().Done
			if sent == 0 || sent >= files[0].Size {
				t.Fatalf("expected an outstanding window, sent %d", sent)
			}
			sender.Timeout()
			receiver.Feed(sender.TakeOutput(nil))
			if sender.Progress().Done != sent || receiver.Progress().Done != received {
				t.Fatal("timeout advanced the transfer without an acknowledgement")
			}
			reply := receiver.TakeOutput(nil)
			if len(reply) == 0 {
				t.Fatal("the peer was not asked for its position")
			}
			sender.Feed(reply)
			if sender.Progress().Done == sent && drop == "ack" {
				t.Fatal("repeated acknowledgement did not reopen the window")
			}
			(&link{random: random}).run(t, sender, receiver, nil)
			if sender.Err() != nil || receiver.Err() != nil || !bytes.Equal(target.files[files[0].Name].Bytes(), contentOf(files[0])) {
				t.Fatalf("recovery failed: sender %v, receiver %v", sender.Err(), receiver.Err())
			}
		})
	}
}

func TestFullDuplexSenderSlidesOnlyOverAcknowledgedBytes(t *testing.T) {
	const window = 32 << 10
	files := testFiles(rand.New(rand.NewSource(4071)), 4*window)
	s := NewSender(files, SendOptions{})
	r := NewReceiver(&memTarget{})
	s.Feed(start())
	r.Feed(s.TakeOutput(nil))
	s.Feed(r.TakeOutput(nil))
	r.Feed(s.TakeOutput(nil))
	var want []byte
	for n := uint32(window / 4); n <= window; n += window / 4 {
		want = appendHexHeader(want, zACK, positionBytes(n))
	}
	if got := r.TakeOutput(nil); !bytes.Equal(got, want) {
		t.Fatalf("receiver's first replies %x, want %x", got, want)
	}
	ack := func(offset uint32) []byte {
		return appendHexHeader(nil, zACK, positionBytes(offset))
	}
	// Earlier replies can be lost. Split the first one we do get at
	// every byte, then coalesce duplicates and an ACK for unsent data.
	for _, b := range ack(window / 2) {
		s.Feed([]byte{b})
	}
	s.Feed(append(append(ack(window/4), ack(window/2)...), ack(window+1)...))
	if got := s.Progress().Done; got != window+window/2 {
		t.Fatalf("mid-window acknowledgement moved sender to %d", got)
	}
	s.Feed(append(ack(3*window/4), ack(window)...))
	if got := s.Progress().Done; got != 2*window {
		t.Fatalf("coalesced acknowledgements moved sender to %d", got)
	}
	r.Feed(s.TakeOutput(nil))
	if got := r.Progress().Done; got != 2*window {
		t.Fatalf("receiver got %d after sliding", got)
	}

	// A rewind invalidates the previous stream's in-flight ACKs. Wait
	// for the complete retransmission before sliding again.
	s.Feed(appendHexHeader(nil, zRPOS, positionBytes(window/4)))
	s.TakeOutput(nil)
	s.Feed(ack(window))
	if got := s.TakeOutput(nil); len(got) != 0 {
		t.Fatalf("stale partial ACK generated %d bytes after rewind", len(got))
	}
	s.Feed(ack(window + window/4))
	if got := s.Progress().Done; got != 2*window+window/4 {
		t.Fatalf("recovery acknowledgement moved sender to %d", got)
	}
}

func TestSenderHonorsReceiverBufferAndDuplexLimits(t *testing.T) {
	for _, tc := range []struct {
		flags  byte
		buffer int
	}{
		{canOVIO, 0}, {canFDX, 0}, {canFDX | canOVIO | canFC32, 1500},
		{canFDX | canOVIO | canFC32, 512},
	} {
		files := testFiles(rand.New(rand.NewSource(4071)), 100000)
		s := NewSender(files, SendOptions{})
		r := NewReceiver(&memTarget{})
		s.Feed(appendHexHeader(nil, zRINIT, [4]byte{byte(tc.buffer), byte(tc.buffer >> 8), 0, tc.flags}))
		r.Feed(s.TakeOutput(nil))
		s.Feed(r.TakeOutput(nil))
		r.Feed(s.TakeOutput(nil))
		limit := tc.buffer
		if limit == 0 {
			limit = 32 << 10
		}
		// A single ZACK plus XON is the reply to a single ZCRCW.
		want := append(appendHexHeader(nil, zACK, positionBytes(uint32(limit))), xon)
		if got := r.TakeOutput(nil); !bytes.Equal(got, want) {
			t.Fatalf("flags %x buffer %d: got %x, want %x", tc.flags, tc.buffer, got, want)
		}
		s.Feed(appendHexHeader(nil, zACK, positionBytes(uint32(limit/2))))
		if len(s.TakeOutput(nil)) != 0 {
			t.Fatal("a partial acknowledgement opened a restricted window")
		}
		s.Feed(want)
		if s.Progress().Done != int64(2*limit) {
			t.Fatalf("second window ended at %d, want %d", s.Progress().Done, 2*limit)
		}
	}
}

func TestSlidingWindowAcceptsDelayedAcknowledgementAfterTimeout(t *testing.T) {
	const window = 32 << 10
	random := rand.New(rand.NewSource(4071))
	files := testFiles(random, 4*window)
	target := &memTarget{}
	sender, receiver := NewSender(files, SendOptions{}), NewReceiver(target)
	sender.Feed(start())
	receiver.Feed(sender.TakeOutput(nil))
	sender.Feed(receiver.TakeOutput(nil))
	receiver.Feed(sender.TakeOutput(nil))

	firstAck := appendHexHeader(nil, zACK, positionBytes(window/4))
	if replies := receiver.TakeOutput(nil); !bytes.HasPrefix(replies, firstAck) {
		t.Fatalf("first receiver acknowledgement has the wrong offset: %x", replies)
	}

	// The first cumulative ACK arrives only after the sender probes the
	// end of the window. The remaining acknowledgements were lost.
	sender.Timeout()
	receiver.Feed(sender.TakeOutput(nil))
	receiver.TakeOutput(nil)
	if got := receiver.Progress().Done; got != window {
		t.Fatalf("timeout probe advanced the receiver to %d", got)
	}
	sender.Feed(firstAck)
	if got := sender.Progress().Done; got != window+window/4 {
		t.Fatalf("delayed ACK moved sender to %d, want %d", got, window+window/4)
	}

	receiver.Feed(sender.TakeOutput(nil))
	for range maxTimeouts {
		sender.Timeout()
		sender.TakeOutput(nil)
		sender.Feed(firstAck)
		if got := sender.TakeOutput(nil); len(got) != 0 {
			t.Fatalf("duplicate ACK produced %d bytes", len(got))
		}
	}
	sender.Feed(receiver.TakeOutput(nil))
	(&link{random: random}).run(t, sender, receiver, nil)
	if sender.Err() != nil || receiver.Err() != nil || !bytes.Equal(target.files[files[0].Name].Bytes(), contentOf(files[0])) {
		t.Fatalf("recovery failed: sender %v, receiver %v", sender.Err(), receiver.Err())
	}
}

func TestSynchronousWindowProbeRequiresItsOwnPosition(t *testing.T) {
	const window = 32 << 10
	for _, recover := range []bool{false, true} {
		s := NewSender(testFiles(rand.New(rand.NewSource(4071)), 4*window), SendOptions{})
		ready := appendHexHeader(nil, zRINIT, [4]byte{0, 128, 0, canFDX | canOVIO | canFC32})
		s.Feed(appendHexHeader(ready, zRPOS, positionBytes(0)))
		s.TakeOutput(nil)
		for range maxTimeouts {
			s.Timeout()
			s.TakeOutput(nil)
			s.Feed(appendHexHeader(nil, zACK, positionBytes(window/4)))
			if len(s.TakeOutput(nil)) != 0 || s.Progress().Done != window {
				t.Fatal("late partial acknowledgement advanced past a ZCRCW probe")
			}
		}
		if recover {
			s.Feed(appendHexHeader(nil, zACK, positionBytes(window)))
			s.TakeOutput(nil)
			s.Timeout()
			if s.Finished() || s.Progress().Done != 2*window {
				t.Fatalf("exact probe response failed to restore credit: %v, %v", s.Progress(), s.Err())
			}
		} else {
			s.Timeout()
			if !errors.Is(s.Err(), ErrTimeout) {
				t.Fatalf("stale replies replenished retries: %v", s.Err())
			}
		}
	}
}

func TestLargeWindowBoundsDataHeadersPerWindow(t *testing.T) {
	for _, tc := range []struct {
		block  int
		window int
	}{
		{1024, 32 << 10},
		{1024, 512 << 10},
		{1024, 1 << 20},
		{8192, 512 << 10},
	} {
		files := testFiles(rand.New(rand.NewSource(4649)), tc.window+tc.block)
		s := NewSender(files, SendOptions{BlockSize: tc.block, Window: tc.window})
		s.Feed(start())
		s.TakeOutput(nil)
		s.Feed(appendHexHeader(nil, zRPOS, positionBytes(0)))
		out := s.TakeOutput(nil)
		// Count binary CRC-32 ZDATA headers (* ZDLE 'C' ZDATA).
		got := bytes.Count(out, []byte{zpad, zdle, zbin32, zDATA})
		if got == 0 || got > 4 {
			t.Fatalf("block=%d window=%d emitted %d ZDATA headers in one window, want 1..4", tc.block, tc.window, got)
		}
	}
}
