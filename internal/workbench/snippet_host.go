package workbench

import (
	"strings"

	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// Use the saved catalog identity throughout. An unavailable selection still
// names a bound command: dropping it would send to an unrelated terminal.
func (state *State) snippetHostName(id string) string {
	if id == "" {
		return state.messages.Tools.SnippetUnbound
	}
	if h, ok := state.hostByCatalogID(id); ok && h.savedShellTarget() {
		return state.hostPrivacySemanticLabel(h)
	}
	return state.messages.Tools.SnippetMissingHost
}

func (state *State) declareSnippetHost(entry *snippet) {
	inline, m := &state.snippets.inline, state.messages
	inline.hostChoices = append(inline.hostChoices[:0], "")
	found := entry.BoundHost == ""
	for i := range state.hosts {
		h := &state.hosts[i]
		if h.savedShellTarget() {
			inline.hostChoices = append(inline.hostChoices, h.CatalogID)
			found = found || h.CatalogID == entry.BoundHost
		}
	}
	if !found {
		inline.hostChoices = append(inline.hostChoices, entry.BoundHost)
	}
	inline.hostChoice = entry.BoundHost
	ui.FormField(&inline.hostForm, m.Tools.SnippetHost).Grow(1).Height(dialogRowHeight(ui.PageTheme())).Children(func() {
		ui.Combobox(&inline.hostChoice, inline.hostChoices, state.snippetHostName, m.Tools.SnippetHost).
			Describe(func(i int) ui.ComboboxOption {
				h, ok := state.hostByCatalogID(inline.hostChoices[i])
				if !ok || !h.savedShellTarget() || state.hostPrivacy.enabled {
					return ui.ComboboxOption{}
				}
				detail := state.hostsPanelPrivacyAddress(h)
				if group := strings.TrimSpace(h.Group); group != "" {
					detail = group + " · " + detail
				}
				return ui.ComboboxOption{Label: h.Label, Detail: detail}
			}).Placeholder(m.HostPickerSearch).Empty(m.HostPickerNoMatches).FillWidth()
	})
	if inline.hostChoice != entry.BoundHost {
		candidate := *entry
		candidate.BoundHost = inline.hostChoice
		if !inline.draft && !snippetRecordFits(candidate, state.snippets.selected) {
			state.showActionWarning(m.Tools.SnippetsTitle, m.Tools.SnippetErrorTooLong)
			return
		}
		entry.BoundHost = candidate.BoundHost
		inline.loadedSnap.BoundHost = candidate.BoundHost
		if !inline.draft {
			state.save()
		}
	}
}

// boundSnippet exists only from an explicit send until this new shell's
// first idle prompt after initialization. It never travels with a restored tab.
type boundSnippet struct {
	entry   snippet
	command string
}

func (state *State) startBoundSnippet(index int, fromPage bool) bool {
	entry := state.snippets.list[index]
	if snippetHasVariables(entry.Command) {
		if h, ok := state.hostByCatalogID(entry.BoundHost); !ok || !h.savedShellTarget() {
			state.showActionWarning(state.messages.Tools.SnippetsTitle, state.messages.Tools.SnippetMissingHost)
			return false
		}
		state.openSnippetVariablesDialog(index, 0, fromPage)
		return true
	}
	return state.openBoundSnippet(entry, entry.Command)
}

func (state *State) openBoundSnippet(entry snippet, command string) bool {
	h, ok := state.hostByCatalogID(entry.BoundHost)
	m := state.messages.Tools
	if !ok || !h.savedShellTarget() {
		state.showActionWarning(m.SnippetsTitle, m.SnippetMissingHost)
		return false
	}
	if state.appAccessBlocked() || state.desktopTerminalPending() || state.pendingContainer != nil || state.pendingMux.name != "" {
		state.showActionWarning(m.SnippetsTitle, m.SnippetCancelled)
		return false
	}
	pending := &boundSnippet{entry: entry, command: command}
	s := state.createHostSessionWithConnection(h, state.sessionAddress(h), nil, "", nil, pending)
	if s == nil {
		state.showActionWarning(m.SnippetsTitle, m.SnippetCancelled)
		return false
	}
	if state.modal == modalNone {
		state.returnKeyboardToTerminal()
	}
	return true
}

// Recheck the saved identity, the account actually dialed and the command
// after authentication. Neither focus nor a matching display name is authority.
func (state *State) boundSnippetMatches(s *Session, b *boundSnippet) bool {
	h, ok := state.hostByCatalogID(b.entry.BoundHost)
	if !ok || !h.savedShellTarget() || h.ID != s.HostID || s.host.CatalogID != h.CatalogID ||
		s.containerCommand != "" || s.usesLoginSteps() || s.muxName != "" || s.phase != sshconn.PhaseConnected {
		return false
	}
	h = state.withAskedUser(s.host, h)
	if !sameEndpoint(h, s.host) || s.dialedTarget != (sshconn.Endpoint{Host: h.Address, Port: port22(h.Port), User: state.login(h)}) {
		return false
	}
	i := state.snippetIndexByRecordID(b.entry.recordID)
	return i >= 0 && snippetsSameContent(state.snippets.list[i], b.entry)
}

func (state *State) cancelBoundSnippet(t *terminal) {
	if t.login.bound != nil {
		t.login.bound = nil
		state.showActionWarning(state.messages.Tools.SnippetsTitle, state.messages.Tools.SnippetCancelled)
	}
}

func (state *State) deliverBoundSnippet(s *Session) {
	t := s.term
	b := t.login.bound
	if !state.boundSnippetMatches(s, b) || t.transferHoldsInput || t.preedit.Composing || t.exec != nil ||
		t.screen.KeyboardFlags() != 0 || t.pasteQueue.active || t.screen.Modes().AltScreen {
		state.cancelBoundSnippet(t)
		return
	}
	t.login = loginCommand{results: t.login.results}
	state.deliverSnippet(b.entry, b.command, s)
}

func (state *State) snippetTargetDetail(entry *snippet) string {
	detail := snippetDetail(entry)
	if entry.BoundHost == "" {
		return detail
	}
	return strings.TrimSpace(state.snippetHostName(entry.BoundHost) + "  " + detail)
}
