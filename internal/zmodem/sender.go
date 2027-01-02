package zmodem

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// SendFile is one file for a Sender to send.
type SendFile struct {
	Name    string
	Size    int64
	ModTime time.Time
	Mode    uint32
	// Source supplies the bytes. The Sender never closes it.
	Source io.ReaderAt
}

// SendOptions tune a Sender. The zero value is right for a network; a slow
// serial line wants a smaller Window.
type SendOptions struct {
	// BlockSize is the data in one subpacket. Default 1024.
	BlockSize int
	// Window limits the number of unacknowledged file bytes. Default
	// 32 KiB; the receiver's own buffer limit lowers it.
	Window int
}

type senderState uint8

const (
	sWaitRINIT senderState = iota // before the first file and after each one
	sWaitRPOS                     // a ZFILE is out: where should it start?
	sData
	sWaitEOF // the file's end is out: is it all there?
	sWaitFIN
)

// Sender sends files to a receiver, which began by asking for them.
type Sender struct {
	base
	files   []SendFile
	options SendOptions

	state senderState
	index int
	wide  bool
	// control is the receiver's request to escape every control character.
	control bool
	window  int

	position uint32
	// pendingFrom is the file offset before the data still in out.
	// Wire bytes include framing and escapes, so len(out) cannot undo position.
	pendingFrom uint32
	rewinds     uint64
	// acked is the receiver's last confirmed offset. Only a full duplex
	// receiver with overlapped I/O and no buffer limit can slide the window.
	acked   uint32
	sliding bool
	waitAck bool
	// A ZCRCW requires an exact answer, even on a full duplex link. Use
	// one after a rewind to flush replies from the rejected stream.
	syncAck bool
	// resumeAt is the offset already resent during this Feed. lrz sends another
	// ZRPOS for every header that is not at the byte it has, and it stops after
	// 20, so the rest of that one read must not send the window again. The next
	// read is a new request: the bytes may never have arrived.
	resumeAt   uint32
	resumeHeld bool
	buf        []byte
	sent       int // files finished
	last       []byte
	skipBS     bool
	// noise is what arrived while a frame was not being read. A shell prompt
	// here means the remote program has gone and the terminal has the stream.
	noiseN      int
	noiseSample [24]byte
	// endTrailer is how many bytes of the closing hex header's CR LF still
	// belong to the protocol. The terminal gets what follows them.
	endTrailer int
	timeouts   int
	// draining is set by Cancel. The receiver's answer to what was sent before
	// it can still be on its way, and it is not the terminal's to show.
	draining bool
	// held is what may be the start of that answer's next header.
	held []byte
}

var errShortFile = errors.New("zmodem: the file is shorter than it was when the transfer began")

// NewSender prepares to send files. It sends nothing until the receiver's ZRINIT
// has been fed to it.
func NewSender(files []SendFile, options SendOptions) *Sender {
	if options.BlockSize <= 0 || options.BlockSize > 8192 {
		options.BlockSize = 1024
	}
	if options.Window < options.BlockSize {
		options.Window = 32 << 10
	}
	return &Sender{files: files, options: options, buf: make([]byte, options.BlockSize)}
}

func (s *Sender) Progress() Progress {
	progress := Progress{Files: s.sent, Sending: true, Rewinds: s.rewinds}
	if s.index < len(s.files) && (s.state == sWaitRPOS || s.state == sData || s.state == sWaitEOF) {
		file := s.files[s.index]
		progress.Name, progress.Size, progress.Done = file.Name, file.Size, int64(s.position)
	}
	return progress
}

func (s *Sender) Close() {}

func (s *Sender) TakeOutput(dst []byte) []byte {
	s.pendingFrom = s.position
	return s.base.TakeOutput(dst)
}

// Trace is the frames exchanged most recently, and the state the sender is in.
func (s *Sender) Trace() []string {
	lines := s.trace.lines()
	state := "state: " + s.state.String() + ", position " + strconv.FormatUint(uint64(s.position), 10) +
		", files sent " + strconv.Itoa(s.sent)
	if s.control {
		state += ", escaping control characters"
	}
	return append(lines, state)
}

