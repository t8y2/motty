package workbench

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/vivaui/viva/app"
)

const (
	terminalRecordingVersion   = uint16(1)
	terminalRecordingMaxBytes  = 8 << 20
	terminalRecordingMaxEvents = 1 << 16
	terminalRecordingMaxChunk  = 64 << 10
)

var terminalRecordingMagic = [8]byte{'G', 'O', 'P', 'R', 'E', 'C', '\r', '\n'}

type terminalRecordingDirection uint8

const (
	terminalRecordingInput terminalRecordingDirection = iota + 1
	terminalRecordingOutput
)

type terminalRecordingEvent struct {
	at        time.Duration
	direction terminalRecordingDirection
	data      []byte
}

// A live recording keeps the timing of every read and key, including
// one-byte fragments. Index bytes within 64 KiB blocks instead of keeping
// one slice header and allocation per event. The limits bound both indices
// to 0..65535 and a non-empty event always starts before its block ends.
type recordingSpan struct {
	at           time.Duration
	block, start uint16
	direction    terminalRecordingDirection
}

type terminalRecording struct {
	started   time.Duration
	wall      time.Time // when it started, for the exported file
	cols      int       // the screen size when it started
	rows      int
	events    []recordingSpan
	blocks    [][]byte
	bytes     int
	active    bool
	stopped   bool // the user stopped it; a reconnect must not restart it
	truncated bool
}

func (recording *terminalRecording) start(now time.Duration) {
	*recording = terminalRecording{started: now, active: true}
}

// resume picks a recording a disconnect stopped back up where it left off,
// keeping the events it already holds. The next events keep arriving from
// started, so their offsets still line up with the session's clock.
func (recording *terminalRecording) resume(now time.Duration) {
	if now < recording.started {
		recording.started = now
	}
	recording.active = true
}

func (recording *terminalRecording) stop() { recording.active = false }

// userStop is the toggle's stop: the user chose to end the recording, so a
// later reconnect must not pick it back up.
func (recording *terminalRecording) userStop() {
	recording.stop()
	recording.stopped = true
}

func (recording *terminalRecording) append(now time.Duration, direction terminalRecordingDirection, data []byte) {
	if !recording.active || len(data) == 0 {
		return
	}
	at := max(now-recording.started, 0)
	for len(data) > 0 {
		if len(recording.events) >= terminalRecordingMaxEvents || recording.bytes >= terminalRecordingMaxBytes {
			recording.active = false
			recording.truncated = true
			return
		}
		length := min(len(data), terminalRecordingMaxChunk, terminalRecordingMaxBytes-recording.bytes)
		if length == 0 {
			recording.active = false
			recording.truncated = true
			return
		}
		block := len(recording.blocks) - 1
		if block < 0 || len(recording.blocks[block])+length > terminalRecordingMaxChunk {
			block++
			recording.blocks = append(recording.blocks, nil)
		}
		start := len(recording.blocks[block])
		recording.blocks[block] = append(recording.blocks[block], data[:length]...)
		// Double up to the event limit so a long stream of keystrokes
		// copies fewer spans and never allocates past the cap.
		if len(recording.events) == cap(recording.events) {
			spans := make([]recordingSpan, len(recording.events), min(terminalRecordingMaxEvents, max(64, 2*len(recording.events))))
			copy(spans, recording.events)
			recording.events = spans
		}
		recording.events = append(recording.events, recordingSpan{at: at, block: uint16(block), start: uint16(start), direction: direction})
		recording.bytes += length
		data = data[length:]
	}
}

func (recording *terminalRecording) eventData(index int) []byte {
	span := recording.events[index]
	block := recording.blocks[span.block]
	end := len(block)
	if index+1 < len(recording.events) && recording.events[index+1].block == span.block {
		end = int(recording.events[index+1].start)
	}
	return block[span.start:end:end]
}

