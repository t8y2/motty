package workbench

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
)

// An @name in a message to the assistant brings that session's recent terminal
// text along with the question, so the assistant need not be told to go and read
// it and the user decides which hosts it sees. The name is the tab's title with
// spaces made into dashes. Titles may repeat, so a name shared by several tabs
// is numbered once when the title is assigned; the menu offers that exact token.

const (
	maxMentionSuggestions = 5
	// defaultMentionLines is how much of a mentioned session is sent when the
	// user has turned off the automatic context, which is about the active tab.
	defaultMentionLines = 60
)

type mentionName struct {
	noteReference *aiNoteReference
	name          string
	title         string // exactly the visible terminal/tab title
	session       uint32
	detail        string // address shown beside the tab's title
}

// mentionSlug is a title written as one word.
func mentionSlug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.TrimSpace(title) {
		if mentionRune(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), ".:-")
}

func mentionRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' || r == ':'
}

// Chinese prose can directly precede @. Keep ASCII e-mail-like words out of
// the parsed references; choosing a suggestion after one inserts a separator.
func mentionEmailPrefix(r rune) bool {
	return r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-+", r))
}

// sessionMentionName is the @ token assigned to a session. Older states and
// sessions built directly in tests have none; fall back to the title's slug.
func sessionMentionName(session *Session) string {
	if session.Mention != "" {
		return session.Mention
	}
	name := mentionSlug(session.Title)
	if name == "" {
		name = "session-" + sessionHandle(session.ID)
	}
	return name
}

// mentionNames is the name of every session a message can mention.
func (state *State) mentionNames(dst []mentionName) []mentionName {
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term == nil {
			continue
		}
		dst = append(dst, mentionName{name: sessionMentionName(session), title: session.Title, session: session.ID, detail: session.Address})
	}
	return dst
}

// findMentions lists the sessions a message names, in order of first mention.
// Backtick code spans and fenced code blocks are skipped so literal paths or
// pasted code containing /@name/ never resolve as session mentions.
func findMentions(message string, names []mentionName) []uint32 {
	var found []uint32
	runes := []rune(message)
	for at := 0; at < len(runes); at++ {
		if runes[at] == '`' {
			next, _ := skipMarkdownCodeSpan(runes, at)
			at = next - 1
			continue
		}
		if runes[at] != '@' || at > 0 && mentionEmailPrefix(runes[at-1]) {
			continue // an e-mail address is not a mention
		}
		end := at + 1
		for end < len(runes) && mentionRune(runes[end]) {
			end++
		}
		word := strings.TrimRight(string(runes[at+1:end]), ".:-")
		for _, candidate := range names {
			if !strings.EqualFold(candidate.name, word) {
				continue
			}
			already := false
			for _, id := range found {
				already = already || id == candidate.session
			}
			if !already {
				found = append(found, candidate.session)
			}
			break
		}
		at = end - 1
	}
	return found
}

// skipMarkdownCodeSpan advances past a Markdown backtick code span (or fenced
// code block with a matching closing fence) starting at runes[at]. When no
// closing delimiter matches in the same paragraph, it advances past only the
// opening backtick run so following prose is still scanned normally.
func skipMarkdownCodeSpan(runes []rune, at int) (int, bool) {
	if at < 0 || at >= len(runes) || runes[at] != '`' {
		return at, false
	}
	openEnd := at
	for openEnd < len(runes) && runes[openEnd] == '`' {
		openEnd++
	}
	n := openEnd - at

	if n >= 3 && atCodeFenceLineStart(runes, at) {
		lineEnd := openEnd
		hasBacktick := false
		for lineEnd < len(runes) && runes[lineEnd] != '\n' {
			if runes[lineEnd] == '`' {
				hasBacktick = true
				break
			}
			lineEnd++
		}
		if !hasBacktick {
			i := lineEnd
			if i < len(runes) && runes[i] == '\n' {
				i++
			}
			for i < len(runes) {
				nextLine := i
				for nextLine < len(runes) && runes[nextLine] != '\n' {
					nextLine++
				}
				if isClosingBacktickFence(runes[i:nextLine], n) {
					if nextLine < len(runes) && runes[nextLine] == '\n' {
						return nextLine + 1, true
					}
					return nextLine, true
				}
				if nextLine < len(runes) {
					i = nextLine + 1
				} else {
					i = nextLine
				}
			}
			// An unclosed fenced code block extends to EOF per CommonMark; do not
			// fall through and let inline backticks on an interior line close it.
			return len(runes), true
		}
	}

	for j := openEnd; j < len(runes); {
		if markdownParagraphBreak(runes, j) {
			break
		}
		if runes[j] != '`' {
			j++
			continue
		}
		closeEnd := j
		for closeEnd < len(runes) && runes[closeEnd] == '`' {
			closeEnd++
		}
		if closeEnd-j == n {
			return closeEnd, true
		}
		j = closeEnd
	}
	return openEnd, false
}

