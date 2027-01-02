package workbench

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text/pinyin"
	"motty/internal/cmdhistory"
	"motty/internal/term"
)

// Inline command suggestions: the rest of a command that the line being typed
// most likely continues into, drawn dim after the cursor, taken with Right or
// End (a word at a time with Alt or Ctrl+Right). It comes from what the user
// typed and configured, never from the public catalog: a hint accepted with one
// key must not guess, and the completion list is where the catalog is offered.
//
// Ownership: the line comes from the emulator's screen and the candidates from
// the command history, both application state, and what is accepted is typed
// into the shell as the user's own keys. Nothing here is reusable desktop
// machinery, so nothing moved into Viva.
//
// A suggestion exists only where the recorder would also remember the line (a
// shell prompt that does not ask for a secret, a line that does not start with
// a blank), only while the history is on, and never beside a suggestion the
// shell draws itself.

// commandGhostEntries is the candidates for a session's host, newest first,
// prepared in the background and kept coherent with history changes.
func (state *State) commandGhostEntries(session *Session) []cmdhistory.Entry {
	if session == nil || state.historyClearing() {
		return nil
	}
	return state.history.ghost[historyKey(session)]
}

// everyGhostEntries is the candidates merged across every host, prepared in
// the background under the empty key (adoptCompletion asks for it beside the
// host's own). A host whose own history has no match for the line still
// suggests what the user typed elsewhere: the same machines often share one
// job (#219). The merged list holds this host's lines too, so a fallback hit
// may come from this host while its own cache is still loading; painting only
// reads what has landed and never starts that loading.
func (state *State) everyGhostEntries() []cmdhistory.Entry {
	if state.historyClearing() {
		return nil
	}
	return state.history.ghost[""]
}

// noteGhostCommand puts a command just remembered at the front of the cache,
// the host's own and the merged one, so the next host of the same job
// suggests it at once (#219). used is the moment it was recorded, so the list
// keeps showing the most recent use rather than the time of an older run.
func (state *State) noteGhostCommand(key, command string, used time.Time) {
	state.noteGhostEntry("", command, used)
	state.noteGhostEntry(key, command, used)
}

func (state *State) noteGhostEntry(key, command string, used time.Time) {
	entries, ok := state.history.ghost[key]
	if !ok {
		return
	}
	for index := range entries {
		if entries[index].Command == command {
			entry := entries[index]
			entry.Count++
			entry.Used = used
			copy(entries[1:index+1], entries[:index])
			entries[0] = entry
			return
		}
	}
	state.history.ghost[key] = append([]cmdhistory.Entry{{Command: command, Count: 1, Used: used}}, entries...)
}

// commandGhost is the rest of the command the line being typed in the session
// continues into, when one is to be offered. The host's history comes first;
// when it has no match, what the user typed on their other hosts is tried
// (#219), and a configured quick command is offered last (#320). The public
// catalog is left to the completion list: a hint taken with one key must not
// guess, and everything here is the user's own text.
func (state *State) commandGhost(session *Session, cursorVisible bool) (rest string, ok bool) {
	h := &state.history
	if h.suggestOff || h.inlineOff || session == nil || session.term == nil || session.term.shell == nil {
		return "", false
	}
	// Accepting is checked against one terminal's prompt and never typed into
	// several at once, so a suggestion that could not be accepted is not shown.
	if state.broadcasting(session.ID) {
		return "", false
	}
	t := session.term
	// Painting and accepting agree on the live prompt's presented position.
	// A scrolled command projection can hide it while the screen cursor is visible.
	if t.suggestionPending != nil || t.preedit.Composing || t.sync != nil || !cursorVisible {
		return "", false
	}
	// The completion list already names the candidates; a ghost beside it would
	// repeat them and make Tab ambiguous when it is the accept key.
	if state.completion.list.active {
		return "", false
	}
	if _, _, predicting := t.prediction.overlay(state.now()); predicting {
		return "", false
	}
	line, ok := t.recorder.Line(cmdhistory.TermScreen{Term: t.screen})
	if !ok {
		return "", false
	}
	// Without the shell's own marker the line may be a program's, not a shell
	// prompt; the ghost stays out of programs just as the list does (#783). The
	// prompt text is read only when there is no marker to trust: the integrated
	// path paints on every frame and must not allocate for it.
	if !t.inputGuard.active {
		if _, prompt, ok := t.recorder.LinePrompt(cmdhistory.TermScreen{Term: t.screen}); !ok || cmdhistory.ProgramPrompt(prompt) {
			return "", false
		}
	}
	if h.on && state.historyAvailable(session) && !session.host.NoHistory {
		if rest, ok := cmdhistory.Suggest(state.commandGhostEntries(session), line); ok {
			return rest, true
		}
		if rest, ok := cmdhistory.Suggest(state.everyGhostEntries(), line); ok {
			return rest, true
		}
	}
	if !session.host.NoHistory {
		return state.snippetGhost(line)
	}
	return "", false
}

