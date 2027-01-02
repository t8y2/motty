package workbench

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/term"
	"motty/internal/termoutput"
)

// Manual and automatic logs consume the terminal's main-screen logical lines
// during remote writes, from the moment logging starts. They share the Stop
// action. Saving a screen snapshot and recording a replay have separate
// lifetimes and formats.

// outputLogMaxLine bounds the prompt prefix remembered when logging starts or
// redirects mid-line. Committed lines stream in bounded chunks with no drop.
const outputLogMaxLine = 64 << 10

type pendingLogLine struct {
	id   uint64
	text []byte
}

// terminalOutputLog is one terminal's live log file and the line state that
// goes with it. It is active between the toggle that picks the file and the
// toggle, disconnect or close that stops it.
type terminalOutputLog struct {
	file        *os.File
	auto        *autoOutputWriter
	path        string
	active      bool
	timeLayout  string
	midLine     bool
	afterCR     bool
	skipLineID  uint64
	skipPrefix  []byte
	skipMatched int
	liveLines   []pendingLogLine
	liveBytes   int
	liveActive  int // index into liveLines for LogLineLiveChunk; -1 when none
	// pending is normalized text waiting for the pump to hand it to the file.
	// applyOutput runs inside the frame's parse budget, so it must not touch
	// the disk: one write per pump pass keeps a slow drive, network share or
	// FUSE mount from stalling frames.
	pending []byte
}

// outputLogMaxPending bounds the buffer between pump passes. A pump drains at
// most the shell's bounded backlog (maxPumpBacklog) and flushes every pass, so
// the pending text stays far under this; reaching it means a caller appended
// without pumping, and the write moves here rather than lose the bytes.
const outputLogMaxPending = 4 << 20

type outputLogTimeFormat string

const (
	outputLogTimeOff          outputLogTimeFormat = ""
	outputLogTimeSeconds      outputLogTimeFormat = "seconds"
	outputLogTimeMilliseconds outputLogTimeFormat = "milliseconds"
)

func (format outputLogTimeFormat) layout() string {
	switch format {
	case outputLogTimeSeconds:
		return "[2006-01-02 15:04:05] "
	case outputLogTimeMilliseconds:
		return "[2006-01-02 15:04:05.000] "
	}
	return ""
}

