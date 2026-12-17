package workbench

import (
	"slices"
	"strings"
	"unicode"
)

func matchesHostTag(tags, tag string) bool {
	if tag == "" {
		return true
	}
	for name := range strings.SplitSeq(tags, ",") {
		if strings.EqualFold(strings.TrimSpace(name), tag) {
			return true
		}
	}
	return false
}

// Use the same equivalence as parseHostTags (EqualFold) while indexing tags
// across hosts. Lowercasing alone would give σ and ς two choices.
func hostTagKey(tag string) string {
	return strings.Map(func(r rune) rune {
		key := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			key = min(key, next)
		}
		return key
	}, tag)
}

// Rebuild with the host list. Keep the first spelling of each tag in use
// and release a filter when its last host loses the tag.
func (state *State) refreshHostTagChoices() {
	choices := append(state.hostTagChoices[:0], "") // All tags
	seen := make(map[string]string)
	for i := range state.hosts {
		for part := range strings.SplitSeq(state.hosts[i].Tags, ",") {
			tag := strings.TrimSpace(part)
			if tag == "" {
				continue
			}
			key := hostTagKey(tag)
			if seen[key] == "" {
				seen[key] = tag
				choices = append(choices, tag)
			}
		}
	}
	state.hostTagChoices = choices
	state.sortHostTagChoices()
	state.hostSearchTag = seen[hostTagKey(state.hostSearchTag)]
}

func (state *State) sortHostTagChoices() {
	if choices := state.hostTagChoices; len(choices) > 2 {
		slices.SortStableFunc(choices[1:], state.hostNameCollator().Compare)
	}
}