// snippetGhost is the rest of a configured quick command the line continues
// into (#1084). Only one candidate is offered, and only when it is a single
// line that can be typed as it stands: a command with template variables or
// several lines is not something the user can finish by accepting a hint. The
// list names every candidate instead, so it stays useful when several quick
// commands share a prefix.
func (state *State) snippetGhost(line string) (string, bool) {
	if !snippetHintLine(line) {
		return "", false
	}
	match := ""
	for _, entry := range state.snippets.list {
		command := entry.Command
		if entry.BoundHost != "" || !snippetHintCandidate(line, command) {
			continue
		}
		if match != "" && match != command {
			// Two quick commands share this start: the hint would have to
			// guess which one the user means.
			return "", false
		}
		match = command
	}
	if match == "" {
		return "", false
	}
	return match[len(line):], true
}

// snippetHintLine reports whether a line may be continued by a quick command at
// all. A leading blank keeps a command out of the terminal's history, and a
// secret-looking line is never suggested; both rules are the ghost's and the
// list's alike.
func snippetHintLine(line string) bool {
	return line != "" && !strings.HasPrefix(line, " ") && !cmdhistory.Secret(line)
}

// snippetHintCandidate reports whether a configured quick command may be offered
// as the continuation of the line, by the inline ghost and by the completion
// list alike (#1084, #1200). It must be a single line longer than the typed
// prefix that can be typed as it stands: template variables are the snippet
// picker's job, and a secret-looking command is never suggested.
func snippetHintCandidate(line, command string) bool {
	if len(command) <= len(line) || !strings.HasPrefix(command, line) {
		return false
	}
	return snippetTypable(command)
}

// snippetNamePrefixCandidate reports whether the line names a configured quick
// command by the start of the name the user gave it (#2020). A name is a label,
// not part of the command it stands for, so the workbench replaces the typed
// text with the command instead of continuing it. The match is case-sensitive
// on purpose: the same text is real terminal input, so a label that differs
// only in case must not take over a command the user is typing.
func snippetNamePrefixCandidate(line string, entry snippet) bool {
	if entry.Name == "" || !strings.HasPrefix(entry.Name, line) {
		return false
	}
	return snippetNameUsable(entry)
}

// snippetNameKeywordCandidate reports whether the line names a keyword inside
// the quick command's name (#2156). The label is searched like text, not only
// from its start, so "缓存" finds "更新系统并删除更新后的缓存". Every other
// rule is the name match's own: a prefix wins because it says more, and a
// secret-looking command is never named.
func snippetNameKeywordCandidate(line string, entry snippet) bool {
	if entry.Name == "" || strings.HasPrefix(entry.Name, line) {
		return false
	}
	return snippetNameUsable(entry) && snippetKeyword(line, entry.Name)
}