func markdownParagraphBreak(runes []rune, at int) bool {
	if runes[at] != '\n' && runes[at] != '\r' {
		return false
	}
	at++
	if runes[at-1] == '\r' && at < len(runes) && runes[at] == '\n' {
		at++
	}
	for at < len(runes) && (runes[at] == ' ' || runes[at] == '\t') {
		at++
	}
	return at < len(runes) && (runes[at] == '\n' || runes[at] == '\r')
}

func atCodeFenceLineStart(runes []rune, at int) bool {
	spaces := 0
	for i := at - 1; i >= 0; i-- {
		if runes[i] == '\n' {
			return true
		}
		if runes[i] == ' ' && spaces < 3 {
			spaces++
			continue
		}
		return false
	}
	return true
}

func isClosingBacktickFence(line []rune, minTicks int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	ticks := 0
	for i < len(line) && line[i] == '`' {
		ticks++
		i++
	}
	if ticks < minTicks {
		return false
	}
	for i < len(line) {
		if line[i] != ' ' && line[i] != '\t' && line[i] != '\r' {
			return false
		}
		i++
	}
	return true
}

// aiMentionContext is the terminal text of this request's captured references,
// except the one aiContext already sent. Context and tools share the same set.
func (state *State) aiMentionContext(references []gate.SessionInfo, skip uint32) string {
	if len(references) == 0 {
		return ""
	}
	lines := state.ai.settings.contextLines
	if lines <= 0 {
		lines = defaultMentionLines
	}
	var b strings.Builder
	for _, reference := range references {
		session, err := state.aiSession(reference.ID)
		if err != nil || session.term == nil || session.ID == skip {
			continue
		}
		text := lastLines(session.term.screen.Text(), lines)
		if text == "" {
			text = "(empty)"
		}
		if state.ai.settings.redact {
			text = agent.Redact(text)
		}
		fmt.Fprintf(&b, "\n\n[Terminal of session %s: %s (%s), last lines:]\n[Session metadata: session_id=%q %s]\n%s", sessionHandle(session.ID), session.Title, session.Address, sessionHandle(session.ID), gate.SessionHostMetadata(state.aiSessionInfo(session)), text)
	}
	return b.String()
}

// mentionQuery is the @word the caret is at the end of, with the range it takes
// in the message box. It is only a candidate: whether it names a session is for
// the list to say.
func (state *State) mentionQuery() (partial string, span text.Range, ok bool) {
	input := &state.ai.input
	runes := []rune(input.String())
	caret := input.Selection().End
	if caret > len(runes) || input.Selection().Start != caret {
		return "", text.Range{}, false
	}
	start := caret
	for start > 0 && (mentionRune(runes[start-1]) || runes[start-1] == '/') {
		start--
	}
	if start == 0 || runes[start-1] != '@' {
		return "", text.Range{}, false
	}
	partial = string(runes[start:caret])
	if strings.Contains(partial, "/") && !noteReferenceAllowsSlash(partial) && !strings.HasPrefix(strings.ToLower(partial), "note") {
		return "", text.Range{}, false
	}
	return partial, text.Range{Start: start - 1, End: caret}, true
}

