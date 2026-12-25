package workbench

import (
	"slices"
	"testing"
)

// A page compares what is saved for each option with what a state that never
// saved anything holds, so the comparison has to read values by meaning: an
// option's zero value, an empty list and a nil one are all "nothing set", while a
// list keeps its order, because the order of a list a setting saves is part of
// the setting (a font fallback's rank, the pages of the sidebar).
func TestSettingsValueChangedReadsValuesByMeaning(t *testing.T) {
	type record struct {
		Name   string
		Count  int
		Nested []string
	}
	cases := []struct {
		name        string
		value, def  any
		wantChanges bool
	}{
		{name: "both absent", value: nil, def: nil},
		{name: "no list and an empty one", value: []string(nil), def: []string{}},
		{name: "the same words", value: "en", def: "en"},
		{name: "another word", value: "zh-CN", def: "en", wantChanges: true},
		{name: "no word at all", value: "", def: nil, wantChanges: true},
		{name: "the same number", value: 13, def: 13},
		{name: "another number", value: 19, def: 13, wantChanges: true},
		{name: "another kind for the same number", value: "13", def: 13, wantChanges: true},
		{name: "a bool where the default is a word", value: true, def: "on", wantChanges: true},
		{name: "the same list", value: []string{"a", "b"}, def: []string{"a", "b"}},
		{name: "the same list reordered", value: []string{"b", "a"}, def: []string{"a", "b"}, wantChanges: true},
		{name: "a list with another value", value: []string{"a", "c"}, def: []string{"a", "b"}, wantChanges: true},
		{name: "a list with a repeat", value: []string{"a", "a"}, def: []string{"a", "b"}, wantChanges: true},
		{name: "an empty list against a filled one", value: []string{}, def: []string{"a"}, wantChanges: true},
		{
			name:        "a record with a nested difference",
			value:       record{Name: "x", Count: 1, Nested: []string{"a", "b"}},
			def:         record{Name: "x", Count: 1, Nested: []string{"a"}},
			wantChanges: true,
		},
		{
			name:  "the same record",
			value: record{Name: "x", Count: 1, Nested: []string{"a"}},
			def:   record{Name: "x", Count: 1, Nested: []string{"a"}},
		},
		{
			name:        "a nested record reordered",
			value:       record{Name: "x", Nested: []string{"b", "a"}},
			def:         record{Name: "x", Nested: []string{"a", "b"}},
			wantChanges: true,
		},
		{
			name:  "a map with the same pairs",
			value: map[string]string{"fg": "#000", "bg": "#fff"},
			def:   map[string]string{"bg": "#fff", "fg": "#000"},
		},
		{
			name:        "a map with another pair",
			value:       map[string]string{"fg": "#111", "bg": "#fff"},
			def:         map[string]string{"bg": "#fff", "fg": "#000"},
			wantChanges: true,
		},
		{name: "no theme and no theme", value: (*applicationTheme)(nil), def: (*applicationTheme)(nil)},
		{name: "a theme where the default is none", value: &applicationTheme{Base: "light"}, def: (*applicationTheme)(nil), wantChanges: true},
		{
			name:  "the same theme",
			value: &applicationTheme{Base: "light", Colors: map[string]string{"text": "#111"}},
			def:   &applicationTheme{Base: "light", Colors: map[string]string{"text": "#111"}},
		},
		{
			name:        "a theme with another color",
			value:       &applicationTheme{Base: "light", Colors: map[string]string{"text": "#222"}},
			def:         &applicationTheme{Base: "light", Colors: map[string]string{"text": "#111"}},
			wantChanges: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := settingsValueChanged(c.value, c.def); got != c.wantChanges {
				t.Errorf("settingsValueChanged(%v, %v) = %v, want %v", c.value, c.def, got, c.wantChanges)
			}
		})
	}
}

