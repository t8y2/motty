package workbench

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

// sftpFilterSizePreset is one quick size choice. The panel writes the same
// canonical size: token the user could type in the filter field.
type sftpFilterSizePreset struct {
	op    sftpSizeOp
	bytes int64
}

var sftpFilterSizePresets = []sftpFilterSizePreset{
	{sftpSizeLT, 100 << 10},
	{sftpSizeLT, 1 << 20},
	{sftpSizeGE, 1 << 20},
	{sftpSizeGE, 100 << 20},
	{sftpSizeGE, 1 << 30},
}

// sftpFilterAgePresets are rolling elapsed-time choices for age:<=duration.
var sftpFilterAgePresets = []time.Duration{
	24 * time.Hour,
	7 * 24 * time.Hour,
	30 * 24 * time.Hour,
}

// sftpFilterTypePresets is the category order shown in the quick panel.
var sftpFilterTypePresets = []sftpFileCategory{
	sftpCategoryImage, sftpCategoryDocument, sftpCategorySpreadsheet, sftpCategoryPresentation,
	sftpCategoryArchive, sftpCategoryAudio, sftpCategoryVideo, sftpCategoryCode, sftpCategoryOther,
}

var sftpFilterKindPresets = []sftpFilterKindMask{sftpKindFile, sftpKindFolder, sftpKindLink}

func (q sftpFilterQuery) toggleKind(kind sftpFilterKindMask) sftpFilterQuery {
	q.legacy = false
	if kind&^q.kinds == 0 {
		q.kinds &^= kind
	} else {
		q.kinds |= kind
	}
	return q
}

func (q sftpFilterQuery) toggleType(category sftpFileCategory) sftpFilterQuery {
	if category >= sftpCategoryCount {
		return q
	}
	q.legacy = false
	bit := category.bit()
	if q.types&bit != 0 {
		q.types &^= bit
	} else {
		q.types |= bit
	}
	return q
}

// setExtensions replaces the extension group, preserving all other groups. It
// returns the original query untouched when any value is not a valid extension.
func (q sftpFilterQuery) setExtensions(values []string) (sftpFilterQuery, *sftpFilterError) {
	var normalized []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		ext, ok := normalizeSFTPFilterExtension(value)
		if !ok {
			return q, &sftpFilterError{Kind: sftpFilterErrBadExtension, Token: value}
		}
		seen := false
		for _, existing := range normalized {
			if existing == ext {
				seen = true
				break
			}
		}
		if !seen {
			normalized = append(normalized, ext)
		}
	}
	if len(normalized) > 0 {
		q.legacy = false
	}
	q.exts = normalized
	return q, nil
}

func (q sftpFilterQuery) sizePresetActive(op sftpSizeOp, bytes int64) bool {
	return len(q.sizes) == 1 && q.sizes[0].op == op && q.sizes[0].bytes == bytes
}

// toggleSizePreset edits only the size group. A custom size expression is
// replaced by the first preset pressed; pressing the active preset clears it.
func (q sftpFilterQuery) toggleSizePreset(op sftpSizeOp, bytes int64) sftpFilterQuery {
	q.legacy = false
	if q.sizePresetActive(op, bytes) {
		q.sizes = nil
		return q
	}
	q.sizes = []sftpFilterSizeConstraint{{op: op, bytes: bytes}}
	return q
}

func (q sftpFilterQuery) agePresetActive(age time.Duration) bool {
	return len(q.dates) == 0 && len(q.ages) == 1 && q.ages[0].op == sftpSizeLE && q.ages[0].age == age
}

// toggleAgePreset edits the whole modified-time group: rolling age and
// calendar date choices are mutually exclusive in the quick panel.
func (q sftpFilterQuery) toggleAgePreset(age time.Duration) sftpFilterQuery {
	q.legacy = false
	if q.agePresetActive(age) {
		q.ages, q.dates = nil, nil
		return q
	}
	q.ages = []sftpFilterAgeConstraint{{op: sftpSizeLE, age: age}}
	q.dates = nil
	return q
}

func (q sftpFilterQuery) todayPresetActive(date string) bool {
	return len(q.ages) == 0 && len(q.dates) == 1 && q.dates[0].op == sftpDateExact && q.dates[0].from.Format("2006-01-02") == date
}

