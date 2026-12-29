package cmdhistory

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// QuietBefore is how long the terminal must have been silent when the first
	// key of a line is pressed. A prompt is the last thing a shell prints before
	// it waits; a key pressed while output is still arriving is typed ahead of a
	// prompt that is not there yet, and the line cannot be read back.
	QuietBefore = 40 * time.Millisecond
	// maxRows bounds how many wrapped rows make one command line.
	maxRows = 8
	// maxTyped bounds the keys remembered for one line.
	maxTyped = 4 * MaxCommand
)

// Recorder watches the keys a user sends to one terminal and returns each
// command line that is safe to remember. It owns no clock and no goroutine: the
// caller tells it about output and gives it the screen when keys are sent.
type Recorder struct {
	lastOutput  time.Duration
	heard       bool
	promptOwned bool // the terminal's shell integration vouches that the shell owns the prompt

	armed bool // the first key of the line has been seen
	skip  bool // the line cannot be recorded, whatever is typed in it
	multi bool // a newline was pasted into the line

	promptX    int    // cursor column at the first key: the end of the prompt
	promptRows int    // wrapped rows above the cursor's row at that moment
	rightX     int    // column of the first nonblank cell of the right-hand prompt
	right      string // text right of the cursor then: a right-hand prompt
	rightShown string // the same, grey text included, to tell a shell's suggestion from it
	// The input start before any echo, not the history offset used by begin
	// after a quiet period. Both forms of resume read the live screen.
	inputX, inputRows int
	inputValid        bool
	// anchoredX/Y record the cursor position the prompt anchor was bound at.
	// A draft read at a different logical line is not the anchored one: a
	// prompt that arrived after a blank-screen first key would otherwise read
	// as part of the command and hide a destructive word from the classifier.
	anchoredX, anchoredY int
	anchoredValid        bool

	typed      []byte // keys that echo, since the last editing key
	tainted    bool   // an editing key was used: only the screen knows the line
	inPaste    bool
	last       string
	submission *submission
}

// Output tells the recorder the terminal has just received output.
func (r *Recorder) Output(now time.Duration) { r.lastOutput, r.heard = now, true }

// SetPromptOwned tells the recorder whether the terminal's shell integration
// vouches that the shell owns the current prompt. When true, the QuietBefore
// wait is bypassed because the shell itself announced the end of the prompt.
func (r *Recorder) SetPromptOwned(owned bool) { r.promptOwned = owned }

// Reset forgets the line being typed. Call it when recording is turned off or
// the terminal changes hands, so a half-seen line is not finished later.
func (r *Recorder) Reset() {
	r.submission = nil
	r.armed, r.skip, r.multi, r.tainted, r.inPaste, r.promptOwned = false, false, false, false, false, false
	r.inputValid = false
	r.anchoredValid = false
	r.typed = r.typed[:0]
}

// Typed notes keys sent to the shell. It returns the command line they ended,
// when there is one that may be remembered.
func (r *Recorder) Typed(p []byte, screen Screen, now time.Duration) (command string, ok bool) {
	r.submission = nil
	if screen.Alt() {
		r.Reset()
		return "", false
	}
	if !r.armed && !r.inputValid {
		r.captureInput(screen)
	}
	for index := 0; index < len(p); index++ {
		if !r.armed && !r.skip {
			r.begin(screen, now)
			if !r.armed {
				r.captureInput(screen)
			}
		}
		b := p[index]
		switch {
		case b == 0x1b:
			if rest := p[index:]; hasPrefix(rest, "\x1b[200~") {
				r.inPaste = true
				index += len("\x1b[200~") - 1
			} else if hasPrefix(rest, "\x1b[201~") {
				r.inPaste = false
				index += len("\x1b[201~") - 1
			} else {
				index += escapeLength(rest) - 1
			}
			r.edit()
		case b == '\r' || b == '\n':
			if b == '\n' && index > 0 && p[index-1] == '\r' {
				continue
			}
			if r.inPaste {
				r.multi = true
				continue
			}
			if index != len(p)-1 && !(b == '\r' && index == len(p)-2 && p[index+1] == '\n') {
				// More than one line arrived at once: a paste, or a script sent
				// whole. The echo of the first cannot be told from the rest.
				r.Reset()
				r.skip = true
				continue
			}
			command, ok = r.finish(screen)
			r.Reset()
			if ok && command == r.last {
				return "", false
			}
			if ok {
				r.last = command
			}
			return command, ok
		case b == 0x03 || b == 0x04:
			r.Reset() // abandoned; the next prompt starts a new line
			continue
		case b == 0x7f || b == 0x08:
			if n := len(r.typed); n > 0 {
				_, size := utf8.DecodeLastRune(r.typed)
				r.typed = r.typed[:n-size]
			} else {
				r.tainted = true
			}
		case b < 0x20:
			r.edit()
		default:
			if len(r.typed) >= maxTyped {
				r.skip = true
				continue
			}
			r.typed = append(r.typed, b)
		}
	}
	return "", false
}

