package workbench

import (
	"path/filepath"
	"slices"
	"testing"

	"motty/internal/i18n"
)

func withSystemLanguages(options Options, languages ...string) Options {
	options.PreferredLanguages = func() []string { return languages }
	return options
}

func TestPreferredLanguageRespectsOrderAndLocaleBoundaries(t *testing.T) {
	for _, tc := range []struct {
		tags []string
		want i18n.Language
	}{
		{nil, i18n.English},
		{[]string{"de-DE", "ru"}, i18n.Russian},
		{[]string{"ru-RU", "en-US"}, i18n.Russian},
		{[]string{" RU_ru.UTF-8 ", "zh-TW"}, i18n.Russian},
		{[]string{"fr", "en_GB.UTF-8", "ru"}, i18n.English},
		{[]string{"zh-Hans-TW", "ru"}, i18n.Chinese},
		{[]string{"zh_TW.UTF-8", "ru"}, i18n.TraditionalChinese},
		{[]string{"rue", "de-RU", "zhx"}, i18n.English},
	} {
		if got := PreferredLanguage(tc.tags); got != tc.want {
			t.Errorf("PreferredLanguage(%q) = %v, want %v", tc.tags, got, tc.want)
		}
	}
}

func TestRussianFirstRunFollowsSystemUntilExplicitlyChosen(t *testing.T) {
	options := freshOptions(t)
	t.Run("automatic", func(t *testing.T) {
		state := newTestState(t, withSystemLanguages(options, "de-DE", "ru_RU.UTF-8", "en"))
		if state.language != i18n.Russian || state.messages.SettingsTitle != "Настройки" {
			t.Fatalf("first run: %v, %q", state.language, state.messages.SettingsTitle)
		}
		state.Click(hitSettings)
		state.save()
		saved, _, err := loadState(state.options.StatePath)
		if err != nil || saved.Language != "" {
			t.Fatalf("automatic choice persisted as %q, err=%v", saved.Language, err)
		}
	})
	t.Run("changed system", func(t *testing.T) {
		state := newTestState(t, withSystemLanguages(options, "zh-TW", "ru"))
		if state.language != i18n.TraditionalChinese {
			t.Fatalf("automatic language after restart = %v", state.language)
		}
	})
	t.Run("confirm current language", func(t *testing.T) {
		state := newTestState(t, withSystemLanguages(options, "ru-RU"))
		if state.activeSection != sectionSettings {
			state.Click(hitSettings)
		}
		clickSettingsChoice(t, state, "Русский")
		saved, _, err := loadState(state.options.StatePath)
		if err != nil || saved.Language != "ru" {
			t.Fatalf("explicit choice persisted as %q, err=%v", saved.Language, err)
		}
	})
	var textLanguage string
	options.SetTextLanguage = func(tag string) bool { textLanguage = tag; return true }
	state := newTestState(t, withSystemLanguages(options, "en-US"))
	if state.language != i18n.Russian || textLanguage != "ru" {
		t.Fatalf("saved choice after restart: catalog %v, text engine %q", state.language, textLanguage)
	}
}

func TestPreviousLanguageChoicesOverrideRussianSystem(t *testing.T) {
	for _, tc := range []struct {
		tag  string
		want i18n.Language
	}{
		{"en", i18n.English},
		{"zh-CN", i18n.Chinese},
		{"zh-TW", i18n.TraditionalChinese},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			options := withSystemLanguages(freshOptions(t), "ru")
			options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
			saveReleaseState(t, options.StatePath, savedState{Language: tc.tag})
			state := newTestState(t, options)
			if state.language != tc.want || state.savedLanguage() != tc.tag {
				t.Fatalf("restored %q as %v, saved %q", tc.tag, state.language, state.savedLanguage())
			}
		})
	}
}

