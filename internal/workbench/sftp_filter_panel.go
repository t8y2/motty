package workbench

import (
	"strings"
	"time"
	"unicode/utf8"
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
	q.exts = normalized
	return q, nil
}

func (q sftpFilterQuery) sizePresetActive(op sftpSizeOp, bytes int64) bool {
	return len(q.sizes) == 1 && q.sizes[0].op == op && q.sizes[0].bytes == bytes
}

// toggleSizePreset edits only the size group. A custom size expression is
// replaced by the first preset pressed; pressing the active preset clears it.
func (q sftpFilterQuery) toggleSizePreset(op sftpSizeOp, bytes int64) sftpFilterQuery {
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