func (r *Recorder) UnknownInput(screen Screen, now time.Duration) {
	r.submission = nil
	if screen.Alt() {
		r.Reset()
		return
	}
	if !r.armed && !r.skip && !r.inputValid {
		r.captureInput(screen)
	}
	if !r.armed && !r.skip {
		r.begin(screen, now)
		if !r.armed {
			r.captureInput(screen)
		}
	}
	r.edit()
}

func (r *Recorder) captureInput(screen Screen) {
	if screen.Alt() || screen.Scrolled() {
		return
	}
	x, y := screen.Cursor()
	r.inputX, r.inputRows, r.inputValid = x, 0, true
	for row := y; row > 0 && screen.Wrapped(row-1) && r.inputRows < maxRows; row-- {
		r.inputRows++
	}
}

func (r *Recorder) reanchorPrompt(screen Screen) {
	if !r.skip || screen.Alt() || screen.Scrolled() {
		return
	}
	_, y := screen.Cursor()
	if r.inputRows > y {
		return
	}
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < r.inputRows+2 {
		first--
	}
	row := first + r.inputRows
	if row > y {
		return
	}
	if row != first {
		return
	}
	prompt := screen.Span(row, 0, r.inputX, true)
	if strings.TrimSpace(prompt) == "" || PasswordPrompt(prompt) || ProgramPrompt(prompt) {
		return
	}
	r.promptX, r.promptRows = r.inputX, r.inputRows
	r.armed, r.skip, r.multi = true, false, false
}

// edit notes a key that changes the line in a way the recorder does not follow
// (Tab, an arrow, a control key): from here on the screen is the only source.
func (r *Recorder) edit() {
	r.tainted = true
	r.typed = r.typed[:0]
}

// begin looks at the screen when the first key of a line is pressed.
func (r *Recorder) begin(screen Screen, now time.Duration) {
	if screen.Alt() || screen.Scrolled() {
		r.skip = true
		return
	}
	quiet := !r.promptOwned && r.heard && now >= r.lastOutput && now-r.lastOutput < QuietBefore
	r.bindPrompt(screen)
	if quiet {
		r.skip = true // history waits for a settled prompt; draft reading stays independent
	}
}

func (r *Recorder) bindPrompt(screen Screen) {
	x, y := screen.Cursor()
	r.promptX = x
	r.promptRows = 0
	for row := y; row > 0 && screen.Wrapped(row-1) && r.promptRows < maxRows; row-- {
		r.promptRows++
	}
	r.right = strings.TrimSpace(screen.Span(y, x, -1, true))
	tail := screen.Span(y, x, -1, false)
	r.rightShown = strings.TrimSpace(tail)
	// Only count the padding: each ASCII space occupies one cell, even
	// when the right prompt contains wide characters or combining marks.
	r.rightX = x + (len(tail) - len(strings.TrimLeft(tail, " ")))
	r.anchoredX, r.anchoredY, r.anchoredValid = x, y, true
	r.armed, r.skip, r.multi, r.tainted, r.inPaste = true, false, false, false, false
}

// finish decides on the line the Enter key ends.
func (r *Recorder) finish(screen Screen) (string, bool) {
	line, ok := r.submissionLine(screen)
	if !ok {
		return "", false
	}
	return clean(line)
}