// Timeout says again what the receiver has not answered.
func (s *Sender) Timeout() {
	if s.finished {
		return
	}
	s.flushNoise()
	s.timeouts++
	s.detailf("timeout %d state=%s position=%d waitAck=%v", s.timeouts, s.state, s.position, s.waitAck)
	s.trace.add(traceEntry{kind: traceTimeout, note: "in state: " + s.state.String()})
	if s.timeouts > maxTimeouts {
		s.out = append(s.out, cancelSequence...)
		s.fail(ErrTimeout)
		return
	}
	switch s.state {
	case sWaitRPOS, sWaitEOF, sWaitFIN:
		s.out = append(s.out, s.last...)
		s.trace.note("tx repeat", uint32(len(s.last)))
	case sData:
		if s.waitAck {
			s.askPosition()
		}
	}
}

// askPosition probes without sending more file data. A receiver missing
// bytes replies with ZRPOS. A lost acknowledgement is repeated as ZACK.
func (s *Sender) askPosition() {
	s.out = appendBinaryHeader(s.out, zDATA, positionBytes(s.position), s.wide, s.control)
	s.trace.tx(zDATA, s.position)
	if s.syncAck {
		s.out = appendSubpacket(s.out, nil, zcrcw, s.wide, s.control)
		s.trace.txData(zcrcw, s.position)
		return
	}
	// On a sliding window, a delayed cumulative ACK can still give us
	// credit. Query with ZCRCQ and close the frame without requiring an
	// exact acknowledgement for this probe.
	s.out = appendSubpacket(s.out, nil, zcrcq, s.wide, s.control)
	s.out = appendSubpacket(s.out, nil, zcrce, s.wide, s.control)
	s.trace.txData(zcrcq, s.position)
}

// Cancel leaves the transfer unsettled: the receiver answers the data that is
// still on its way before it reads the cancellation.
func (s *Sender) Cancel() {
	if s.finished {
		return
	}
	s.out = append(s.out, cancelSequence...)
	s.trace.note("tx cancel", 0)
	s.fail(ErrCancelled)
	s.settled, s.draining = false, true
	if s.p.hexTrailer {
		s.endTrailer = 2
	}
}

// drain takes one byte that arrived after Cancel and reports whether it still
// belongs to the protocol: a header, the CR LF and XON after one, or the
// receiver's own CANs and backspaces.
func (s *Sender) drain(b byte) bool {
	if s.p.state != stSeek {
		padding := s.p.state == stPad
		switch s.p.step(b) {
		case evHeader:
			s.trace.rx(s.p.hdr.kind, s.p.hdr.position)
			s.endTrailer = 2
		case evBadHeader:
			s.endTrailer = 2
		}
		switch {
		case s.p.state == stPad:
			s.held = append(s.held, b)
		case s.p.state == stSeek && padding:
			return false // not a header after all: the terminal's own "*"
		default:
			s.held = s.held[:0]
		}
		return true
	}
	switch b {
	case zpad:
		s.endTrailer = 0
		s.held = append(s.held, b)
		s.p.step(b)
		return true
	case zdle, '\b':
		s.endTrailer = 0
		return true
	case xon, xoff:
		return true
	}
	if s.endTrailer > 0 && isHeaderEnd(b) {
		s.endTrailer--
		return true
	}
	return false
}