// snippetNamePinyinCandidate reports whether the line spells part of the quick
// command's name in pinyin (#2913): "gj" and "guanji" both find 关机, the way the
// connect picker finds 北京 by "bj". A Chinese name is otherwise only reachable
// with the input method switched on, so the reading gives a keyboard without it
// a path in. Only a lower-case Latin or digit line is read this way: the typed
// text is real terminal input, and a label in upper case must not be taken over
// by a reading the user did not spell. A prefix or keyword of the name keeps
// its place, so the stronger name match is listed once.
func snippetNamePinyinCandidate(line string, entry snippet) bool {
	if !pinyinKeyword(line) {
		return false
	}
	if snippetNamePrefixCandidate(line, entry) || snippetNameKeywordCandidate(line, entry) {
		return false
	}
	return snippetNameUsable(entry) && pinyin.Match(entry.Name, line)
}

// pinyinKeyword reports whether line may be read as a pinyin keyword: two or
// more lower-case Latin letters or digits. One letter would match too many
// names, and any other byte is not part of a spelling.
func pinyinKeyword(line string) bool {
	if len(line) < 2 {
		return false
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// snippetNameUsable reports whether a name match may be offered at all: the
// snippet has a label and a command, the command is not hidden from history by
// a leading blank, and it does not look like it carries a secret. Whether the
// command can be typed as one line decides only how accepting the row behaves.
func snippetNameUsable(entry snippet) bool {
	if entry.Name == "" || entry.Command == "" {
		return false
	}
	// A leading blank keeps a command out of history, and the recorder refuses
	// such a line: a replacement could never be read back as typed text.
	if strings.HasPrefix(entry.Command, " ") || strings.HasPrefix(entry.Command, "\t") {
		return false
	}
	return !cmdhistory.Secret(entry.Command)
}

// snippetKeyword reports whether line names a word inside name. Chinese text
// has no word boundaries and matches anywhere; a Latin word must start a word,
// so a fragment inside another one ("rod" in "prod") cannot take over the line.
// A label that mixes scripts without a space ("检测bbr是否开启") still starts a
// Latin word after the Chinese text, so its English part is found too.
// A keyword is at least two runes and holds no spaces: one letter or a whole
// command line would match too much to be offered automatically.
func snippetKeyword(line, name string) bool {
	if utf8.RuneCountInString(line) < 2 || strings.Contains(line, " ") {
		return false
	}
	anyPosition := false
	for _, r := range line {
		if r >= 0x80 {
			anyPosition = true
			break
		}
	}
	for start := 0; start <= len(name)-len(line); {
		index := strings.Index(name[start:], line)
		if index < 0 {
			return false
		}
		at := start + index
		if anyPosition || wordBoundaryBefore(name, at) {
			return true
		}
		start = at + 1
	}
	return false
}

// wordBoundaryBefore reports whether at starts a word of name. A Latin keyword
// is bounded only by a character outside Latin letters and digits: a CJK
// character ends the Latin word it sits beside, while a Latin letter keeps a
// fragment inside a word unreachable.
func wordBoundaryBefore(name string, at int) bool {
	r, _ := utf8.DecodeLastRuneInString(name[:at])
	return !unicode.Is(unicode.Latin, r) && !unicode.IsDigit(r)
}

// snippetTypable reports whether command can become the completed line as the
// user's own keys: one line, no unresolved template, nothing secret-looking, and
// within the terminal's command limit.
func snippetTypable(command string) bool {
	if len(command) > cmdhistory.MaxCommand {
		return false
	}
	if strings.ContainsAny(command, "\r\n") || cmdhistory.Secret(command) {
		return false
	}
	// A command without "{{" cannot hold a variable: the cheap check keeps the
	// regexp scan, which allocates, off the every-frame paint path.
	return !strings.Contains(command, "{{") || !snippetHasVariables(command)
}

// acceptGhost types the offered text, or its first word, into the shell. It
// reports false when there is nothing on offer, leaving the key to the shell.
func (state *State) acceptGhost(session *Session, word bool) bool {
	rest, ok := state.commandGhost(session, session.term.presentedCursor().Visible)
	if !ok {
		return false
	}
	line, ok := session.term.recorder.Line(cmdhistory.TermScreen{Term: session.term.screen})
	if !ok {
		return true
	}
	snapshot := state.captureSuggestion(session, line)
	current := state.suggestionOwner(snapshot)
	if current == nil {
		return true
	}
	// Unlike the initial paint, this lookup sees all output already queued.
	// A rejected acceptance is consumed; it must not become a program key.
	now, ok := state.commandGhost(current, current.term.presentedCursor().Visible)
	if !ok || now != rest {
		return true
	}
	if word {
		rest = firstWord(rest)
	}
	state.sendSuggestion(current, rest, false)
	return true
}

// firstWord is the leading blanks of text and the word after them.
func firstWord(text string) string {
	end := 0
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsSpace(r) {
			break
		}
		end += size
	}
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if unicode.IsSpace(r) {
			break
		}
		end += size
	}
	return text[:end]
}

