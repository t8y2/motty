package workbench

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/vivaui/viva/app"
)

// Session output logging: commonly called "log session" in terminal clients. While a
// terminal's log is active every byte of remote output, with the control
// sequences stripped, is appended to a file the user chose; stopping the log,
// the shell's end or the tab's close closes the file. Chunks pile into a
// bounded buffer and reach the disk in one write per pump pass, so a slow
// volume cannot stall frames. Unlike the in-memory recording
// (terminal_recording.go) nothing is kept for later export, and unlike saving
// the screen (terminal_output.go) what is written is everything that arrives
// from now on, not what the buffer still holds. The only entry point is the
// terminal's context menu, where mature clients put "log session".

// outputLogStripper turns a stream of terminal output into the text it leaves
// on the screen: printable characters (the bytes arrive already decoded to
// UTF-8) and tabs, newlines and carriage returns are kept; escape sequences
// and the other C0 controls are dropped. It is a streaming state machine, so a
// sequence that straddles a chunk boundary is still stripped. A final byte
// that ends no sequence is dropped with it, the way the emulator would.
type outputLogStripper struct {
	state   uint8
	midLine bool
	afterCR bool
}

const (
	logGround = iota
	logEscape // after ESC, before the sequence type is known
	logCSI    // after ESC [, in parameters and intermediates
	logString // inside OSC/DCS/SOS/PM/APC, waiting for BEL or ST
	logStringESC
)

func (strip *outputLogStripper) append(dst, src, timestamp []byte) []byte {
	for _, b := range src {
		switch strip.state {
		case logGround:
			switch {
			case b == 0x1b:
				strip.state = logEscape
			case b == '\t', b == '\n', b == '\r', b >= 0x20 && b != 0x7f:
				if len(timestamp) != 0 {
					if !strip.midLine && !(strip.afterCR && b == '\n') {
						dst = append(dst, timestamp...)
					}
					strip.midLine = b != '\n' && b != '\r'
					strip.afterCR = b == '\r'
				}
				dst = append(dst, b)
			}
		case logEscape:
			switch {
			case b == '[':
				strip.state = logCSI
			case b == ']', b == 'P', b == 'X', b == '^', b == '_':
				strip.state = logString
			case b == 0x1b:
				// A new escape abandons the incomplete one, as the parser does.
			case b >= 0x20 && b <= 0x2f:
				// An intermediate: the escape continues.
			default:
				strip.state = logGround
			}
		case logCSI:
			switch {
			case b >= 0x30 && b <= 0x3f, b >= 0x20 && b <= 0x2f:
				// Parameters and intermediates: the sequence continues.
			case b == 0x1b:
				strip.state = logEscape
			default:
				// The final byte (0x40-0x7e), or noise: either way it ends it.
				strip.state = logGround
			}
		case logString:
			switch b {
			case 0x07:
				strip.state = logGround
			case 0x1b:
				strip.state = logStringESC
			}
		case logStringESC:
			switch {
			case b == '\\':
				strip.state = logGround
			case b == '[':
				// ESC [ ends an OSC by convention and opens a CSI.
				strip.state = logCSI
			case b == 0x1b:
				// Another ESC waits for its own terminator.
			default:
				strip.state = logString
			}
		}
	}
	return dst
}

// terminalOutputLog is one terminal's live log file and the stream state that
// goes with it. It is active between the toggle that picks the file and the
// toggle, disconnect or close that stops it.
type terminalOutputLog struct {
	file       *os.File
	path       string
	active     bool
	strip      outputLogStripper
	timeLayout string
	// pending is stripped text waiting for the pump to hand it to the file.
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
func (strip *outputLogStripper) resumeLine(file *os.File) {
	strip.midLine = true
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	if info.Size() == 0 {
		strip.midLine = false
		return
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err == nil {
		strip.afterCR = last[0] == '\r'
		strip.midLine = last[0] != '\n' && !strip.afterCR
	}
}

func (state *State) toggleTerminalOutputLog(session *Session) {
	if session == nil || session.term == nil || session.term.shell == nil {
		return
	}
	t := session.term
	if t.outputLog.active {
		state.stopTerminalOutputLog(t)
		return
	}
	m := state.messages
	path, err := state.options.SaveFile(app.SaveFileOptions{
		Title:            m.OutputLogFileTitle,
		SuggestedName:    outputLogName(session.Title, time.Now()),
		DefaultExtension: "txt",
		Filters:          []app.FileFilter{{Name: "Text", Pattern: "*.txt"}},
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
	if layout != "" && !created {
		t.outputLog.strip.resumeLine(file)
	}
	state.showActionWarning(m.OutputLogFileTitle, m.OutputLogSecretNotice)
	state.status = fmt.Sprintf(m.OutputLogStartedFmt, path)
}

// appendTerminalOutputLog keeps the stripped chunk as the shell delivered it,
// in the buffer until the pump's flush.
func (state *State) appendTerminalOutputLog(t *terminal, data []byte) {
	logger := &t.outputLog
	if !logger.active || len(data) == 0 {
		return
	}
	var buf [32]byte
	var timestamp []byte
	if logger.timeLayout != "" {
		timestamp = state.wallNow().AppendFormat(buf[:0], logger.timeLayout)
	}
	logger.pending = logger.strip.append(logger.pending, data, timestamp)
	if len(logger.pending) >= outputLogMaxPending {
		state.flushTerminalOutputLog(t)
	}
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
	if _, err := logger.file.Write(logger.pending); err != nil {
		state.stopTerminalOutputLog(t)
		state.status = fmt.Sprintf(state.messages.OutputLogFailedFmt, err)
		return
	}
	logger.pending = logger.pending[:0]
}

// stopTerminalOutputLog closes the file, writing whatever the buffer still
// holds: output that arrived after the last pump belongs in the log the user
// asked for. It is quiet when no log was open; a session that ends while
// logging says so in the status line, because the user's next question is where
// the file is.
func (state *State) stopTerminalOutputLog(t *terminal) {
	logger := &t.outputLog
	if !logger.active {
		return
	}
	path := logger.path
	if len(logger.pending) > 0 {
		// Best effort: the file is going away either way, and a failure here
		// loses no more than the last chunk.
		_, _ = logger.file.Write(logger.pending)
	}
	_ = logger.file.Close()
	*logger = terminalOutputLog{}
	state.status = fmt.Sprintf(state.messages.OutputLogStoppedFmt, path)
}

func outputLogName(title string, at time.Time) string {
	return exportFileName(title, "log", "txt", at)
}