func replayTerminalRecording(data []byte, apply func(time.Duration, terminalRecordingDirection, []byte) error) error {
	if len(data) < 16 || string(data[:8]) != string(terminalRecordingMagic[:]) {
		return errors.New("terminal recording: invalid header")
	}
	if version := binary.LittleEndian.Uint16(data[8:10]); version != terminalRecordingVersion {
		return fmt.Errorf("terminal recording: unsupported version %d", version)
	}
	if flags := binary.LittleEndian.Uint16(data[10:12]); flags&^uint16(1) != 0 {
		return fmt.Errorf("terminal recording: unsupported flags %#x", flags)
	}
	count := int(binary.LittleEndian.Uint32(data[12:16]))
	if count > terminalRecordingMaxEvents {
		return errors.New("terminal recording: too many events")
	}
	offset := 16
	payload := 0
	previous := time.Duration(0)
	for index := 0; index < count; index++ {
		if len(data)-offset < 16 {
			return errors.New("terminal recording: truncated event")
		}
		header := data[offset : offset+16]
		offset += 16
		if header[9] != 0 || header[10] != 0 || header[11] != 0 {
			return errors.New("terminal recording: nonzero reserved bytes")
		}
		atMicros := binary.LittleEndian.Uint64(header[0:8])
		if atMicros > uint64(^uint64(0)>>1)/uint64(time.Microsecond) {
			return errors.New("terminal recording: timestamp overflow")
		}
		at := time.Duration(atMicros) * time.Microsecond
		if at < previous {
			return errors.New("terminal recording: timestamps are not monotonic")
		}
		previous = at
		direction := terminalRecordingDirection(header[8])
		if direction != terminalRecordingInput && direction != terminalRecordingOutput {
			return errors.New("terminal recording: invalid direction")
		}
		length := int(binary.LittleEndian.Uint32(header[12:16]))
		if length > terminalRecordingMaxChunk || length > len(data)-offset || payload+length > terminalRecordingMaxBytes {
			return errors.New("terminal recording: invalid payload length")
		}
		if err := apply(at, direction, data[offset:offset+length]); err != nil {
			return err
		}
		offset += length
		payload += length
	}
	if offset != len(data) {
		return errors.New("terminal recording: trailing data")
	}
	return nil
}

// startAutoRecording begins a recording for a session whose host has AutoRecord
// set, or resumes one a disconnect stopped, so an automatic reconnect continues
// the same recording. It does nothing if the user stopped the recording: that
// decision outlives reconnects.
func (state *State) startAutoRecording(session *Session) {
	if session == nil || session.term == nil {
		return
	}
	recording := &session.term.recording
	if recording.stopped || recording.active {
		return
	}
	if recording.started > 0 || len(recording.events) > 0 {
		// A recording a disconnect stopped keeps its events; the reconnect
		// continues it rather than starting over.
		recording.resume(state.now())
		return
	}
	recording.start(state.now())
	recording.cols, recording.rows = session.term.screen.Size()
	recording.wall = state.options.WallNow()
}

func (state *State) toggleTerminalRecording(session *Session) {
	if session == nil || session.term == nil || session.term.shell == nil {
		return
	}
	recording := &session.term.recording
	if recording.active {
		recording.userStop()
		state.status = state.messages.RecordingStopped
		return
	}
	recording.start(state.now())
	recording.cols, recording.rows = session.term.screen.Size()
	recording.wall = state.options.WallNow()
	state.status = state.messages.RecordingStarted
}

func (state *State) exportTerminalRecording(session *Session) {
	if session == nil || session.term == nil || len(session.term.recording.events) == 0 {
		return
	}
	data := encodeAsciicast(&session.term.recording, session.Title)
	state.saveFileContent(app.SaveFileOptions{
		Title:            state.messages.RecordingExport,
		SuggestedName:    recordingName(session.Title, time.Now()),
		DefaultExtension: "cast",
		Filters:          []app.FileFilter{{Name: state.noteText("Terminal recording", "终端录制", "Запись терминала"), Pattern: "*.cast"}},
	}, data, func(name string, err error) {
		if err != nil {
			state.showFileSaveFailure(state.messages.RecordingExport, err)
			return
		}
		if name == "" {
			return
		}
		state.status = fmt.Sprintf(state.messages.RecordingExportedFmt, name)
	})
}

func recordingName(title string, at time.Time) string {
	return exportFileName(title, "terminal", "cast", at)
}
