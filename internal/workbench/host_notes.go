package workbench

import (
	"strings"
	"unicode/utf8"
)

const (
	// maxHostNotes bounds the multiline notes attached to a host.
	maxHostNotes = 2000

	// maxHostNotesTooltipRunes and maxHostNotesTooltipLines keep hover
	// tooltips concise even when a host stores lengthy operational notes.
	maxHostNotesTooltipRunes = 600
	maxHostNotesTooltipLines = 12
)

// normalizeHostNotes converts line endings to LF and trims outer blank space.
func normalizeHostNotes(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	return strings.TrimSpace(value)
}

// validHostNotes reports whether value is an acceptable host description.
func validHostNotes(value string) bool {
	value = normalizeHostNotes(value)
	if utf8.RuneCountInString(value) > maxHostNotes {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool {
		return (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f
	})
}

// restoredHostNotes returns sanitized notes from saved configuration, or empty
// when the saved value is outside the allowed format or length.
func restoredHostNotes(value string) string {
	value = normalizeHostNotes(value)
	if !validHostNotes(value) {
		return ""
	}
	return value
}

// hostNotesTooltip returns the hover tooltip text for host, or empty when the
// host has no notes or Privacy Mode / reorder mode is active.
func (state *State) hostNotesTooltip(host Host) string {
	if state.hostPrivacy.enabled || host.Notes == "" || state.hostSort.enabled {
		return ""
	}
	if host.Notes == host.notesTipSource {
		return host.notesTip
	}
	return truncateHostNotesTooltip(normalizeHostNotes(host.Notes))
}

func truncateHostNotesTooltip(notes string) string {
	lines := 1
	runes := 0
	for index, r := range notes {
		if r == '\n' {
			lines++
			if lines > maxHostNotesTooltipLines {
				return strings.TrimRight(notes[:index], " \t\n") + "…"
			}
		}
		if runes >= maxHostNotesTooltipRunes {
			return strings.TrimRight(notes[:index], " \t\n") + "…"
		}
		runes++
	}
	return notes
}