func (s *Sender) Feed(data []byte) {
	// The duplicate ZRPOS ignored below belongs to this read only.
	s.resumeHeld = false
	for index, b := range data {
		if s.finished {
			switch {
			case s.draining && s.drain(b):
			case s.skipBS && (b == 8 || b == zdle):
			case s.endTrailer > 0 && isHeaderEnd(b):
				s.endTrailer--
				s.settled = s.endTrailer == 0
			default:
				s.settled, s.skipBS, s.draining, s.endTrailer = true, false, false, 0
				s.leftover = append(append(s.leftover, s.held...), data[index:]...)
				s.held = nil
				return
			}
			continue
		}
		switch s.p.step(b) {
		case evHeader:
			s.flushNoise()
			s.badRun = 0
			// An old ZACK cannot replenish a stalled sender's retry budget.
			if s.p.hdr.kind != zACK {
				s.timeouts = 0
			}
			s.trace.rx(s.p.hdr.kind, s.p.hdr.position)
			s.header(s.p.hdr)
		case evBadHeader, evBadData:
			s.flushNoise()
			s.detailf("bad frame")
			s.trace.add(traceEntry{kind: traceBad, note: "header"})
			s.bad()
		case evCancel:
			s.flushNoise()
			s.detailf("rx cancel")
			s.trace.note("rx cancel", 0)
			s.skipBS = true
			s.peerCancelled()
		case evNone:
			s.noteNoise(b)
		}
	}
}

func (s *Sender) peerCancelled() {
	if len(s.out) != 0 && (s.state == sData || s.state == sWaitEOF) {
		s.position = s.pendingFrom
	}
	s.discardUnsent()
	s.fail(ErrPeerCancelled)
}

// remember keeps the headers that have to be sent again when the receiver
// could not read them.
func (s *Sender) remember(start int) {
	s.last = append(s.last[:0], s.out[start:]...)
}

func (s *Sender) header(h header) {
	s.detailf("rx %s state=%s arg=%d", frameName(h.kind), s.state, h.position)
	switch h.kind {
	case zRINIT:
		switch s.state {
		case sWaitRINIT:
			s.wide = h.flags[3]&canFC32 != 0
			s.control = h.flags[3]&escCtl != 0
			s.window = s.options.Window
			buffer := int(h.flags[0]) | int(h.flags[1])<<8
			s.sliding = buffer == 0 && h.flags[3]&(canFDX|canOVIO) == canFDX|canOVIO
			if buffer > 0 {
				s.window = min(s.window, buffer)
			}
			s.startFile()
		case sWaitRPOS:
			// The first file has not been accepted yet. A ready that is still
			// arriving means the receiver never saw the header, so say it again.
			// After a file, ready means "send the next one", and a receiver sends
			// it again when a repeated end-of-file crosses that ready. Saying the
			// next header again makes the receiver open another file. A header
			// that was lost is repeated by a timeout or a ZNAK.
			if s.index == 0 {
				s.out = append(s.out, s.last...)
			}
		case sWaitEOF:
			s.sent++
			s.index++
			s.startFile()
		}
	case zRPOS:
		if s.state != sWaitRPOS && s.state != sData && s.state != sWaitEOF {
			return
		}
		if size := s.files[s.index].Size; int64(h.position) > size {
			s.out = append(s.out, cancelSequence...)
			s.fail(fmt.Errorf("zmodem: the receiver asked for byte %d of a %d byte file", h.position, size))
			return
		}
		s.detailf("recv ZRPOS state=%s file=%d/%d arg=%d", s.state, s.index+1, len(s.files), h.position)
		// The receiver repeats one ZRPOS for every header past the byte it has,
		// and gives up at 20. One resend answers that burst. Feed clears
		// resumeHeld, so a later read that asks for the same offset is sent.
		if (s.state == sData || s.state == sWaitEOF) && s.resumeHeld && h.position == s.resumeAt {
			s.detailf("ignore ZRPOS %d, resend already queued", h.position)
			return
		}
		// Unsent bytes belong to the stream the receiver just rejected.
		if s.state == sData || s.state == sWaitEOF {
			s.out = s.out[:0]
			if h.position < s.position {
				s.rewinds++
			}
		}
		s.resumeAt, s.resumeHeld = h.position, true
		s.pendingFrom = h.position
		s.syncAck = s.state != sWaitRPOS || !s.sliding
		s.position, s.acked = h.position, h.position
		s.waitAck = false
		s.state = sData
		s.detailf("resend from %d", h.position)
		s.fill()
	case zACK:
		// Several replies can arrive together. No ACK can cover bytes
		// still queued in out, nor can an old ACK open the window twice.
		if s.state != sData || !s.waitAck || h.position <= s.acked || h.position > s.pendingFrom {
			return
		}
		if s.syncAck && h.position != s.position {
			return
		}
		s.timeouts = 0
		s.acked = h.position
		s.waitAck, s.resumeHeld, s.syncAck = false, false, !s.sliding
		s.fill()
	case zSKIP:
		if s.state == sWaitRPOS || s.state == sData {
			s.nextFile()
		}
	case zCRC:
		if s.index < len(s.files) {
			s.out = appendHexHeader(s.out, zCRC, positionBytes(s.fileCRC(h.position)))
		}
	case zFIN:
		if s.state == sWaitFIN {
			s.out = append(s.out, 'O', 'O')
			s.finished = true
			// A hex header ends with CR LF, which still belongs to the protocol;
			// the terminal gets what follows it. A binary header has no terminator.
			s.endTrailer, s.settled = 0, true
			if h.hex {
				s.endTrailer, s.settled = 2, false
			}
		}
	case zCHALLENGE:
		s.out = appendHexHeader(s.out, zACK, h.flags)
	case zNAK:
		switch s.state {
		case sWaitRPOS, sWaitEOF, sWaitFIN:
			s.out = append(s.out, s.last...)
		case sData:
			// ZNAK reports a damaged header. It does not acknowledge data.
			// Keep any data queued for an earlier reply in this read.
			s.askPosition()
		}
	case zABORT, zFERR, zCAN:
		s.peerCancelled()
	}
}