func (r *Recorder) submissionLine(screen Screen) (string, bool) {
	if !r.armed || r.skip || r.multi || screen.Alt() || screen.Scrolled() {
		return "", false
	}
	_, y := screen.Cursor()
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < maxRows {
		first--
	}
	promptRow := first + r.promptRows
	if y-first >= maxRows || promptRow > y {
		return "", false
	}

	// What was on the screen before the cursor must not read like a request for
	// a secret, and must be a prompt at all: a line that starts in column zero
	// (cat > file, a program reading lines) is not a command line.
	prompt := screen.Span(promptRow, 0, r.promptX, true)
	if strings.TrimSpace(prompt) == "" {
		return "", false
	}
	var full strings.Builder
	for row := first; row < promptRow; row++ {
		full.WriteString(screen.Span(row, 0, -1, false))
	}
	full.WriteString(prompt)
	context := full.String()
	// A prompt that reads like a line-editing program's own may be the
	// continuation of a question on the row above (a token prompt, a bare `>`),
	// so that wording counts too. A prompt that names a shell is not a
	// continuation: the first command after `su` sits below the password prompt,
	// not inside it (#799).
	if first > 0 && ProgramPrompt(prompt) {
		context = screen.Span(first-1, 0, -1, true) + " " + context
	}
	if PasswordPrompt(context) {
		return "", false
	}

	// The line as the screen shows it, joined across wrapped rows.
	var shown strings.Builder
	for row := promptRow; row <= y; row++ {
		from := 0
		if row == promptRow {
			from = r.promptX
		}
		segment := screen.Span(row, from, -1, row == y)
		if row == y && r.right != "" && strings.HasSuffix(segment, r.right) {
			segment = strings.TrimRight(strings.TrimSuffix(segment, r.right), " ")
		}
		shown.WriteString(segment)
	}
	text := shown.String()

	var line string
	if r.tainted {
		// Completed, recalled or edited: only the screen knows the result, and
		// whatever was typed on top of it must be visible in it.
		if strings.TrimSpace(text) == "" || !inOrder(string(r.typed), text) {
			return "", false
		}
		line = text
	} else {
		typed := strings.TrimRight(string(r.typed), " ")
		shownText := strings.TrimRight(text, " ")
		// The text must be echoed. If the echo has not all arrived the part that
		// has is proof enough; if none of it has, or it differs, there is none.
		if shownText == "" || !strings.HasPrefix(typed, shownText) {
			return "", false
		}
		line = string(r.typed)
	}
	return line, strings.TrimSpace(line) != ""
}

// inOrder reports whether the characters of needle appear in order in text.
func inOrder(needle, text string) bool {
	rest := text
	for _, r := range needle {
		at := strings.IndexRune(rest, r)
		if at < 0 {
			return false
		}
		rest = rest[at+utf8.RuneLen(r):]
	}
	return true
}

func hasPrefix(p []byte, prefix string) bool {
	return len(p) >= len(prefix) && string(p[:len(prefix)]) == prefix
}

// escapeLength is how many bytes the escape sequence at the start of p takes:
// the ESC and what makes the key (a CSI or SS3 sequence, or one meta key).
func escapeLength(p []byte) int {
	if len(p) < 2 {
		return len(p)
	}
	switch p[1] {
	case '[':
		for index := 2; index < len(p); index++ {
			if p[index] >= 0x40 && p[index] <= 0x7e {
				return index + 1
			}
		}
		return len(p)
	case 'O':
		return min(3, len(p))
	}
	return 2
}

// Line is the command line being typed, as far as it can be suggested for: the
// text between the end of the prompt and the cursor, when the cursor is at the
// end of a line that began after a prompt that does not ask for a secret. It
// reads the screen, so a line recalled or completed counts too. Nothing is
// returned for a line that starts with a blank (the usual way to keep one out of
// history), one that has wrapped, text after the cursor that is not the
// right-hand prompt seen at the first key (a shell's own suggestion), or the
// alternate screen.
func (r *Recorder) Line(screen Screen) (string, bool) {
	line, _, _, ok := r.lineAt(screen, false)
	return line, ok
}

// CaptureSubmissionDraft reads an independent per-edit snapshot without
// changing the history recorder's pending line.
func (r *Recorder) CaptureSubmissionDraft(p []byte, screen Screen, unknown bool) (string, bool) {
	// Keep the complete pre-write prompt anchor, including its wrapped rows.
	snapshot := *r
	snapshot.inputValid = false
	snapshot.captureInput(screen)
	if !snapshot.inputValid {
		return "", false
	}
	line, _, _ := snapshot.screenDraft(screen)
	return line, true
}

// SubmissionDraft reads the command Enter would submit, including the text
// after an editing cursor, without consuming the recorder's pending input.
func (r *Recorder) SubmissionDraft(screen Screen) (string, bool) {
	if r.skip {
		line, ok, known := r.screenDraft(screen)
		return line, ok && known
	}
	if !r.armed {
		return "", false
	}
	if line, _, _, ok := r.lineAt(screen, true); ok {
		return line, true
	}
	return r.submissionLine(screen)
}

