package zmodem

import "strconv"

// A transfer that stalls leaves nothing behind but "the other end stopped
// answering". The engines therefore keep the last frames each way, in a fixed
// ring that costs no allocation to fill, so the owner can show what was said
// before the silence.

type traceKind uint8

const (
	traceRx      traceKind = iota // a header with a good check arrived
	traceTx                       // a header or a data subpacket ending was sent
	traceBad                      // a damaged header or subpacket arrived
	traceTimeout                  // the owner reported silence
	traceNote                     // something the engine decided
)

type traceEntry struct {
	kind     traceKind
	frame    byte // a frame type, or a subpacket ending for data
	data     bool // frame is a subpacket ending
	position uint32
	note     string // a constant, never built from peer bytes
}

// traceSize is how many entries are kept. A 64 KiB window of 1 KiB blocks is
// 64 subpackets, so the ring still holds the answer that closes a window.
const traceSize = 96

type trace struct {
	entries [traceSize]traceEntry
	total   int
}

func (t *trace) add(entry traceEntry) {
	t.entries[t.total%traceSize] = entry
	t.total++
}

func (t *trace) rx(kind byte, position uint32) {
	t.add(traceEntry{kind: traceRx, frame: kind, position: position})
}

func (t *trace) tx(kind byte, position uint32) {
	t.add(traceEntry{kind: traceTx, frame: kind, position: position})
}

func (t *trace) txData(end byte, position uint32) {
	t.add(traceEntry{kind: traceTx, frame: end, data: true, position: position})
}

func (t *trace) note(text string, position uint32) {
	t.add(traceEntry{kind: traceNote, note: text, position: position})
}

// Lines is the recorded frames, oldest first, one per line. It allocates, and
// is meant for a report.
func (t *trace) lines() []string {
	count := min(t.total, traceSize)
	lines := make([]string, 0, count+1)
	if t.total > count {
		lines = append(lines, "("+strconv.Itoa(t.total-count)+" earlier entries dropped)")
	}
	for index := t.total - count; index < t.total; index++ {
		lines = append(lines, t.entries[index%traceSize].String())
	}
	return lines
}

func (e traceEntry) String() string {
	var text string
	switch e.kind {
	case traceRx:
		text = "rx " + frameName(e.frame) + " " + strconv.FormatUint(uint64(e.position), 10)
	case traceTx:
		if e.data {
			text = "tx data end=" + endName(e.frame) + " @" + strconv.FormatUint(uint64(e.position), 10)
		} else {
			text = "tx " + frameName(e.frame) + " " + strconv.FormatUint(uint64(e.position), 10)
		}
	case traceBad:
		text = "rx damaged " + e.note
	case traceTimeout:
		text = "timeout " + e.note
	default:
		text = e.note + " " + strconv.FormatUint(uint64(e.position), 10)
	}
	return text
}

var frameNames = [...]string{
	zRQINIT: "ZRQINIT", zRINIT: "ZRINIT", zSINIT: "ZSINIT", zACK: "ZACK", zFILE: "ZFILE",
	zSKIP: "ZSKIP", zNAK: "ZNAK", zABORT: "ZABORT", zFIN: "ZFIN", zRPOS: "ZRPOS",
	zDATA: "ZDATA", zEOF: "ZEOF", zFERR: "ZFERR", zCRC: "ZCRC", zCHALLENGE: "ZCHALLENGE",
	zCOMPL: "ZCOMPL", zCAN: "ZCAN", zFREECNT: "ZFREECNT", zCOMMAND: "ZCOMMAND",
}

func frameName(kind byte) string {
	if int(kind) < len(frameNames) && frameNames[kind] != "" {
		return frameNames[kind]
	}
	return "frame" + strconv.Itoa(int(kind))
}

func endName(end byte) string {
	switch end {
	case zcrce:
		return "ZCRCE"
	case zcrcg:
		return "ZCRCG"
	case zcrcq:
		return "ZCRCQ"
	case zcrcw:
		return "ZCRCW"
	}
	return "?"
}

// Tracer is an Engine that can say what it sent and heard. Owners ask for it
// when a transfer ends badly.
type Tracer interface {
	// Trace is the recent frames, oldest first, and where the engine stood.
	Trace() []string
}

func (s senderState) String() string {
	switch s {
	case sWaitRINIT:
		return "waiting for ZRINIT"
	case sWaitRPOS:
		return "waiting for ZRPOS"
	case sData:
		return "sending data"
	case sWaitEOF:
		return "waiting for the receiver to take ZEOF"
	case sWaitFIN:
		return "waiting for ZFIN"
	}
	return "unknown"
}

func (s receiverState) String() string {
	switch s {
	case rIdle:
		return "idle"
	case rSINIT:
		return "reading ZSINIT"
	case rFileInfo:
		return "reading file info"
	case rData:
		return "receiving data"
	case rResync:
		return "waiting for the sender to start over"
	case rCommand:
		return "reading a command"
	case rWaitOver:
		return "waiting for OO"
	}
	return "unknown"
}
