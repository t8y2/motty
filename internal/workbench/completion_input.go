package workbench

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"motty/internal/cmdhistory"
	"motty/internal/completion"
	"motty/internal/pathcomp"
	"motty/internal/term"
)

// A suggestion is proof about one echoed line, not permission to type into a
// session slot later reused by another terminal. Both presentation modes use
// the same proof and a single drain before writing.
type suggestionSnapshot struct {
	terminalInputConfirmation
	line string
	// manual records that a list opened by the shortcut under Off may accept a
	// row: closing the list clears that grant, so the proof carries it.
	manual            bool
	historyGeneration uint64
}

func (state *State) captureSuggestion(session *Session, line string) suggestionSnapshot {
	return suggestionSnapshot{
		terminalInputConfirmation: state.inputAsk(session),
		line:                      line,
		manual:                    state.completion.manual,
		historyGeneration:         state.completion.generation,
	}
}

func (state *State) suggestionOwner(snapshot suggestionSnapshot) *Session {
	session := state.inputOwnerAfterDrain(snapshot.sessionID, snapshot.owner)
	if session == nil || state.broadcasting(session.ID) || state.historyClearing() || (state.history.suggestOff && !snapshot.manual) {
		return nil
	}
	t := session.term
	if t.folderToken != snapshot.token || t.inputGuard.epoch != snapshot.epoch || t.promptVersion != snapshot.version {
		return nil
	}
	if state.completion.generation != snapshot.historyGeneration {
		return nil
	}
	if len(t.rx) > 0 {
		return nil
	}
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok || line != snapshot.line || cmdhistory.Secret(line) {
		return nil
	}
	return session
}

// cycleInFlightOwner revalidates a session whose Tab cycle still has an edit in
// flight: the caller has already drained queued output, so the screen has not
// reached pendingLine yet and the proof is the snapshot recorded when
// pendingLine was written plus suggestionPending itself.
func (state *State) cycleInFlightOwner(snapshot suggestionSnapshot, pendingLine string) *Session {
	session, ok := state.sessionByIDPointer(snapshot.sessionID)
	if !ok || snapshot.owner == nil || session.term != snapshot.owner {
		return nil
	}
	if state.broadcasting(session.ID) || state.historyClearing() || (state.history.suggestOff && !snapshot.manual) {
		return nil
	}
	t := session.term
	if t.folderToken != snapshot.token || t.inputGuard.epoch != snapshot.epoch || t.promptVersion != snapshot.version {
		return nil
	}
	if state.completion.generation != snapshot.historyGeneration {
		return nil
	}
	if len(t.rx) > 0 || cmdhistory.Secret(pendingLine) {
		return nil
	}
	if t.suggestionPending == nil || t.suggestionPending.line != pendingLine {
		return nil
	}
	if !state.completionEligible(session) {
		return nil
	}
	return session
}

// sendSuggestion types one suffix into the session. Catalog-sourced text is
// checked once more here, immediately before it becomes input: the importer
// already refuses unsafe tokens and values, and this keeps the last step before
// typing independent of the catalog's build.
func (state *State) sendSuggestion(session *Session, suffix string, fromCatalog bool) {
	if suffix == "" || len(suffix) > cmdhistory.MaxCommand || !utf8.ValidString(suffix) {
		return
	}
	if strings.IndexFunc(suffix, unicode.IsControl) >= 0 {
		return
	}
	if fromCatalog && !completion.SafeInsert(suffix) {
		return
	}
	// Draining again here could invalidate the proof after checking it. The
	// owner was drained immediately above, and broadcasting is not permitted.
	line, ok := session.term.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: session.term.screen})
	if !ok {
		return
	}
	if session.term.sendInput([]byte(suffix), false, true) {
		session.term.suggestionPending = &suggestionEcho{line: line + suffix, token: session.term.folderToken, epoch: session.term.inputGuard.epoch}
	}
}

// sendReplacement types a whole line in place of the text the prompt shows:
// Ctrl+U deletes back to the start of the line, then the line is typed as the
// user's own keys. Readline and zle bind Ctrl+U without any setup — it is the
// key Command+Backspace already stands for at a shell prompt (see
// term.CommandLineEdit) — and the caller proved a prompt with the cursor at the
// end of its line, so no full-screen program sees the chord. Only a row that
// named the typed text reaches here, a quick command's name, so what is deleted
// is exactly the label that was matched.
func (state *State) sendReplacement(session *Session, line string) {
	if line == "" || len(line) > cmdhistory.MaxCommand || !utf8.ValidString(line) {
		return
	}
	if strings.IndexFunc(line, unicode.IsControl) >= 0 {
		return
	}
	input := make([]byte, 0, len(line)+1)
	input = append(input, 0x15) // Ctrl+U: delete back to the start of the line.
	input = append(input, line...)
	if session.term.sendInput(input, false, true) {
		session.term.suggestionPending = &suggestionEcho{line: line, token: session.term.folderToken, epoch: session.term.inputGuard.epoch}
	}
}

