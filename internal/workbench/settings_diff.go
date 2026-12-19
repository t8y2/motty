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
// the same, an empty list is the same as no list, a list holds the same values in
// any order, and scalars, maps and records compare by value. A value of another
// kind than the default's is changed, because nothing about it is the default.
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

// settingsListSame reports whether two lists hold the same values, in any order:
// the lists the settings save are sets, so a reordered one is the value it was.
// Both empty is the same however they were built; a repeated value needs a
// matching repeat on the other side.
func settingsListSame(a, b reflect.Value) bool {
	if a.Len() != b.Len() {
		return false
	}
	matched := make([]bool, b.Len())
	for i := range a.Len() {
		found := false
		for j := range b.Len() {
			if matched[j] || !settingsValueSame(a.Index(i), b.Index(j)) {
				continue
			}
			matched[j], found = true, true
			break
		}
		if !found {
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
	state.changedSettings = settingsChangedKeys(saved, state.pristine, settingsPageKeys(), state.changedSettings)
}