// startFile begins the next file, or ends the session when there is none.
func (s *Sender) startFile() {
	if s.index >= len(s.files) {
		start := len(s.out)
		s.out = appendHexHeader(s.out, zFIN, [4]byte{})
		s.trace.tx(zFIN, 0)
		s.remember(start)
		s.state = sWaitFIN
		return
	}
	s.position, s.waitAck = 0, false
	s.resumeHeld = false
	s.sendFileHeader()
	s.state = sWaitRPOS
}

func (s *Sender) sendFileHeader() {
	file := s.files[s.index]
	remaining := int64(0)
	for _, later := range s.files[s.index:] {
		remaining += later.Size
	}
	mtime := int64(0)
	if !file.ModTime.IsZero() {
		mtime = file.ModTime.Unix()
	}
	// The name and the file information are each terminated by a null: the
	// subpacket is two C strings. A receiver or a gateway that reads the
	// information up to its null runs on into whatever follows without it.
	name := cleanName(file.Name)
	s.detailf("send ZFILE file=%d/%d name=%q size=%d", s.index+1, len(s.files), name, file.Size)
	info := fmt.Sprintf("%s\x00%d %o %o 0 %d %d\x00", name, file.Size, mtime, file.Mode&0o7777|0o100000, len(s.files)-s.index, remaining)
	start := len(s.out)
	s.out = appendBinaryHeader(s.out, zFILE, [4]byte{0, 0, 0, 1}, s.wide, s.control) // ZF0 = binary transfer
	s.out = appendSubpacket(s.out, []byte(info), zcrcw, s.wide, s.control)
	s.trace.tx(zFILE, uint32(s.index))
	s.remember(start)
}

// nextFile goes on after a file that was skipped, or after the receiver took
// the end of one.
func (s *Sender) nextFile() {
	s.index++
	s.position, s.waitAck = 0, false
	s.resumeHeld = false
	if s.index >= len(s.files) {
		start := len(s.out)
		s.out = appendHexHeader(s.out, zFIN, [4]byte{})
		s.trace.tx(zFIN, 0)
		s.remember(start)
		s.state = sWaitFIN
		return
	}
	s.sendFileHeader()
	s.state = sWaitRPOS
}

