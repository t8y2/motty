package workbench

import (
	"slices"
	"testing"

	"motty/internal/i18n"
)

func withSystemLanguages(options Options, languages ...string) Options {
	options.PreferredLanguages = func() []string { return languages }
	return options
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
