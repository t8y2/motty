package workbench

import (
	"reflect"
	"slices"
	"sync"
)

// A settings page marks the rows whose saved value is not the default, so the
// user sees at a glance what they changed. The mark compares what is saved with
// what a state that never saved anything holds (State.pristine): a value set back
// to the default is unmarked again, and the marks are still there after a
// restart, because both sides are what the file holds rather than what this run
// touched.

// settingsValueChanged reports whether a saved value differs from its default, by
// what the value means rather than by how it was written: two absent values are
// the same, an empty list is the same as no list, and scalars, maps, records and
// lists compare by value in order. A value of another kind than the default's is
// changed, because nothing about it is the default.
func settingsValueChanged(value, def any) bool {
	return !settingsValueSame(reflect.ValueOf(value), reflect.ValueOf(def))
}

// settingsValueSame is settingsValueChanged for two values reflect already holds.
func settingsValueSame(a, b reflect.Value) bool {
	a, aAbsent := settingsPresent(a)
	b, bAbsent := settingsPresent(b)
	if aAbsent || bAbsent {
		return aAbsent && bAbsent
	}
	if a.Type() != b.Type() {
		return false
	}
	if a.Kind() == reflect.Slice || a.Kind() == reflect.Array {
		return settingsListSame(a, b)
	}
	if a.Kind() == reflect.Struct {
		return settingsStructSame(a, b)
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

// settingsStructSame compares two records field by field, so a list a record
// holds is compared by meaning too. A field reflect cannot hand out is left to
// reflect.DeepEqual, which compares the record whole.
func settingsStructSame(a, b reflect.Value) bool {
	for field := range a.NumField() {
		if !a.Field(field).CanInterface() || !b.Field(field).CanInterface() {
			return reflect.DeepEqual(a.Interface(), b.Interface())
		}
		if !settingsValueSame(a.Field(field), b.Field(field)) {
			return false
		}
	}
	return true
}

// settingsPresent follows interfaces and pointers to the value they hold,
// reporting whether there is no value at all.
func settingsPresent(value reflect.Value) (reflect.Value, bool) {
	for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
		if value.IsNil() {
			return reflect.Value{}, true
		}
		value = value.Elem()
	}
	return value, !value.IsValid()
}

// settingsListSame reports whether two lists hold the same values in the same
// order: the lists the settings save are ranked lists as often as sets (a font
// fallback's place is its priority, the sidebar's pages are ordered by the user),
// so a reordered list is a changed setting. Both empty is the same however they
// were built.
func settingsListSame(a, b reflect.Value) bool {
	if a.Len() != b.Len() {
		return false
	}
	for index := range a.Len() {
		if !settingsValueSame(a.Index(index), b.Index(index)) {
			return false
		}
	}
	return true
}

// settingsChangedKeys names the keys among keys whose saved value differs from
// its default in defaults, in the order they are given; a key with no saved field
// is skipped, as a page that names one would fail its own test.
func settingsChangedKeys(current, defaults savedState, keys []string, changed []string) []string {
	index := savedFieldIndex()
	before, after := reflect.ValueOf(defaults), reflect.ValueOf(current)
	changed = changed[:0]
	for _, key := range keys {
		field, known := index[key]
		if !known || !settingsValueChanged(after.Field(field).Interface(), before.Field(field).Interface()) {
			continue
		}
		changed = append(changed, key)
	}
	return changed
}

// settingsChangedParts names the parts of the records among keys whose saved
// value differs from its default, as "record.part": the file saves such a record
// whole, while the page shows it as rows apart, so a change to one part must
// mark the row that made it and no other. Both sides read by the meaning their
// rows show: the auto log keeps output for the 30 days, the 64 MiB segments and
// the 16 files its rows show when the record leaves those at 0, and the find
// preferences read a record that says nothing as the colors and the place they
// default to, so a file that writes those defaults out is not a change.
func settingsChangedParts(current, defaults savedState, keys []string, changed []string) []string {
	if slices.Contains(keys, "terminal_find") {
		before, after := defaults.TerminalFind.normalized(), current.TerminalFind.normalized()
		if before.Foreground != after.Foreground {
			changed = append(changed, "terminal_find.foreground")
		}
		if before.Background != after.Background {
			changed = append(changed, "terminal_find.background")
		}
		if before.Opacity != after.Opacity {
			changed = append(changed, "terminal_find.opacity")
		}
		if before.Origin != after.Origin {
			changed = append(changed, "terminal_find.origin")
		}
		if before.NoWrap != after.NoWrap {
			changed = append(changed, "terminal_find.no_wrap")
		}
	}
	if slices.Contains(keys, "auto_output_log") {
		before, after := defaults.AutoLog, current.AutoLog
		if before.Enabled != after.Enabled {
			changed = append(changed, "auto_output_log.enabled")
		}
		if before.Directory != after.Directory {
			changed = append(changed, "auto_output_log.directory")
		}
		if before.retention() != after.retention() {
			changed = append(changed, "auto_output_log.days")
		}
		if before.fileSizeMB() != after.fileSizeMB() {
			changed = append(changed, "auto_output_log.file_size_mb")
		}
		if before.keepFiles() != after.keepFiles() {
			changed = append(changed, "auto_output_log.keep_files")
		}
	}
	return changed
}

// eachSettingsDefaults calls visit with every page that has a Restore defaults:
// the categories without sub-pages are visited as settingsTabNone.
func eachSettingsDefaults(visit func(category settingsCategory, tab settingsTab, defaults *settingsDefaults)) {
	for category := range settingsCategoryCount {
		tabs := settingsTabsOf(category)
		if len(tabs) == 0 {
			tabs = []settingsTab{settingsTabNone}
		}
		for _, tab := range tabs {
			if defaults, ok := settingsDefaultsFor(category, tab); ok {
				visit(category, tab, defaults)
			}
		}
	}
}

// settingsPageKeys names every option the settings pages' Restore defaults
// resets: the keys a page may mark a row for, in the order the pages name them.
var settingsPageKeys = sync.OnceValue(func() []string {
	var keys []string
	eachSettingsDefaults(func(_ settingsCategory, _ settingsTab, defaults *settingsDefaults) {
		for _, key := range defaults.fields {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	})
	return keys
})

// refreshChangedSettings notes which of the pages' options the saved state holds
// away from the defaults. It runs where a save takes its snapshot, and once after
// the saved state is restored, so a restart shows the marks the last run saved.
func (state *State) refreshChangedSettings(saved savedState) {
	keys := settingsPageKeys()
	changed := settingsChangedKeys(saved, state.pristine, keys, state.changedSettings)
	state.changedSettings = settingsChangedParts(saved, state.pristine, keys, changed)
}
