package workbench

import (
	"testing"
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