func (r *Recorder) captureInputKnown() bool { return r.inputValid }

// InputBoundaryKnown reports a live, empty editable line whose start was
// observed. It does not authorize sending: the shell gate still classifies any
// nonempty text that history admission skipped.
func (r *Recorder) InputBoundaryKnown(screen Screen) bool {
	if screen.Alt() || screen.Scrolled() || !r.inputValid || r.armed || !r.skip {
		return false
	}
	_, y := screen.Cursor()
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < r.inputRows+2 {
		first--
	}
	row := first + r.inputRows
	if row > y || row < first {
		return false
	}
	if row != y {
		return false
	}
	return strings.TrimSpace(screen.Span(row, r.inputX, -1, false)) == ""
}

// OversizedDraft reports a line with input beyond the screen reconstruction
// window. The old anchor-name-only helpers must not map an unreadable line to
// an empty draft merely because the visible pane scrolled.
func (r *Recorder) OversizedDraft(screen Screen) bool {
	if screen.Alt() || screen.Scrolled() || !r.inputValid {
		return false
	}
	_, y := screen.Cursor()
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < maxRows {
		first--
	}
	return first+r.inputRows > y && first < y && strings.TrimSpace(screen.Span(y, 0, -1, false)) != ""
}

// screenDraft reads from the boundary captured at the first key, including
// wrapping and shells whose prompt does not end in $. known=false means only
// that no boundary exists; a known boundary with empty text is an empty draft.
func (r *Recorder) screenDraft(screen Screen) (string, bool, bool) {
	if screen.Alt() || screen.Scrolled() {
		return "", false, false
	}
	if !r.inputValid {
		return "", false, false
	}
	_, y := screen.Cursor()
	if r.inputRows > y {
		return "", false, false
	}
	first := y
	wrapped := screen.Wrapped
	span := screen.Span
	if full, ok := screen.(UnboundedScreen); ok {
		wrapped, span = full.WrappedUnbounded, full.SpanUnbounded
	}
	limit := 0
	if _, ok := screen.(UnboundedScreen); ok {
		limit = -65536
	}
	for first > limit && wrapped(first-1) {
		first--
	}
	// The boundary was captured at the first key's cursor row. A prompt that
	// arrived after a blank-screen first key moved the cursor to another line;
	// reading through the stale boundary would treat the prompt text as part
	// of the draft. Wrapped rows of the same logical line keep the anchor valid.
	if r.anchoredValid && first != r.anchoredY-r.inputRows {
		return "", false, false
	}
	startRow := first + r.inputRows
	if startRow > y || startRow < first {
		return "", false, false
	}
	var line strings.Builder
	for row := startRow; row <= y; row++ {
		start := 0
		if row == startRow {
			start = r.inputX
		}
		part := span(row, start, -1, false)
		if r.tainted {
			part = strings.TrimRight(part, "\r\n")
		}
		line.WriteString(part)
		if line.Len() > 65536 {
			return "", false, false
		}
	}
	text := strings.TrimRight(line.String(), " \t")
	return text, text != "", r.inputValid
}

// HasVisibleDraft reports whether the current screen still contains input
// after the prompt boundary captured for this edit. Unlike history collection,
// this also checks lines that have wrapped beyond the reconstruction limit.
func (r *Recorder) HasVisibleDraft(screen Screen) bool {
	if screen.Alt() || screen.Scrolled() || !r.inputValid {
		return false
	}
	_, y := screen.Cursor()
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < maxRows {
		first--
	}
	row := first + r.inputRows
	if row > y {
		return false
	}
	if row == y {
		return strings.TrimSpace(screen.Span(y, r.inputX, -1, true)) != ""
	}
	return true
}

// LineAllowingSuggestion is Line, except that a shell's own inline suggestion
// after the cursor does not hide the line. The completion list sits above or
// below the line and does not collide with inline shell predictions.
func (r *Recorder) LineAllowingSuggestion(screen Screen) (string, bool) {
	line, _, _, ok := r.lineAt(screen, true)
	return line, ok
}

// ShellSuggestion reports whether the shell is drawing an inline suggestion
// after the cursor on the line being typed. A right-hand prompt captured when
// the line began is not one.
func (r *Recorder) ShellSuggestion(screen Screen) bool {
	_, _, suggestion, ok := r.lineAt(screen, true)
	return ok && suggestion
}

