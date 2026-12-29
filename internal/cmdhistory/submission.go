package cmdhistory

import (
	"bytes"
	"crypto/sha256"
	"strings"

	"motty/internal/term"
)

// A command submitted together with Return has no echo at write time.
// Keep only a fingerprint until the shell leaves this particular prompt.
type submission struct {
	line, logical, generation, reflow uint64
	column                            int
	prompt                            string
	digest                            [sha256.Size]byte
}

// Submitted starts verification after the shell accepts one complete input.
// A paste containing multiple lines cannot prove which prompts consumed them.
func (r *Recorder) Submitted(input []byte, screen *term.Terminal) {
	r.Reset()
	point, ok := screen.CursorPoint()
	if !ok || point.Column == 0 || screen.ViewOffset() != 0 || !bytes.HasSuffix(input, []byte("\r")) {
		return
	}
	input = input[:len(input)-1]
	if bytes.HasPrefix(input, []byte("\x1b[200~")) && bytes.HasSuffix(input, []byte("\x1b[201~")) {
		input = input[6 : len(input)-6]
	}
	if len(input) > MaxCommand || bytes.ContainsAny(input, "\r\n") {
		return
	}
	command, ok := clean(string(input))
	if !ok {
		return
	}
	logical, ok := screen.LogicalAt(point.Line)
	if !ok {
		return
	}
	full, _, ok := screen.LiveLineText(MaxCommand)
	if !ok || PasswordPrompt(full) || strings.TrimSpace(full) == "" {
		return
	}
	view := TermScreen{Term: screen}
	_, y := view.Cursor()
	prompt := view.Span(y, 0, point.Column, false)
	if strings.TrimSpace(prompt) == "" || view.Span(y, point.Column, -1, true) != "" {
		return
	}
	if y > 0 && ProgramPrompt(prompt) && PasswordPrompt(view.Span(y-1, 0, -1, true)) {
		return
	}
	r.submission = &submission{
		line: point.Line, logical: logical, generation: screen.BufferGeneration(), reflow: screen.ReflowEpoch(),
		column: point.Column, prompt: prompt, digest: sha256.Sum256([]byte(command)),
	}
}

// SubmittedEcho waits through split reads, then checks the original logical
// line once. Output on another line can never stand in for a missing echo.
func (r *Recorder) SubmittedEcho(screen *term.Terminal) (string, uint64) {
	p := r.submission
	if p == nil {
		return "", 0
	}
	if screen.Modes().AltScreen || screen.ViewOffset() != 0 ||
		screen.BufferGeneration() != p.generation || screen.ReflowEpoch() != p.reflow {
		r.submission = nil
		return "", 0
	}
	if current, ok := screen.CurrentLogical(); !ok || current == p.logical {
		return "", 0
	}
	r.submission = nil
	if p.line < screen.RetainedLine(0) {
		return "", 0
	}
	index := int(p.line - screen.RetainedLine(0))
	var shown strings.Builder
	for i := 0; i < maxRows; i++ {
		if screen.RetainedLogical(index+i) != p.logical {
			return "", 0
		}
		row, ok := screen.RetainedRow(index + i)
		if !ok {
			return "", 0
		}
		from := 0
		if i == 0 {
			if visibleSpan(row, 0, p.column, false) != p.prompt {
				return "", 0
			}
			from = p.column
		}
		shown.WriteString(visibleSpan(row, from, -1, !row.Wrapped))
		if shown.Len() > MaxCommand {
			return "", 0
		}
		if !row.Wrapped {
			command, ok := clean(shown.String())
			if !ok || sha256.Sum256([]byte(command)) != p.digest {
				return "", 0
			}
			r.last = command
			return command, p.logical
		}
	}
	return "", 0
}