// clearPromptLine deletes back to the start of the prompt line, the way
// accepting a name row does, and reports whether the key was sent. A row whose
// command is pasted, or one that opens the snippet send flow, needs the typed
// label gone first; if the key cannot be sent the row must do nothing rather
// than paste or send the command after the label.
func (state *State) clearPromptLine(session *Session) bool {
	if session == nil || session.term == nil {
		return false
	}
	return session.term.sendInput([]byte{0x15}, false, true)
}

// typeQuickCommand puts a quick command that cannot be typed as one line onto
// the prompt as a paste. Enter finishing a Tab cycle runs it, respecting the
// snippet's line-by-line setting; other acceptance leaves it for review.
//
// Templates keep the variables dialog; a multiline paste without bracketed
// paste keeps the snippet picker unless explicit line-by-line execution was
// selected.
func (state *State) typeQuickCommand(session *Session, index int, run bool) bool {
	if session == nil || session.term == nil || index < 0 || index >= len(state.snippets.list) {
		return false
	}
	entry := state.snippets.list[index]
	if entry.BoundHost != "" {
		return false
	}
	command := entry.Command
	if snippetHasVariables(command) {
		if !state.clearPromptLine(session) {
			return false
		}
		state.openSnippetVariablesDialog(index, session.ID, false)
		return true
	}
	multiline := strings.ContainsAny(command, "\r\n")
	if run && multiline && entry.Lines {
		if !state.clearPromptLine(session) {
			return false
		}
		return state.startPasteQueue(session, splitPasteLines(command), pasteOptions{submitLast: true, gap: pasteLineGap})
	}
	if multiline && !session.term.screen.Modes().BracketedPaste {
		if !state.clearPromptLine(session) {
			return false
		}
		state.openSnippetPickerAt(index)
		return true
	}
	if !state.clearPromptLine(session) {
		return false
	}
	input := term.EncodePaste(command, multiline)
	if run {
		input = append(input, '\r')
	}
	return state.typed(session, input)
}

// An accepted suffix must be echoed before the same screen can supply another
// suggestion. Otherwise two quick acceptance keys can append the suffix twice.
type suggestionEcho struct {
	line  string
	token string
	epoch uint64
}

func (state *State) reconcileSuggestionEcho(session *Session) {
	t := session.term
	pending := t.suggestionPending
	if pending == nil {
		return
	}
	if t.folderToken != pending.token || t.inputGuard.epoch != pending.epoch {
		t.suggestionPending = nil
		return
	}
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok {
		return
	}
	if line == pending.line || t.inputGuard.active && t.inputGuard.known && line == t.inputGuard.prefix {
		t.suggestionPending = nil
	}
}

// sendPathSuggestion types one path suffix into the session. The text came from
// a directory listing, which a server may shape; pathcomp.SafeInsert is the last
// check before it becomes input. The owner, line and prompt proof are the same
// as for a catalog suggestion, so a stale list never types.
func (state *State) sendPathSuggestion(session *Session, suffix string) {
	body := suffix
	if strings.HasPrefix(body, " ") {
		// A bare path command has no separator after it yet; the completion
		// supplies the one space and escapes the rest as usual.
		body = body[1:]
	}
	if body == "" || len(body) > pathcomp.MaxLineBytes || !utf8.ValidString(body) {
		return
	}
	if strings.IndexFunc(body, unicode.IsControl) >= 0 || !pathcomp.SafeInsert(body) {
		return
	}
	line, ok := session.term.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: session.term.screen})
	if !ok {
		return
	}
	if session.term.sendInput([]byte(suffix), false, true) {
		session.term.suggestionPending = &suggestionEcho{line: line + suffix, token: session.term.folderToken, epoch: session.term.inputGuard.epoch}
	}
}

// completionRowSafe reports whether a row's text may be typed at all. The
// catalog is rechecked as the last defence, as sendSuggestion does; a path is
// checked against the escape grammar it was built from; history and quick
// commands keep the control-character refusal.
func completionRowSafe(candidate completion.Candidate) bool {
	if candidate.SnippetSend {
		return candidate.SnippetIndex >= 0
	}
	insert := candidate.Insert
	if insert == "" || len(insert) > cmdhistory.MaxCommand || !utf8.ValidString(insert) {
		return false
	}
	if strings.IndexFunc(insert, unicode.IsControl) >= 0 {
		return false
	}
	switch {
	case candidate.FromCatalog:
		return completion.SafeInsert(insert)
	case candidate.Kind == completion.KindPath:
		body := strings.TrimPrefix(insert, " ")
		return body != "" && pathcomp.SafeInsert(body)
	}
	return true
}

// completionLineEdit is the keys that turn the prompt's current line into
// target: the part they do not share is erased and the rest typed. Editing the
// tail rather than the whole line keeps the user's own text untouched, which is
// the smaller change and does not rewrite the prompt.
func completionLineEdit(current, target string, backspace byte) []byte {
	shared := 0
	for shared < len(current) && shared < len(target) && current[shared] == target[shared] {
		shared++
	}
	for shared > 0 && shared < len(current) && !utf8.RuneStart(current[shared]) {
		shared--
	}
	erased := utf8.RuneCountInString(current[shared:])
	added := target[shared:]
	if erased == 0 && added == "" {
		return nil
	}
	edit := make([]byte, 0, erased+len(added))
	for range erased {
		edit = append(edit, backspace)
	}
	edit = append(edit, added...)
	return edit
}