// InputColumn is the column where the current line's input begins, just after
// the prompt on the cursor's row. It reports false exactly when
// LineAllowingSuggestion reports no line to read: the prompt end of a wrapped
// or scrolled line is not a fixed place to hang anything from.
func (r *Recorder) InputColumn(screen Screen) (int, bool) {
	if _, _, _, ok := r.lineAt(screen, true); !ok {
		return 0, false
	}
	return r.promptX, true
}

// LinePrompt is Line together with the text the line was typed after: the
// prompt, joined across the rows it wraps onto and with its trailing blanks
// dropped. Callers that must tell a shell's prompt from a program's are the
// ones that need it; it reports false exactly when Line does.
func (r *Recorder) LinePrompt(screen Screen) (string, string, bool) {
	line, prompt, _, ok := r.lineAt(screen, false)
	return line, prompt, ok
}

// LinePromptAllowingSuggestion is LinePrompt, except that a shell's own inline
// suggestion after the cursor does not hide the line.
func (r *Recorder) LinePromptAllowingSuggestion(screen Screen) (string, string, bool) {
	line, prompt, _, ok := r.lineAt(screen, true)
	return line, prompt, ok
}

// lineAt reads the current line and its prompt in one pass; see Line. It also
// reports whether the shell itself paints an inline suggestion after the
// cursor.
func (r *Recorder) lineAt(screen Screen, allowSuggestion bool) (line, promptText string, suggestion, ok bool) {
	if !r.armed || r.skip || r.multi || r.inPaste || screen.Alt() || screen.Scrolled() {
		return "", "", false, false
	}
	x, y := screen.Cursor()
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < maxRows {
		first--
	}
	if first+r.promptRows != y || x < r.promptX {
		return "", "", false, false
	}
	// The anchor captured at the first key must still name a prompt. A first key
	// typed on a blank screen anchors at the line's start; a prompt that arrived
	// later then reads as part of the command ("user@host:~$ rm …" as one word),
	// which hides the destructive word from every classifier. Trust the line only
	// when the anchored prefix still looks like a prompt.
	if anchored := strings.TrimSpace(screen.Span(y, 0, r.promptX, true)); anchored == "" || PasswordPrompt(anchored) || ProgramPrompt(anchored) {
		return "", "", false, false
	}
	wrapped := screen.Wrapped(y)
	untrimmed := strings.TrimSpace(screen.Span(y, x, -1, false))
	if !allowSuggestion && (wrapped || untrimmed != r.rightShown) {
		return "", "", false, false
	}
	checkEcho := allowSuggestion && (wrapped || strings.TrimSpace(screen.Span(y, x, -1, true)) != r.right)
	if checkEcho {
		// Span only trims grey at the end. An unchanged right prompt can
		// follow a default grey suggestion even without shell integration.
		greyBeforeRight := !wrapped && r.rightShown != "" && x < r.rightX &&
			strings.TrimRight(screen.Span(y, r.rightX, -1, false), " ") == r.rightShown &&
			screen.Span(y, x, r.rightX, true) == ""
		if r.tainted || (!greyBeforeRight && (!r.promptOwned || !screen.ShellSuggestion(y, x, r.right))) {
			return "", "", false, false
		}
	}
	suggestion = allowSuggestion && (checkEcho || untrimmed != r.rightShown)
	prompt := screen.Span(y, 0, r.promptX, true)
	if strings.TrimSpace(prompt) == "" {
		return "", "", false, false
	}
	var full strings.Builder
	for row := first; row < y; row++ {
		full.WriteString(screen.Span(row, 0, -1, false))
	}
	full.WriteString(prompt)
	context := full.String()
	// As in finish: the row above belongs to the question only when this
	// prompt could be the question's continuation (#799).
	if first > 0 && ProgramPrompt(prompt) {
		context = screen.Span(first-1, 0, -1, true) + " " + context
	}
	if PasswordPrompt(context) {
		return "", "", false, false
	}
	line = screen.Span(y, r.promptX, x, false)
	// Suggestion colors can also appear in syntax highlighting.
	// Require the echoed keys to reach exactly to the cursor.
	if checkEcho && line != string(r.typed) {
		return "", "", false, false
	}
	if strings.TrimSpace(line) == "" || line[0] == ' ' || line[0] == '\t' {
		return "", "", false, false
	}
	return line, full.String(), suggestion, true
}
