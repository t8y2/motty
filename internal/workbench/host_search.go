package workbench

import (
	"strings"

	"github.com/vivaui/viva/text/pinyin"
)

// matchesSearchWords requires every lowercased word somewhere in the
// lowercased searchable text, regardless of order.
func matchesSearchWords(search string, words []string) bool {
	for _, word := range words {
		if !strings.Contains(search, word) {
			return false
		}
	}
	return true
}

var settingsSearchModeChoices = [...]bool{false, true}

func (state *State) settingsSearchModeLabel(exact bool) string {
	if exact {
		return state.messages.SettingsSearchModeExact
	}
	return state.messages.SettingsSearchModeFuzzy
}

// applySearchMode propagates state.exactSearch to every active host search,
// panel filter, and cached command palette view.
func (state *State) applySearchMode() {
	state.syncVisible()
	state.hostsPanel.groups.setExact(state.exactSearch)
	state.commandPalette.filtered = false
	state.rebuildHostsPanelRows()
	if state.snippets.treeSearch.String() != "" {
		state.rebuildSnippetTreeRows()
	}
}

// matchesHost looks for every word in the same host using fuzzy matching
// (literal substrings plus pinyin on label, group, tags, and notes).
func matchesHost(host Host, words []string) bool {
	return matchesHostWithMode(host, words, false)
}

var imeApostropheReplacer = strings.NewReplacer("'", "", "’", "")

// normalizePinyinQuery removes IME syllable separators (such as ' or ’ in
// "t'y" during Chinese IME composition) before calling pinyin.Match.
func normalizePinyinQuery(word string) string {
	if !strings.ContainsAny(word, "'’") {
		return word
	}
	return imeApostropheReplacer.Replace(word)
}

// matchesHostWithMode looks for every word in the same host, allowing different
// words to match different fields. When exact is false, pinyin matching applies
// to Chinese text in label, group, tags, and notes so mixed queries like "bj",
// "bjwin", or IME-composed "b'j" find "北京Windows".
func matchesHostWithMode(host Host, words []string, exact bool) bool {
	values := [...]string{
		strings.ToLower(host.Label), strings.ToLower(host.Address), strings.ToLower(host.User),
		strings.ToLower(host.Group), strings.ToLower(host.Tags), strings.ToLower(host.Notes),
		strings.ToLower(host.Icon.String()),
	}
	pinyinFields := [...]string{
		host.Label, host.Group, host.Tags, host.Notes,
	}
	for _, word := range words {
		found := false
		for _, value := range values {
			if strings.Contains(value, word) {
				found = true
				break
			}
		}
		if !found && !exact {
			normalized := normalizePinyinQuery(word)
			for _, field := range pinyinFields {
				if pinyin.Match(field, normalized) {
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}