// The keys a page marks come from the saved state, so a comparison has to name
// them by the keys the file uses, skip the ones no field holds, and keep the
// order the page names them in. A list the file ranks counts as changed when its
// order changed, because the order of the list a setting saves is part of it.
func TestSettingsChangedKeysNamesSavedFields(t *testing.T) {
	current := savedState{
		Language:              "zh-CN",
		TabNumbers:            true,
		TerminalFontFallbacks: []string{"mono", "sans"},
		TerminalScrollback:    2000,
		TerminalFontSize:      13,
	}
	defaults := savedState{TerminalFontFallbacks: []string{"sans", "mono"}}
	keys := []string{"language", "tab_numbers", "terminal_font_size", "terminal_font_fallbacks", "terminal_scrollback", "not_a_field"}
	got := settingsChangedKeys(current, defaults, keys, nil)
	want := []string{"language", "tab_numbers", "terminal_font_size", "terminal_font_fallbacks", "terminal_scrollback"}
	if !slices.Equal(got, want) {
		t.Errorf("changed keys = %v, want %v", got, want)
	}
	// A second call reuses the room it was given instead of allocating.
	again := settingsChangedKeys(current, defaults, keys, got)
	if !slices.Equal(again, want) || &again[0] != &got[0] {
		t.Errorf("changed keys reused nothing: %v", again)
	}
}

// A record the page shows as rows apart names the part that changed, and reads
// each part as its row shows it: a retention left at 0 is the 30 days the row
// shows, and a find record that says nothing is the colors it defaults to.
func TestSettingsChangedPartsNameThePartThatChanged(t *testing.T) {
	current := savedState{
		TerminalFind: terminalFindPreferences{Opacity: 40, NoWrap: true},
		AutoLog:      autoLogSettings{Days: 7},
	}
	keys := []string{"terminal_find", "auto_output_log"}
	got := settingsChangedParts(current, savedState{}, keys, nil)
	want := []string{"terminal_find.opacity", "terminal_find.no_wrap", "auto_output_log.days"}
	if !slices.Equal(got, want) {
		t.Errorf("changed parts = %v, want %v", got, want)
	}

	// The default retention of 0 shows the same 30 days a saved 30 shows, and the
	// colors a find record leaves out are the ones it defaults to.
	same := savedState{
		TerminalFind: defaultTerminalFindPreferences,
		AutoLog:      autoLogSettings{Days: 30},
	}
	if got := settingsChangedParts(same, savedState{}, keys, nil); len(got) != 0 {
		t.Errorf("the defaults another way round name %v changed", got)
	}

	// A record the page's fields do not name is not read at all.
	if got := settingsChangedParts(current, savedState{}, []string{"terminal_scheme"}, nil); len(got) != 0 {
		t.Errorf("a page without the record names %v changed", got)
	}
}

// Every option the pages name is a real saved field: a key no field holds would
// never be marked, and a page would promise a mark it never draws.
func TestSettingsPageKeysAreSavedFields(t *testing.T) {
	index := savedFieldIndex()
	for _, key := range settingsPageKeys() {
		if _, known := index[key]; !known {
			t.Errorf("%q is no saved field", key)
		}
	}
}

// A build must not call the options the user never touched changed: the defaults
// the pages compare against are read from a state with nothing saved, and a
// fresh window is such a state.
func TestAFreshStateHasNoChangedSettings(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	if changed := state.changedSettings; len(changed) > 0 {
		t.Errorf("a fresh window marks %v changed", changed)
	}
	saved := state.snapshot()
	eachSettingsDefaults(func(category settingsCategory, tab settingsTab, defaults *settingsDefaults) {
		if changed := settingsChangedKeys(saved, state.pristine, defaults.fields, nil); len(changed) > 0 {
			t.Errorf("page %d tab %d marks untouched options changed: %v", category, tab, changed)
		}
	})
}

// A restored file whose options are the defaults must not mark anything either:
// what the file says nothing about is what the defaults say.
func TestARestoredDefaultStateHasNoChangedSettings(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.save()
	next := newTestState(t, options)
	if changed := next.changedSettings; len(changed) > 0 {
		t.Errorf("a state restored from the defaults marks %v changed", changed)
	}
}