func TestLanguageSwitchPropagatesToOpenAndNewWindows(t *testing.T) {
	options := withSystemLanguages(freshOptions(t), "en")
	options.Group = NewGroup()
	first := newTestState(t, options)
	options.WindowID = 2
	second := newTestState(t, options)
	first.Click(hitSettings)
	clickSettingsChoice(t, first, "Русский")
	// The security page can paint before the next Wake, including in the web client.
	for _, window := range []*State{first, second} {
		want := window.messages.SessionLogs.Loading
		if window.sessionLogs.store == nil {
			want = window.messages.SessionLogs.SettingsStorageUnavailable
		}
		if got := window.sessionLogs.settings.text; got != want {
			t.Fatalf("window %d session log status before Wake = %q, want %q", window.windowID, got, want)
		}
	}
	if second.messages.SettingsTitle != "Настройки" || second.status != i18n.For(i18n.Russian).StatusReadyIdle {
		t.Fatalf("other window retained stale labels: %q, %q", second.messages.SettingsTitle, second.status)
	}
	options.WindowID = 3
	third := newTestState(t, options)
	if third.language != i18n.Russian {
		t.Fatalf("new window language = %v", third.language)
	}
	for _, tc := range []struct {
		label string
		tag   string
	}{
		{first.messages.SettingsLanguageChinese, "zh-CN"},
		{first.messages.SettingsLanguageTraditionalChinese, "zh-TW"},
		{first.messages.SettingsLanguageEnglish, "en"},
	} {
		clickSettingsChoice(t, first, tc.label)
		for _, window := range []*State{first, second, third} {
			if window.savedLanguage() != tc.tag {
				t.Fatalf("window %d after selecting %q: %v", window.windowID, tc.label, window.language)
			}
		}
	}
	options.Group = NewGroup()
	restarted := newTestState(t, withSystemLanguages(options, "ru"))
	if restarted.language != i18n.English {
		t.Fatalf("manual English lost after restart on a Russian system: %v", restarted.language)
	}
}

func TestRussianSettingsSearch(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitSettings)
	state.settings.search.Insert("Русский")
	if !state.settingsSearching() || state.settings.count == 0 || state.settings.results[0].anchor != state.messages.SettingsLanguage {
		t.Fatal("the Russian language choice is not searchable from English")
	}
	state.setLanguage(i18n.Russian)
	for _, tc := range []struct{ query, anchor string }{
		{"поддержание соединения", state.messages.SettingsConnectionKeepAlive},
		{"StrictHostKeyChecking", state.messages.SettingsSSHAcceptNewHostKeys},
		{"accept-new", state.messages.SettingsSSHAcceptNewHostKeys},
	} {
		state.clearSettingsSearch()
		state.settings.search.Insert(tc.query)
		if !state.settingsSearching() || state.settings.count == 0 || state.settings.results[0].anchor != tc.anchor {
			t.Errorf("search for %q did not lead to %q", tc.query, tc.anchor)
		}
	}
}

func TestRussianHostSheetHeadersAcrossLanguages(t *testing.T) {
	state := &State{messages: i18n.For(i18n.Russian)}
	header := state.hostSheetHeader()
	columns, ok := hostSheetColumnsOf(header[:])
	if !ok {
		t.Fatal("Russian host sheet not recognized after switching back to English")
	}
	for i, column := range columns {
		if column != i {
			t.Errorf("Russian header %q mapped to column %d, want %d", header[i], column, i)
		}
	}
}

// useChinese switches the catalog the way a user does: the window bar no longer
// has a language button, so Settings is where the choice is made. The page the
// caller was on is put back so the test carries on where it was.
func useChinese(t testing.TB, state *State) {
	t.Helper()
	section := state.activeSection
	state.Click(hitSettings)
	clickSettingsChoice(t, state, state.messages.SettingsLanguageChinese)
	state.activeSection = section
}

// The text engine's fallback language follows the interface language, not the
// system's: the window may speak Traditional Chinese on a Simplified system.
func TestTextLanguageFollowsInterfaceLanguage(t *testing.T) {
	var got []string
	options := freshOptions(t)
	options.PreferredLanguages = func() []string { return []string{"zh-TW"} }
	options.SetTextLanguage = func(language string) bool {
		got = append(got, language)
		return true
	}
	state := newTestState(t, options)
	if !slices.Equal(got, []string{"zh-TW"}) {
		t.Fatalf("startup text language = %v", got)
	}
	got = nil
	state.setLanguage(i18n.Chinese)
	if !slices.Equal(got, []string{"zh-CN"}) {
		t.Fatalf("switched text language = %v", got)
	}
	got = nil
	state.setLanguage(i18n.English)
	if !slices.Equal(got, []string{"en"}) {
		t.Fatalf("switched text language = %v", got)
	}
	state.setLanguage(i18n.TraditionalChinese)
	state.languageChosen = true
	state.save()
	// The saved choice outranks a system set to another language.
	options.PreferredLanguages = func() []string { return []string{"zh-CN"} }
	got = nil
	newTestState(t, options)
	if !slices.Equal(got, []string{"zh-TW"}) {
		t.Fatalf("restored text language = %v", got)
	}
}