// Continue the file's last line across logging sessions. If the file only
// permits writing, wait for the next line before inserting a timestamp.
func (logger *terminalOutputLog) resumeLine(file *os.File) {
	logger.midLine = true
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	if info.Size() == 0 {
		logger.midLine = false
		return
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err == nil {
		logger.afterCR = last[0] == '\r'
		logger.midLine = last[0] != '\n' && !logger.afterCR
	}
}

// markLiveLinePrefix records any text already present on the active terminal
// line when logging starts or redirects so it is not written twice.
func (logger *terminalOutputLog) markLiveLinePrefix(t *terminal) {
	if t == nil || t.screen == nil {
		return
	}
	logger.skipLineID = 0
	logger.skipPrefix = logger.skipPrefix[:0]
	logger.skipMatched = 0
	if id, ok := t.screen.ForEachLogLiveLineChunk(func(chunk []byte, _ uint64) {
		if len(logger.skipPrefix) < outputLogMaxLine {
			remain := outputLogMaxLine - len(logger.skipPrefix)
			if len(chunk) > remain {
				chunk = chunk[:remain]
			}
			logger.skipPrefix = append(logger.skipPrefix, chunk...)
		}
	}); ok && len(logger.skipPrefix) > 0 {
		logger.skipLineID = id
	}
	t.screen.ClearLogDirty()
}

func (logger *terminalOutputLog) liveLineIndex(id uint64) int {
	for i := range logger.liveLines {
		if logger.liveLines[i].id == id {
			return i
		}
	}
	return -1
}

func (logger *terminalOutputLog) removeLiveLine(idx int) {
	if idx < 0 || idx >= len(logger.liveLines) {
		return
	}
	logger.liveBytes -= len(logger.liveLines[idx].text)
	logger.liveLines = append(logger.liveLines[:idx], logger.liveLines[idx+1:]...)
	if logger.liveActive == idx {
		logger.liveActive = -1
	} else if logger.liveActive > idx {
		logger.liveActive--
	}
}

func (logger *terminalOutputLog) handleLogEvent(chunk []byte, id uint64, kind term.LogLineState, timestamp []byte) {
	switch kind {
	case term.LogLineLiveStart:
		idx := logger.liveLineIndex(id)
		if idx >= 0 {
			logger.liveBytes -= len(logger.liveLines[idx].text)
			logger.liveLines[idx].text = logger.liveLines[idx].text[:0]
		} else {
			logger.liveLines = append(logger.liveLines, pendingLogLine{id: id})
			idx = len(logger.liveLines) - 1
		}
		logger.liveActive = idx
		logger.appendLiveChunk(idx, chunk)
		return
	case term.LogLineLiveChunk:
		if logger.liveActive >= 0 && logger.liveActive < len(logger.liveLines) {
			logger.appendLiveChunk(logger.liveActive, chunk)
		}
		return
	}
	ended := kind != term.LogLineChunk
	crlf := kind == term.LogLineEndCRLF
	if ended {
		logger.removeLiveLine(logger.liveLineIndex(id))
	}
	logger.appendChunk(chunk, id, ended, crlf, timestamp)
}

func (logger *terminalOutputLog) appendLiveChunk(idx int, chunk []byte) {
	if logger.liveBytes >= outputLogMaxPending {
		return
	}
	remain := outputLogMaxPending - logger.liveBytes
	if len(chunk) > remain {
		chunk = chunk[:remain]
	}
	logger.liveLines[idx].text = append(logger.liveLines[idx].text, chunk...)
	logger.liveBytes += len(chunk)
}

func (logger *terminalOutputLog) flushSkipMatched(timestamp []byte) {
	if logger.skipMatched > 0 {
		logger.writePending(logger.skipPrefix[:logger.skipMatched], timestamp)
	}
	logger.skipLineID = 0
	logger.skipPrefix = nil
	logger.skipMatched = 0
}

func (logger *terminalOutputLog) writePending(chunk, timestamp []byte) {
	if len(chunk) == 0 {
		return
	}
	if logger.afterCR {
		// Complete an existing file's trailing bare CR before writing the next
		// line (or its timestamp) so Notepad/Notepad++ do not split mid-entry.
		logger.pending = append(logger.pending, '\n')
		logger.afterCR = false
	}
	if len(timestamp) != 0 && !logger.midLine {
		logger.pending = append(logger.pending, timestamp...)
	}
	logger.pending = append(logger.pending, chunk...)
	logger.midLine = true
}

func (logger *terminalOutputLog) appendChunk(chunk []byte, id uint64, ended, crlf bool, timestamp []byte) {
	if logger.skipLineID != 0 {
		if id == logger.skipLineID {
			for logger.skipMatched < len(logger.skipPrefix) && len(chunk) > 0 {
				if chunk[0] != logger.skipPrefix[logger.skipMatched] {
					// Mismatch: restore the previously held prefix bytes so the
					// whole rewritten line is logged intact.
					logger.flushSkipMatched(timestamp)
					break
				}
				logger.skipMatched++
				chunk = chunk[1:]
			}
			if logger.skipLineID != 0 && logger.skipMatched == len(logger.skipPrefix) {
				// Full prefix matched and discarded.
				logger.skipLineID = 0
				logger.skipPrefix = nil
				logger.skipMatched = 0
			} else if ended && logger.skipLineID != 0 {
				// Line ended before the full prefix matched.
				logger.flushSkipMatched(timestamp)
			}
		} else {
			logger.flushSkipMatched(timestamp)
		}
	}
	if !ended && len(chunk) == 0 {
		return
	}
	if len(chunk) > 0 {
		logger.writePending(chunk, timestamp)
	}
	if ended {
		if logger.afterCR {
			logger.pending = append(logger.pending, '\n')
			logger.afterCR = false
		}
		if len(timestamp) != 0 && !logger.midLine {
			logger.pending = append(logger.pending, timestamp...)
		}
		if crlf {
			logger.pending = append(logger.pending, '\r', '\n')
		} else {
			logger.pending = append(logger.pending, '\n')
		}
		logger.midLine = false
	}
}

func (state *State) toggleTerminalOutputLog(session *Session) {
	if session == nil || session.term == nil || session.term.shell == nil {
		return
	}
	t := session.term
	if t.outputLog.active {
		if t.outputLog.auto != nil {
			t.autoLogStopped = true
		}
		state.stopTerminalOutputLog(t)
		return
	}
	m := state.messages
	path, err := state.options.SaveFile(app.SaveFileOptions{
		Title:            m.OutputLogFileTitle,
		SuggestedName:    outputLogName(session.Title, time.Now()),
		DefaultExtension: "txt",
		Filters:          []app.FileFilter{{Name: state.noteText("Text", "文本", "Текст"), Pattern: "*.txt"}},
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return
	}
	if err != nil {
		state.showActionFailure(m.OutputLogFileTitle, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	// The log holds whatever the screen showed, secrets included. The file
	// this action creates is set to owner-only 0600 with an explicit chmod, so
	// the mode does not depend on the process umask; an existing file the user
	// picked keeps the permissions it had, and the warning says the log is
	// plaintext.
	info, statErr := os.Stat(path)
	created := os.IsNotExist(statErr)
	layout := state.outputLogTimestamp.layout()
	var file *os.File
	if layout != "" && info != nil && info.Mode().IsRegular() {
		file, err = os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	}
	if file == nil {
		file, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	}
	if err != nil {
		state.showFileSaveFailure(m.OutputLogFileTitle, err)
		return
	}
	if created {
		_ = os.Chmod(path, 0o600)
	}
	t.outputLog = terminalOutputLog{file: file, path: path, active: true, timeLayout: layout}
	t.outputLog.markLiveLinePrefix(t)
	if layout != "" && !created {
		t.outputLog.resumeLine(file)
	}
	state.showActionWarning(m.OutputLogFileTitle, m.OutputLogSecretNotice)
	state.status = fmt.Sprintf(m.OutputLogStartedFmt, path)
}

func (state *State) outputLogTimestampBytes(logger *terminalOutputLog, buf *[32]byte) []byte {
	if logger.timeLayout == "" {
		return nil
	}
	return state.wallNow().AppendFormat(buf[:0], logger.timeLayout)
}

// withTerminalOutputLog installs the live log receiver on the terminal screen
// while fn writes decoded remote output, so local messages and secret input
// are excluded and committed lines match the terminal's cell, width, tab-stop,
// erase and combining-mark semantics.
func (state *State) withTerminalOutputLog(t *terminal, fn func()) {
	logger := &t.outputLog
	if !logger.active || t.screen == nil {
		fn()
		return
	}
	var buf [32]byte
	t.screen.SetLogLine(func(chunk []byte, id uint64, kind term.LogLineState) {
		if !logger.active {
			return
		}
		logger.handleLogEvent(chunk, id, kind, state.outputLogTimestampBytes(logger, &buf))
		if len(logger.pending) >= outputLogMaxPending {
			state.flushTerminalOutputLog(t)
		}
	})
	fn()
	t.screen.SnapshotLogLine()
	t.screen.SetLogLine(nil)
}

func (state *State) flushLiveOutputLogLine(t *terminal) {
	logger := &t.outputLog
	if !logger.active || len(logger.liveLines) == 0 {
		return
	}
	var buf [32]byte
	ts := state.outputLogTimestampBytes(logger, &buf)
	for i := range logger.liveLines {
		line := logger.liveLines[i]
		ended := i+1 < len(logger.liveLines)
		logger.appendChunk(line.text, line.id, ended, false, ts)
	}
	logger.liveLines = nil
	logger.liveBytes = 0
	logger.liveActive = -1
}

// flushTerminalOutputLog hands the buffered text to the file. The pump calls it
// once per pass; a write failure stops the log at once: retrying every frame on
// a full disk or a deleted file only buries the one message that says what
// happened.
func (state *State) flushTerminalOutputLog(t *terminal) {
	logger := &t.outputLog
	if !logger.active || len(logger.pending) == 0 {
		return
	}
	var err error
	if logger.auto != nil {
		err = logger.auto.enqueue(logger.pending)
	} else {
		_, err = logger.file.Write(logger.pending)
	}
	logger.pending = termoutput.AfterDrain(logger.pending)
	if err != nil {
		if logger.auto != nil {
			state.closeAutoOutputLog(t)
		} else {
			_ = logger.file.Close()
			*logger = terminalOutputLog{}
		}
		state.reportOutputLogError(err)
	}
}

func (state *State) stopTerminalOutputLog(t *terminal) {
	state.flushLiveOutputLogLine(t)
	state.flushTerminalOutputLog(t)
	logger := &t.outputLog
	if !logger.active {
		return
	}
	if logger.auto != nil {
		state.closeAutoOutputLog(t)
		return
	}
	path := logger.path
	err := logger.file.Close()
	*logger = terminalOutputLog{}
	if err != nil {
		state.reportOutputLogError(err)
		return
	}
	state.status = fmt.Sprintf(state.messages.OutputLogStoppedFmt, path)
}

func outputLogName(title string, at time.Time) string {
	return exportFileName(title, "log", "txt", at)
}