// mentionSuggestions fills dst with the sessions whose names start with what is
// typed after an @, or contain it when none start with it.
func (state *State) mentionSuggestions(dst []mentionName) ([]mentionName, text.Range) {
	partial, span, ok := state.mentionQuery()
	if !ok {
		return dst[:0], text.Range{}
	}
	if strings.HasPrefix(strings.ToLower(partial), "note") {
		return state.noteMentionSuggestions(dst, partial), span
	}
	var all [16]mentionName
	names := append(state.mentionNames(all[:0]), state.noteMentionNames()...)
	partial = strings.ToLower(partial)
	dst = dst[:0]
	for _, name := range names {
		if strings.HasPrefix(strings.ToLower(name.name), partial) && len(dst) < cap(dst) {
			dst = append(dst, name)
		}
	}
	if len(dst) == 0 && partial != "" {
		for _, name := range names {
			if strings.Contains(strings.ToLower(name.name), partial) && len(dst) < cap(dst) {
				dst = append(dst, name)
			}
		}
	}
	return dst, span
}

// Refresh before handling a key as native editing can precede the next paint.
func (state *State) aiSyncMentions() {
	panel, input := &state.ai.panel, &state.ai.input
	value, selection := input.String(), input.Selection()
	changed := panel.mentionText != value || panel.mentionSelection != selection
	var selected string
	if changed {
		panel.mentionText, panel.mentionSelection = value, selection
		panel.mentionDismissed = false
	} else if panel.mentionIndex >= 0 && panel.mentionIndex < len(panel.mentions) {
		selected = panel.mentions[panel.mentionIndex].name
	}
	panel.mentionIndex = 0
	if _, composing := input.Composition(); composing || panel.mentionDismissed {
		panel.mentions = panel.mentions[:0]
		return
	}
	panel.mentions, _ = state.mentionSuggestions(panel.mentionBuf[:0])
	for index, name := range panel.mentions {
		if name.name == selected {
			panel.mentionIndex = index
			break
		}
	}
}

func (state *State) aiAcceptSelectedMention() bool {
	state.aiSyncMentions()
	panel := &state.ai.panel
	if len(panel.mentions) == 0 || panel.modelMenu || panel.targetOpen {
		return false
	}
	state.acceptMention(panel.mentions[panel.mentionIndex].name)
	return true
}

func (state *State) aiMentionKey(event gfx.KeyEvent) bool {
	if event.Target != hitAIInput && event.Target.Scope() != hitAIMentions || event.Modifiers != 0 {
		return false
	}
	state.aiSyncMentions()
	panel := &state.ai.panel
	if len(panel.mentions) == 0 || panel.modelMenu || panel.targetOpen {
		return false
	}
	if index, ok := event.Target.In(hitAIMentions); ok && index < len(panel.mentions) {
		panel.mentionIndex = index
	}
	switch event.Key {
	case gfx.KeyDown:
		panel.mentionIndex = (panel.mentionIndex + 1) % len(panel.mentions)
	case gfx.KeyUp:
		panel.mentionIndex = (panel.mentionIndex + len(panel.mentions) - 1) % len(panel.mentions)
	case gfx.KeyEnter, gfx.KeyTab:
		if !event.Repeat {
			state.acceptMention(panel.mentions[panel.mentionIndex].name)
		}
	case gfx.KeyEscape:
		panel.mentionDismissed = true
		panel.mentions = panel.mentions[:0]
	default:
		return false
	}
	return true
}

// acceptMention puts a suggested name in place of what was typed after the @.
func (state *State) acceptMention(name string) {
	_, span, ok := state.mentionQuery()
	if !ok {
		return
	}
	input := &state.ai.input
	prefix := ""
	if runes := []rune(input.String()); span.Start > 0 && mentionEmailPrefix(runes[span.Start-1]) {
		prefix = " "
	}
	state.aiRememberNoteMention(name)
	input.SetSelection(span)
	input.Insert(prefix + "@" + name + " ")
}