func (q sftpFilterQuery) toggleTodayPreset(date string) sftpFilterQuery {
	q.legacy = false
	if q.todayPresetActive(date) {
		q.ages, q.dates = nil, nil
		return q
	}
	parsed, ok := parseSFTPFilterDate(date)
	if !ok {
		return q
	}
	q.ages = nil
	q.dates = []sftpFilterDateConstraint{{op: sftpDateExact, from: parsed}}
	return q
}

// clearAdvanced removes every attribute condition and keeps the name phrase.
func (q sftpFilterQuery) clearAdvanced() sftpFilterQuery {
	if q.legacy {
		return q
	}
	return sftpFilterQuery{name: q.name, foldedName: q.foldedName}
}

// parseSFTPFilterExtDraft interprets the quick panel's editable extension
// field. Unlike the manual syntax it tolerates spaces around commas and drops
// empty segments created by trailing or repeated commas.
func parseSFTPFilterExtDraft(text string) ([]string, *sftpFilterError) {
	var normalized []string
	for _, raw := range strings.Split(text, ",") {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		ext, ok := normalizeSFTPFilterExtension(value)
		if !ok {
			return nil, &sftpFilterError{Kind: sftpFilterErrBadExtension, Token: value}
		}
		seen := false
		for _, existing := range normalized {
			if existing == ext {
				seen = true
				break
			}
		}
		if !seen {
			normalized = append(normalized, ext)
		}
	}
	return normalized, nil
}

// fitSFTPFilterQuery renders a query for the filter editor only when the
// result fits its 256-rune limit. Overlong results are reported rather than
// truncated so no condition silently disappears.
func fitSFTPFilterQuery(q sftpFilterQuery) (string, bool) {
	text := q.render()
	return text, utf8.RuneCountInString(text) <= sftpFilterMaxRunes
}

func (q sftpFilterQuery) advancedGroupCount() int {
	count := 0
	if q.kinds != 0 {
		count++
	}
	if q.types != 0 {
		count++
	}
	if len(q.exts) > 0 {
		count++
	}
	if len(q.sizes) > 0 {
		count++
	}
	if len(q.ages) > 0 || len(q.dates) > 0 {
		count++
	}
	return count
}

func filterCommittedExtDisplay(folder *sftpFolder) string {
	return strings.Join(folder.filterQuery.exts, ", ")
}

func (state *State) resetSFTPFilterExtDraft(folder *sftpFolder) {
	folder.filterExtEditor = *text.NewEditor(filterCommittedExtDisplay(folder))
	folder.filterExtEditor.Restrict(sftpFilterRune, sftpFilterMaxRunes)
}

func (state *State) discardSFTPFilterExtDraft(folder *sftpFolder) {
	state.resetSFTPFilterExtDraft(folder)
	folder.filterNotice = ""
}

func (state *State) toggleSFTPFilterPanel(view *sftpView, folder *sftpFolder) {
	if folder.filterPanelOpen {
		state.dismissSFTPFilterPanel(view, folder, true)
		return
	}
	folder.filterPanelOpen = true
	folder.filterNotice = ""
	state.resetSFTPFilterExtDraft(folder)
}

// dismissSFTPFilterPanel closes the quick panel. cancel is Escape: any draft is
// discarded. Otherwise a valid draft commits as on blur and an invalid one is
// dropped, leaving the effective query untouched.
func (state *State) dismissSFTPFilterPanel(view *sftpView, folder *sftpFolder, cancel bool) {
	if !folder.filterPanelOpen {
		return
	}
	if cancel {
		state.discardSFTPFilterExtDraft(folder)
	} else if folder.filterErr == nil && folder.filterExtEditor.String() != filterCommittedExtDisplay(folder) {
		draft := folder.filterExtEditor.String()
		if _, err := parseSFTPFilterExtDraft(draft); err == nil {
			if !state.commitSFTPFilterExtDraft(view, folder) {
				// A valid draft that would exceed the query limit keeps the
				// popover, draft and notice on screen so it can be shortened.
				return
			}
		} else {
			state.discardSFTPFilterExtDraft(folder)
		}
	}
	folder.filterPanelOpen = false
}

func (state *State) applySFTPFilterQuery(view *sftpView, folder *sftpFolder, query sftpFilterQuery) bool {
	text, ok := fitSFTPFilterQuery(query)
	if !ok {
		folder.filterNotice = state.messages.Tools.FilesFilterTooLong
		return false
	}
	folder.rememberSelection()
	folder.setFilter(text)
	state.applySFTPFilter(view, folder, false)
	folder.filterNotice = ""
	return true
}

