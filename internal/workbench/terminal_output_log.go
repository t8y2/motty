package workbench

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/vivaui/viva/app"
)

// Session output logging: what SecureCRT calls "log session". While a
// terminal's log is active every byte of remote output, with the control
// sequences stripped, is appended to a file the user chose; stopping the log,
// the shell's end or the tab's close closes the file. Unlike the in-memory
// recording (terminal_recording.go) nothing is buffered for later export, and
// unlike saving the screen (terminal_output.go) what is kept is everything
// that arrives from now on, not what the buffer still holds.

// outputLogStripper turns a stream of terminal output into the text it leaves
// on the screen: printable characters (the bytes arrive already decoded to
// UTF-8) and tabs, newlines and carriage returns are kept; escape sequences
// and the other C0 controls are dropped. It is a streaming state machine, so a
// sequence that straddles a chunk boundary is still stripped. A final byte
// that ends no sequence is dropped with it, the way the emulator would.
type outputLogStripper struct {
	state uint8
}

const (
	logGround = iota
	logEscape // after ESC, before the sequence type is known
	logCSI    // after ESC [, in parameters and intermediates
	logString // inside OSC/DCS/SOS/PM/APC, waiting for BEL or ST
	logStringESC
)

func (strip *outputLogStripper) append(dst, src []byte) []byte {
	for _, b := range src {
		switch strip.state {
		case logGround:
			switch {
			case b == 0x1b:
				strip.state = logEscape
			case b == '\t', b == '\n', b == '\r':
				dst = append(dst, b)
			case b >= 0x20 && b != 0x7f:
				// Printable ASCII and every UTF-8 lead and continuation byte.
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
	file   *os.File
	path   string
	active bool
	strip  outputLogStripper
	buf    []byte // scratch for the stripped chunk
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
	// The log holds whatever the screen showed, secrets included, so it joins
	// the other exported files at owner-only permissions.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		state.showFileSaveFailure(m.OutputLogFileTitle, err)
		return
	}
	t.outputLog = terminalOutputLog{file: file, path: path, active: true}
	state.status = fmt.Sprintf(m.OutputLogStartedFmt, path)
}

// appendTerminalOutputLog keeps the stripped chunk as the shell delivered it.
// A write failure stops the log at once: retrying every frame on a full disk
// or a deleted file only buries the one message that says what happened.
func (state *State) appendTerminalOutputLog(t *terminal, data []byte) {
	logger := &t.outputLog
	if !logger.active || len(data) == 0 {
		return
	}
	text := logger.strip.append(logger.buf[:0], data)
	if len(text) > 0 {
		if _, err := logger.file.Write(text); err != nil {
			state.stopTerminalOutputLog(t)
			state.status = fmt.Sprintf(state.messages.OutputLogFailedFmt, err)
			return
		}
	}
	logger.buf = text
}

// stopTerminalOutputLog closes the file. It is quiet when no log was open; a
// session that ends while logging says so in the status line, because the
// user's next question is where the file is.
func (state *State) stopTerminalOutputLog(t *terminal) {
	logger := &t.outputLog
	if !logger.active {
		return
	}
	path := logger.path
	_ = logger.file.Close()
	logger.file, logger.path, logger.active = nil, "", false
	logger.strip = outputLogStripper{}
	logger.buf = nil
	state.status = fmt.Sprintf(state.messages.OutputLogStoppedFmt, path)
}

func outputLogName(title string, at time.Time) string {
	return exportFileName(title, "log", "txt", at)
}
