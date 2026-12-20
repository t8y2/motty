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

// hostTagsAndNotesTooltip keeps the session manager and new-tab picker on the
// same line and length limits, including the localized tag label.
func hostTagsAndNotesTooltip(label, tags, notes string) string {
	if tags == "" {
		return notes
	}
	if notes == "" {
		return label + ": " + tags
	}
	return truncateHostNotesTooltip(label + ": " + tags + "\n" + notes)
}

// hostInfoTooltip joins the full name and connection of a host with its tags
// and notes, so a truncated row still tells the user who it signs in as and
// where it connects when hovered. Empty tail fields leave no blank line.
func hostInfoTooltip(name, connection, tagLabel, tags, notes string) string {
	tail := hostTagsAndNotesTooltip(tagLabel, tags, notes)
	var b strings.Builder
	b.Grow(len(name) + 1 + len(connection) + 1 + len(tail))
	if name != "" {
		b.WriteString(name)
		b.WriteByte('\n')
	}
	b.WriteString(connection)
	if tail != "" {
		b.WriteByte('\n')
		b.WriteString(tail)
	}
	return b.String()
}

// hostTipCache keeps a host row's hover tooltip between paints. Drawers are
// reused as rows scroll or hosts change, so the tip is rebuilt only when one
// of the fields it reads has changed.
type hostTipCache struct {
	valid         bool
	name          string
	hint          string
	protocol      hostProtocol
	address       string
	port          uint16
	user          string
	login         string
	protocolLabel string
	distribution  string
	local         bool
	tagLabel      string
	tags          string
	notes         string
}

// tooltip returns the hover tip of host, or empty while privacy mode or
// reorder mode hides or suppresses host facts.
func (c *hostTipCache) tooltip(state *State, host Host) string {
	if state.hostPrivacy.enabled || state.hostSort.enabled {
		return ""
	}
	name := host.Label
	tags := strings.TrimSpace(host.Tags)
	notes := state.hostNotesTooltip(host)
	tagLabel := state.messages.FieldTags
	protocolLabel := state.hostProtocolChoiceLabel(host.Protocol)
	login := state.login(host)
	distribution := state.messages.WSL.DefaultDistribution
	local := host.ID == localHostID
	if c.valid && c.name == name && c.protocol == host.Protocol && c.address == host.Address &&
		c.port == host.Port && c.user == host.User && c.login == login &&
		c.protocolLabel == protocolLabel && c.distribution == distribution && c.local == local &&
		c.tagLabel == tagLabel && c.tags == tags && c.notes == notes {
		return c.hint
	}
	connection := state.hostsPanelDetailLine(host)
	hint := hostInfoTooltip(name, connection, tagLabel, tags, notes)
	c.valid, c.name, c.hint = true, name, hint
	c.protocol, c.address, c.port, c.user, c.login = host.Protocol, host.Address, host.Port, host.User, login
	c.protocolLabel, c.distribution, c.local = protocolLabel, distribution, local
	c.tagLabel, c.tags, c.notes = tagLabel, tags, notes
	return hint
}

// hostNotesColumnVisible reports whether the hosts list has a note to show as a
// column: some host in the catalog carries notes. The list keeps its old
// columns while no host has notes, so a catalog that never used them loses no
// room. Privacy mode masks the column's text in place rather than dropping the
// column, so the row layout stays put.
func (state *State) hostNotesColumnVisible() bool {
	for i := range state.hosts {
		if strings.TrimSpace(state.hosts[i].Notes) != "" {
			return true
		}
	}
	return false
}

// hostNotesPreview is the one line a host row shows of its notes: the first
// line, without surrounding blanks, so a multiline note stays one row high. The
// row's tooltip keeps the full text.
func hostNotesPreview(notes string) string {
	if index := strings.IndexByte(notes, '\n'); index >= 0 {
		notes = notes[:index]
	}
	return strings.TrimSpace(notes)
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