// fill sends data while the window has room. Start at most one ZDATA header
// per quarter window (and at least 2 KiB apart for tiny windows) so a full
// window in flight cannot present more than a handful of out-of-sync headers
// to lrz, which aborts after 20.
func (s *Sender) fill() {
	file := s.files[s.index]
	credit := s.window - int(s.position-s.acked)
	// As in sz -w, space the requests a quarter window apart. A delayed
	// or lost reply need not stall the sender at a single fixed offset.
	spacing := max(s.window/4, s.options.BlockSize)
	sinceRequest := 0
	span := max(spacing/s.options.BlockSize, 2048/s.options.BlockSize, 1)
	for s.state == sData && !s.waitAck {
		s.out = appendBinaryHeader(s.out, zDATA, positionBytes(s.position), s.wide, s.control)
		s.trace.tx(zDATA, s.position)
		for nblock := 0; nblock < span && s.state == sData && !s.waitAck; nblock++ {
			n := int64(min(s.options.BlockSize, credit))
			if left := file.Size - int64(s.position); left < n {
				n = left
			}
			block := s.buf[:n]
			if n > 0 {
				read, err := file.Source.ReadAt(block, int64(s.position))
				if int64(read) < n {
					if err == nil || errors.Is(err, io.EOF) {
						err = errShortFile
					}
					s.out = append(s.out, cancelSequence...)
					s.fail(err)
					return
				}
			}
			last := int64(s.position)+n >= file.Size
			credit -= int(n)
			sinceRequest += int(n)
			end := byte(zcrcg)
			switch {
			case last:
				end = zcrce
			case s.syncAck && credit == 0:
				end = zcrcw
			case !s.syncAck && (credit == 0 || sinceRequest >= spacing):
				end = zcrcq
				sinceRequest = 0
			case nblock == span-1:
				end = zcrce
			}
			s.out = appendSubpacket(s.out, block, end, s.wide, s.control)
			s.position += uint32(n)
			if end != zcrcg {
				s.trace.txData(end, s.position)
			}
			s.waitAck = !last && credit == 0
			switch end {
			case zcrcq:
				// ZCRCQ keeps the frame open. Close it before the next
				// ZDATA header, preserving the same recovery boundaries.
				if nblock == span-1 || s.waitAck {
					s.out = appendSubpacket(s.out, nil, zcrce, s.wide, s.control)
				}
			case zcrce:
				if last {
					start := len(s.out)
					s.out = appendBinaryHeader(s.out, zEOF, positionBytes(s.position), s.wide, s.control)
					s.trace.tx(zEOF, s.position)
					s.remember(start)
					s.state = sWaitEOF
					return
				}
			}
		}
	}
}

// fileCRC is the CRC-32 of the first length bytes of the current file (all of it
// when length is 0), which a receiver asks for before it resumes a transfer.
func (s *Sender) fileCRC(length uint32) uint32 {
	file := s.files[s.index]
	total := file.Size
	if length > 0 && int64(length) < total {
		total = int64(length)
	}
	var crc uint32
	for offset := int64(0); offset < total; {
		n := min(int64(len(s.buf)), total-offset)
		read, _ := file.Source.ReadAt(s.buf[:n], offset)
		if int64(read) < n {
			break
		}
		crc = crc32Update(crc, s.buf[:n])
		offset += n
	}
	return crc
}

// noteNoise keeps bytes that arrived outside a frame. The carriage return and
// XON that follow a hex header are part of the protocol, so they are not noise.
func (s *Sender) noteNoise(b byte) {
	if s.p.state != stSeek {
		return
	}
	switch b {
	case xon, xoff, 0x91, 0x93, '\r', '\n', 0x8d, 0x8a:
		return
	}
	if s.noiseN < len(s.noiseSample) {
		s.noiseSample[s.noiseN] = b
	}
	s.noiseN++
}

func (s *Sender) flushNoise() {
	if s.noiseN == 0 {
		return
	}
	n := min(s.noiseN, len(s.noiseSample))
	s.trace.note("rx noise", uint32(n))
	s.detailf("rx noise count=%d sample=%x", s.noiseN, s.noiseSample[:n])
	s.noiseN = 0
}