func (state *State) commitSFTPFilterExtDraft(view *sftpView, folder *sftpFolder) bool {
	if folder.filterErr != nil {
		return false
	}
	exts, err := parseSFTPFilterExtDraft(folder.filterExtEditor.String())
	if err != nil {
		folder.filterNotice = state.sftpFilterErrorMessage(err)
		return false
	}
	updated, err := folder.filterQuery.setExtensions(exts)
	if err != nil {
		folder.filterNotice = state.sftpFilterErrorMessage(err)
		return false
	}
	if !state.applySFTPFilterQuery(view, folder, updated) {
		return false
	}
	state.resetSFTPFilterExtDraft(folder)
	folder.filterNotice = ""
	return true
}

// settleSFTPFilterExtDraft applies a changed valid draft before another quick
// control acts, and drops an invalid one. An unchanged draft is left alone.
func (state *State) settleSFTPFilterExtDraft(view *sftpView, folder *sftpFolder) bool {
	if folder.filterErr != nil || folder.filterExtEditor.String() == filterCommittedExtDisplay(folder) {
		return true
	}
	draft := folder.filterExtEditor.String()
	if _, err := parseSFTPFilterExtDraft(draft); err == nil {
		return state.commitSFTPFilterExtDraft(view, folder)
	}
	state.discardSFTPFilterExtDraft(folder)
	return true
}

func resetSFTPFilterQuery(raw string) sftpFilterQuery {
	var parts []string
	for _, token := range strings.Fields(raw) {
		key, _, found := strings.Cut(token, ":")
		if found && isSFTPFilterKey(strings.ToLower(key)) {
			continue
		}
		parts = append(parts, token)
	}
	name := strings.Join(parts, " ")
	if name == "" {
		return sftpFilterQuery{legacy: true}
	}
	query, err := parseSFTPFilterQuery(name)
	if err != nil {
		return sftpFilterQuery{legacy: true, name: name, foldedName: strings.ToLower(name)}
	}
	return query
}

func (state *State) clickSFTPFilterPanel(view *sftpView, folder *sftpFolder, id gfx.ID, ids sftpFilterPanelIDs) bool {
	if id == ids.options {
		state.toggleSFTPFilterPanel(view, folder)
		return true
	}
	if !folder.filterPanelOpen || id == ids.ext {
		return false
	}
	if id == ids.reset {
		var query sftpFilterQuery
		if folder.filterErr != nil {
			query = resetSFTPFilterQuery(folder.filterInputEditor().String())
		} else {
			query = folder.filterQuery.clearAdvanced()
		}
		if state.applySFTPFilterQuery(view, folder, query) {
			state.resetSFTPFilterExtDraft(folder)
		}
		return true
	}
	if folder.filterErr != nil {
		return true
	}
	if !state.settleSFTPFilterExtDraft(view, folder) {
		return true
	}
	for index, kind := range sftpFilterKindPresets {
		if id == ids.kinds.At(index) {
			return state.applySFTPFilterQuery(view, folder, folder.filterQuery.toggleKind(kind))
		}
	}
	for index, category := range sftpFilterTypePresets {
		if id == ids.types.At(index) {
			return state.applySFTPFilterQuery(view, folder, folder.filterQuery.toggleType(category))
		}
	}
	for index, preset := range sftpFilterSizePresets {
		if id == ids.sizes.At(index) {
			return state.applySFTPFilterQuery(view, folder, folder.filterQuery.toggleSizePreset(preset.op, preset.bytes))
		}
	}
	for index, age := range sftpFilterAgePresets {
		if id == ids.ages.At(index) {
			return state.applySFTPFilterQuery(view, folder, folder.filterQuery.toggleAgePreset(age))
		}
	}
	if id == ids.today {
		return state.applySFTPFilterQuery(view, folder, folder.filterQuery.toggleTodayPreset(time.Now().Format("2006-01-02")))
	}
	return false
}

// sftpFilterPanelWidth keeps the popover inside its file panel or split pane.
// Wide panels get a comfortable fixed width; narrow ones give up the margin so
// the chips wrap instead of spilling over the terminal or neighbouring pane.
func sftpFilterPanelWidth(bounds float32) float32 {
	return min(float32(360), max(bounds-12, float32(1)))
}