// ghostKey takes the keys that accept a suggestion. The whole-line key is the
// user's binding (Right until they choose another); End stays an alias of the
// shipped default, and Alt or Control with Right takes one word whatever the
// binding is.
func (state *State) ghostKey(session *Session, event gfx.KeyEvent) bool {
	if event.Release || event.Repeat || session.term.screen.KeyboardFlags() != 0 {
		return false
	}
	chord, ok := keymap.FromEvent(event)
	if !ok {
		return false
	}
	accept := state.shortcuts.chords.Chord(shortcutAcceptSuggestion)
	var word bool
	switch {
	case accept.Valid() && chord == accept,
		accept == (keymap.Chord{Key: gfx.KeyRight}) && chord == (keymap.Chord{Key: gfx.KeyEnd}):
		// Accept the whole suggestion.
	case event.Key == gfx.KeyRight && event.Modifiers != 0 &&
		event.Modifiers&^(gfx.ModifierAlt|gfx.ModifierControl) == 0:
		word = true
	default:
		return false
	}
	if !state.acceptGhost(session, word) {
		return false
	}
	session.term.noteAcceptedKey(event)
	return true
}

// paintGhost draws the suggestion after the cursor, clipped before whatever
// the shell has drawn further along the row (a right-hand prompt) and the edge.
// It returns the cells it painted and the first column the badge beside it must
// not cross, or painted false when nothing was drawn.
func (state *State) paintGhost(canvas *gfx.Canvas, t *terminal, geometry terminalGeometry, cursor term.Cursor, rest string, cursorShown bool) (used, limit int, painted bool) {
	cols, _ := t.presentedSize()
	limit = cols
	// cursor is in presented coordinates: with command blocks it indexes the
	// projection, which can run past the screen's last row (#4650).
	cells := t.presentedRow(cursor.Y).Cells
	for column := cursor.X; column < len(cells) && column < cols; column++ {
		if r := cells[column].R; r != 0 && r != ' ' {
			limit = column - 1
			break
		}
	}
	available := limit - cursor.X
	if available <= 0 {
		return 0, 0, false
	}
	var runs []gfx.TextRun
	var shown strings.Builder
	for _, r := range rest {
		width := term.Width(r)
		if width <= 0 || r < 0x20 || r == 0x7f {
			break
		}
		if used+width > available {
			break
		}
		runs = append(runs, gfx.TextRun{Column: int32(used), Bytes: int32(utf8.RuneLen(r)), Cells: int32(width), Color: withAlpha(state.termPal.termFG, 0.42)})
		shown.WriteRune(r)
		used += width
	}
	if used == 0 {
		return 0, 0, false
	}
	if cursorShown {
		// A block cursor covers the first cell: its character takes the cursor's
		// own contrast.
		runs[0].Color = state.termPal.terminal
	}
	style := gfx.TextStyle{Size: state.terminalFontSize, Color: state.termPal.termFG, MonoFace: state.terminalFontFace}
	x := geometry.left + float32(cursor.X)*state.cellWidth
	y := geometry.top + float32(cursor.Y)*state.cellHeight
	canvas.LabelRuns(shown.String(), gfx.Rect{X: x, Y: y, Width: float32(used) * state.cellWidth, Height: state.cellHeight}, style, state.cellWidth, runs)
	return used, limit, true
}
