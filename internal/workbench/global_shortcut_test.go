package workbench

import (
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

func TestDefaultGlobalToggleShortcutIsValidAndUnclaimed(t *testing.T) {
	def := defaultGlobalToggleShortcut()
	want := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "M"}
	got, ok := chordToGlobalShortcut(def)
	if !ok || got != want {
		t.Fatalf("defaultGlobalToggleShortcut() = (%+v, %v), want (%+v, true)", got, ok, want)
	}
	shortcuts := defaultShortcuts()
	if conflict := shortcuts.boundAction(def); conflict != shortcutNone {
		t.Fatalf("default global shortcut collides with built-in action %s", conflict)
	}
}

func TestChordToGlobalShortcutConversion(t *testing.T) {
	validCases := []struct {
		chord keymap.Chord
		want  app.GlobalShortcut
	}{
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'm'},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "M"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: '9'},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Key: "9"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierAlt, Char: ' '},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierAlt, Key: "SPACE"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Key: gfx.KeyF1},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Key: "F1"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierAlt, Key: gfx.KeyF12},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierAlt, Key: "F12"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyEnter},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierControl, Key: "ENTER"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierAlt, Key: gfx.KeyEscape},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierAlt, Key: "ESCAPE"},
		},
		{
			chord: keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeyTab},
			want:  app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "TAB"},
		},
	}
	for _, tc := range validCases {
		got, ok := chordToGlobalShortcut(tc.chord)
		if !ok || got != tc.want {
			t.Errorf("chordToGlobalShortcut(%+v) = (%+v, %v), want (%+v, true)", tc.chord, got, ok, tc.want)
		}
	}

	invalidCases := []keymap.Chord{
		{},
		{Char: 'm'},
		{Modifiers: gfx.ModifierShift, Char: 'm'},
		{Modifiers: gfx.ModifierShift, Char: ' '},
		{Modifiers: gfx.ModifierShift, Key: gfx.KeyF1},
		{Key: gfx.KeyF1},
		{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: '`'},
		{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: ';'},
		{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeyUp},
		{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeyDelete},
		{Modifiers: gfx.ModifierControl, Button: gfx.PointerButtonMiddle},
	}
	for _, chord := range invalidCases {
		if got, ok := chordToGlobalShortcut(chord); ok {
			t.Errorf("chordToGlobalShortcut(%+v) = (%+v, true), want invalid", chord, got)
		}
	}
}

func TestGlobalShortcutSettingVisibilitySearchAndZeroAllocPaint(t *testing.T) {
	// Without a registrar (such as an elevated window), the row is hidden.
	without := newTestState(t, freshOptions(t))
	showShortcutSettings(without)
	var canvas gfx.Canvas
	without.Paint(&canvas, gfx.Size{Width: 1200, Height: 900})
	if _, ok := hitByID(&canvas, hitShortcutGlobalToggle); ok {
		t.Fatal("global shortcut row painted even though SetGlobalToggleShortcut is nil")
	}

	// With a registrar, the row paints, is searchable, and steady repaints allocate nothing.
	opts := freshOptions(t)
	opts.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
	with := newTestState(t, opts)
	showShortcutSettings(with)
	canvas.Reset()
	size := gfx.Size{Width: 1200, Height: 900}
	with.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitShortcutGlobalToggle); !ok {
		t.Fatal("global shortcut row did not paint when SetGlobalToggleShortcut is set")
	}
	with.Paint(&canvas, size)
	if allocs := steadyAllocs(func() { canvas.Reset(); with.Paint(&canvas, size) }); allocs != 0 {
		t.Fatalf("shortcut settings paint with global toggle allocated %v times", allocs)
	}

	with.settings.search = *text.NewEditor("global hotkey")
	if !with.settingsSearching() || with.settings.count == 0 {
		t.Fatal("settings search did not match global toggle shortcut")
	}
	found := false
	for i := 0; i < with.settings.count; i++ {
		if with.settings.results[i].category == settingsShortcuts && with.settings.results[i].label == with.messages.ShortcutGlobalToggle {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("settings search results did not include %q", with.messages.ShortcutGlobalToggle)
	}
}

func TestGlobalShortcutCapturePersistsConflictsSuspendResetAndClear(t *testing.T) {
	type call struct {
		shortcut app.GlobalShortcut
		enabled  bool
	}
	var calls []call
	var regErr error

	opts := freshOptions(t)
	opts.SetGlobalToggleShortcut = func(s app.GlobalShortcut, enabled bool) error {
		calls = append(calls, call{shortcut: s, enabled: enabled})
		if enabled && regErr != nil {
			return regErr
		}
		return nil
	}

	state := newTestState(t, opts)
	showShortcutSettings(state)
	wantDefault := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "M"}
	if got, ok := state.GlobalToggleShortcut(); !ok || got != wantDefault {
		t.Fatalf("initial GlobalToggleShortcut() = (%+v, %v), want (%+v, true)", got, ok, wantDefault)
	}
	if state.globalToggleLabel() != "Ctrl+Alt+M" {
		t.Fatalf("initial global toggle label = %q, want Ctrl+Alt+M", state.globalToggleLabel())
	}

	// Open capture dialog by clicking the row button; active default hotkey is suspended.
	state.Click(hitShortcutGlobalToggle)
	if state.modal != modalShortcutCapture || !state.globalShortcutCapture {
		t.Fatalf("capture did not open: modal=%d global=%v", state.modal, state.globalShortcutCapture)
	}
	if len(calls) != 1 || calls[0].enabled {
		t.Fatalf("opening capture did not suspend active default hotkey: calls=%+v", calls)
	}

	// Reject a bare letter (missing Control/Alt/Command).
	result := state.Shortcut(gfx.KeyEvent{Text: "m"})
	if !result.Handled || state.modal != modalShortcutCapture || state.shortcutError != state.messages.ShortcutsGlobalInvalid {
		t.Fatalf("bare letter result=%+v modal=%d error=%q", result, state.modal, state.shortcutError)
	}

	// Reject a chord that conflicts with an existing in-app shortcut.
	findChord := state.shortcuts.chords.Chord(shortcutFind)
	result = state.Shortcut(gfx.KeyEvent{Modifiers: findChord.Modifiers, Text: string([]byte{findChord.Char})})
	if !result.Handled || state.modal != modalShortcutCapture || !strings.Contains(state.shortcutError, state.shortcutActionLabel(shortcutFind)) {
		t.Fatalf("in-app conflict result=%+v modal=%d error=%q", result, state.modal, state.shortcutError)
	}

	// Surface app.ErrUnsupported cleanly without closing the dialog.
	regErr = app.ErrUnsupported
	result = state.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if !result.Handled || state.modal != modalShortcutCapture || state.shortcutError != state.messages.ShortcutsGlobalUnsupported {
		t.Fatalf("unsupported error result=%+v modal=%d error=%q", result, state.modal, state.shortcutError)
	}

	// Surface a generic OS registration error (e.g. already taken / F12 reserved).
	regErr = errors.New("hotkey already registered")
	result = state.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if !result.Handled || state.modal != modalShortcutCapture || !strings.Contains(state.shortcutError, "hotkey already registered") {
		t.Fatalf("register error result=%+v modal=%d error=%q", result, state.modal, state.shortcutError)
	}

	// Bind Ctrl+Alt+Space successfully.
	regErr = nil
	calls = nil
	result = state.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if !result.Handled || state.modal != modalNone || state.globalShortcutCapture {
		t.Fatalf("valid bind result=%+v modal=%d global=%v", result, state.modal, state.globalShortcutCapture)
	}
	wantGlobal := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "SPACE"}
	if got, ok := state.GlobalToggleShortcut(); !ok || got != wantGlobal {
		t.Fatalf("GlobalToggleShortcut() = (%+v, %v), want (%+v, true)", got, ok, wantGlobal)
	}
	if len(calls) != 1 || !calls[0].enabled || calls[0].shortcut != wantGlobal {
		t.Fatalf("registration calls = %+v, want single enable for %+v", calls, wantGlobal)
	}
	if state.globalToggleLabel() != "Ctrl+Alt+Space" {
		t.Fatalf("label = %q, want Ctrl+Alt+Space", state.globalToggleLabel())
	}

	// In-app shortcut capture and snippet chordOwner must reject the bound global chord.
	state.openShortcutCapture(shortcutFind)
	result = state.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if state.modal != modalShortcutCapture || !strings.Contains(state.shortcutError, state.messages.ShortcutGlobalToggle) {
		t.Fatalf("in-app shortcut did not reject global chord: modal=%d error=%q", state.modal, state.shortcutError)
	}
	state.clickShortcutCapture(hitShortcutCaptureCancel)
	if owner := state.chordOwner(keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: ' '}, -1); owner != state.messages.ShortcutGlobalToggle {
		t.Fatalf("chordOwner = %q, want %q", owner, state.messages.ShortcutGlobalToggle)
	}

	// Opening global capture suspends the active OS hotkey; Esc cancels and restores it.
	calls = nil
	state.Click(hitShortcutGlobalToggle)
	if len(calls) != 1 || calls[0].enabled {
		t.Fatalf("opening capture did not suspend active hotkey: calls=%+v", calls)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if state.modal != modalNone || state.globalShortcutCapture {
		t.Fatalf("Esc did not close capture: modal=%d global=%v", state.modal, state.globalShortcutCapture)
	}
	if len(calls) != 2 || !calls[1].enabled || calls[1].shortcut != wantGlobal {
		t.Fatalf("cancelling capture did not restore active hotkey: calls=%+v", calls)
	}

	// Persist and restore across restarts.
	restored := newTestState(t, opts)
	if got, ok := restored.GlobalToggleShortcut(); !ok || got != wantGlobal {
		t.Fatalf("restored GlobalToggleShortcut() = (%+v, %v), want (%+v, true)", got, ok, wantGlobal)
	}
	if restored.globalToggleLabel() != "Ctrl+Alt+Space" {
		t.Fatalf("restored label = %q, want Ctrl+Alt+Space", restored.globalToggleLabel())
	}

	// Delete shortcut clears binding and stays deleted across restarts (does not revert to default).
	calls = nil
	restored.Click(hitShortcutGlobalToggle)
	restored.Click(hitShortcutCaptureDelete)
	if restored.modal != modalNone || restored.globalToggleLabel() != "—" {
		t.Fatalf("delete left modal=%d label=%q", restored.modal, restored.globalToggleLabel())
	}
	if _, ok := restored.GlobalToggleShortcut(); ok {
		t.Fatal("global shortcut remained bound after delete")
	}
	afterDelete := newTestState(t, opts)
	if _, ok := afterDelete.GlobalToggleShortcut(); ok {
		t.Fatal("deleted global shortcut reverted to default after restart")
	}
	if afterDelete.globalToggleLabel() != "—" {
		t.Fatalf("restarted deleted label = %q, want —", afterDelete.globalToggleLabel())
	}

	// Single-shortcut Reset in capture dialog restores default Ctrl+Alt+M.
	calls = nil
	afterDelete.Click(hitShortcutGlobalToggle)
	afterDelete.Click(hitShortcutCaptureReset)
	if afterDelete.modal != modalNone || afterDelete.globalToggleLabel() != "Ctrl+Alt+M" {
		t.Fatalf("capture reset left modal=%d label=%q", afterDelete.modal, afterDelete.globalToggleLabel())
	}
	if got, ok := afterDelete.GlobalToggleShortcut(); !ok || got != wantDefault {
		t.Fatalf("after capture reset: GlobalToggleShortcut() = (%+v, %v), want (%+v, true)", got, ok, wantDefault)
	}

	// Clear All unbinds the global shortcut and persists across restart.
	afterDelete.Click(hitShortcutClearAll)
	if _, ok := afterDelete.GlobalToggleShortcut(); ok {
		t.Fatal("Clear All did not clear global shortcut")
	}
	afterClearAll := newTestState(t, opts)
	if _, ok := afterClearAll.GlobalToggleShortcut(); ok {
		t.Fatal("global shortcut came back after Clear All and restart")
	}

	// Page-level Reset defaults restores default Ctrl+Alt+M and drops any conflicting snippet chord.
	afterClearAll.snippets.list = []snippet{{Name: "Motty", Command: "echo hi", Shortcut: defaultGlobalToggleShortcut()}}
	afterClearAll.Click(hitShortcutReset)
	if got, ok := afterClearAll.GlobalToggleShortcut(); !ok || got != wantDefault {
		t.Fatalf("Reset defaults did not restore default global shortcut: (%+v, %v)", got, ok)
	}
	if afterClearAll.snippets.list[0].Shortcut.Valid() {
		t.Fatal("Reset defaults did not clear snippet conflicting with default global shortcut")
	}

	// Page-wide Reset defaults failure must preserve the previous working binding
	// (without unregistering it) and surface the registration error to the user.
	regErr = nil
	afterClearAll.Click(hitShortcutGlobalToggle)
	afterClearAll.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if got, ok := afterClearAll.GlobalToggleShortcut(); !ok || got != wantGlobal {
		t.Fatalf("expected custom Ctrl+Alt+Space active before failed reset, got (%+v, %v)", got, ok)
	}
	calls = nil
	regErr = errors.New("busy")
	afterClearAll.status = ""
	afterClearAll.Click(hitShortcutReset)
	if got, ok := afterClearAll.GlobalToggleShortcut(); !ok || got != wantGlobal {
		t.Fatalf("failed Reset defaults overwrote working binding: got (%+v, %v), want (%+v, true)", got, ok, wantGlobal)
	}
	if afterClearAll.globalToggleLabel() != "Ctrl+Alt+Space" {
		t.Fatalf("failed Reset defaults changed label to %q, want Ctrl+Alt+Space", afterClearAll.globalToggleLabel())
	}
	if len(calls) != 1 || !calls[0].enabled || calls[0].shortcut != wantDefault {
		t.Fatalf("failed Reset defaults must only attempt default enable and never unregister previous binding: calls=%+v", calls)
	}
	if !strings.Contains(afterClearAll.status, "busy") {
		t.Fatalf("failed Reset defaults did not surface error in status: %q", afterClearAll.status)
	}
	if len(afterClearAll.fileNotices.items) == 0 || afterClearAll.fileNotices.items[0].kind != components.ToastError || !strings.Contains(afterClearAll.fileNotices.items[0].detail, "busy") {
		t.Fatalf("failed Reset defaults did not surface an error toast: %+v", afterClearAll.fileNotices.items)
	}
}

func TestGlobalShortcutResetFailureAvoidsInAppConflict(t *testing.T) {
	var regErr error
	opts := freshOptions(t)
	opts.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return regErr }
	state := newTestState(t, opts)
	// Move Find off its default chord so global toggle can legitimately take Find's default.
	defaultFind := state.shortcuts.chords.Chord(shortcutFind)
	state.shortcuts.bind(shortcutFind, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'g'})
	state.Click(hitShortcutGlobalToggle)
	state.Shortcut(gfx.KeyEvent{Modifiers: defaultFind.Modifiers, Text: string([]byte{defaultFind.Char})})
	if state.globalToggleShortcut != defaultFind {
		t.Fatalf("global toggle did not take Find's default chord: %+v", state.globalToggleShortcut)
	}

	// Now fail Reset defaults on Ctrl+Alt+M: global toggle keeps defaultFind, and
	// Find must be left unbound instead of colliding with it.
	regErr = errors.New("taken")
	state.Click(hitShortcutReset)
	if state.globalToggleShortcut != defaultFind {
		t.Fatalf("preserved global toggle = %+v, want %+v", state.globalToggleShortcut, defaultFind)
	}
	if state.shortcuts.chords.Chord(shortcutFind).Valid() {
		t.Fatalf("Find collided with preserved global toggle: %+v", state.shortcuts.chords.Chord(shortcutFind))
	}
}

func TestGlobalShortcutStartupAndResumeErrorsAreSurfaced(t *testing.T) {
	var regErr error
	type call struct {
		shortcut app.GlobalShortcut
		enabled  bool
	}
	var calls []call
	opts := freshOptions(t)
	opts.SetGlobalToggleShortcut = func(s app.GlobalShortcut, enabled bool) error {
		calls = append(calls, call{shortcut: s, enabled: enabled})
		if enabled && regErr != nil {
			return regErr
		}
		return nil
	}
	state := newTestState(t, opts)
	showShortcutSettings(state)

	// Startup ErrUnsupported records the Settings explanation without queueing
	// an intrusive error toast on every launch.
	state.NoteGlobalShortcutError(app.ErrUnsupported)
	if state.globalToggleError != state.messages.ShortcutsGlobalUnsupported {
		t.Fatalf("startup unsupported error = %q, want %q", state.globalToggleError, state.messages.ShortcutsGlobalUnsupported)
	}
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("startup ErrUnsupported should not queue an error toast: %+v", state.fileNotices.items)
	}

	// Startup failure surfaces notice/status and shows the error on the Settings row.
	state.NoteGlobalShortcutError(errors.New("already in use"))
	if !strings.Contains(state.status, "already in use") {
		t.Fatalf("startup error not in status: %q", state.status)
	}
	if !strings.Contains(state.globalToggleError, "already in use") {
		t.Fatalf("startup error not recorded for settings row: %q", state.globalToggleError)
	}
	if len(state.fileNotices.items) == 0 || state.fileNotices.items[0].kind != components.ToastError || !strings.Contains(state.fileNotices.items[0].detail, "already in use") {
		t.Fatalf("startup error did not queue an error toast notice: %+v", state.fileNotices.items)
	}

	// Switching UI language re-localizes the displayed startup error.
	state.language = i18n.Chinese
	state.applyLanguage()
	if !strings.Contains(state.globalToggleError, "无法注册") {
		t.Fatalf("localized startup error = %q, want Chinese text", state.globalToggleError)
	}

	// Opening capture while startup failed must not suspend an unregistered binding;
	// binding a working chord clears the error.
	calls = nil
	state.Click(hitShortcutGlobalToggle)
	if len(calls) != 0 {
		t.Fatalf("opening capture after startup failure should not suspend inactive hotkey: calls=%+v", calls)
	}
	state.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if state.globalToggleError != "" || state.globalToggleErr != nil {
		t.Fatalf("successful bind did not clear startup error: %q (%v)", state.globalToggleError, state.globalToggleErr)
	}

	// If cancelling capture fails to re-register the suspended binding, surface the error.
	state.Click(hitShortcutGlobalToggle)
	regErr = app.ErrUnsupported
	state.Click(hitShortcutCaptureCancel)
	if state.globalToggleError != state.messages.ShortcutsGlobalUnsupported {
		t.Fatalf("cancel resume failure = %q, want %q", state.globalToggleError, state.messages.ShortcutsGlobalUnsupported)
	}
}

func TestGlobalShortcutUpgradeRespectsExistingCustomBinding(t *testing.T) {
	def := defaultGlobalToggleShortcut()
	// Legacy config file (GlobalToggleShortcut == nil) where user already bound
	// Ctrl+Alt+M to Find: upgrading must keep Find's binding and leave global toggle unbound.
	state := newTestState(t, freshOptions(t))
	saved := state.snapshot()
	saved.GlobalToggleShortcut = nil
	saved.Shortcuts = append(saved.Shortcuts, savedShortcut{
		Action:    shortcutFind.String(),
		Key:       def.Name(),
		Modifiers: uint8(def.Modifiers),
	})
	state.restoreSettings(saved)
	if state.shortcuts.chords.Chord(shortcutFind) != def {
		t.Fatalf("upgrade lost user's Find binding: %+v", state.shortcuts.chords.Chord(shortcutFind))
	}
	if _, ok := state.GlobalToggleShortcut(); ok {
		t.Fatal("upgrade claimed default global shortcut even though Find already used it")
	}

	// Same check when an existing snippet already holds Ctrl+Alt+M.
	saved2 := state.snapshot()
	saved2.GlobalToggleShortcut = nil
	saved2.Shortcuts = nil
	saved2.Snippets = []savedSnippet{{Name: "Deploy", Command: "deploy.sh"}}
	saved2.SnippetShortcuts = []savedSnippetKey{{Name: "Deploy", Key: def.Name(), Modifiers: uint8(def.Modifiers)}}
	state.restoreSettings(saved2)
	if _, ok := state.GlobalToggleShortcut(); ok {
		t.Fatal("upgrade claimed default global shortcut even though a snippet already used it")
	}
}

func TestGlobalShortcutIsTheSavedOneAcrossALockedStart(t *testing.T) {
	// A window the application lock starts cannot read the profile, but it does
	// register the system-wide toggle hotkey as it opens. That chord must be the
	// device's saved one, and the profile the lock hid must be re-applied when it
	// loads: otherwise the OS keeps the default while Settings shows the user's.
	type registration struct {
		shortcut app.GlobalShortcut
		enabled  bool
	}
	var registrations []registration
	options := testOptions(t)
	options.SetGlobalToggleShortcut = func(shortcut app.GlobalShortcut, enabled bool) error {
		registrations = append(registrations, registration{shortcut: shortcut, enabled: enabled})
		return nil
	}
	want := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "SPACE"}

	first := newTestState(t, options)
	showShortcutSettings(first)
	first.Click(hitShortcutGlobalToggle)
	first.Key(gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeySpace})
	if got, ok := first.GlobalToggleShortcut(); !ok || got != want {
		t.Fatalf("the saved chord = (%+v, %v), want (%+v, true)", got, ok, want)
	}
	if err := finishAppLock(t, first, appLockEnable, "", "fixture password"); err != nil {
		t.Fatal(err)
	}

	registrations = nil
	cold := newTestState(t, options)
	if !cold.profileDeferred {
		t.Fatal("the application lock did not defer the profile")
	}
	if got, ok := cold.GlobalToggleShortcut(); !ok || got != want {
		t.Fatalf("a locked window would register (%+v, %v), want the saved chord (%+v, true)", got, ok, want)
	}
	cold.resumeApplication([]*State{cold})
	if cold.profileDeferred {
		t.Fatal("the deferred profile did not load")
	}
	if got, ok := cold.GlobalToggleShortcut(); !ok || got != want {
		t.Fatalf("the loaded profile binds (%+v, %v), want (%+v, true)", got, ok, want)
	}
	if len(registrations) != 1 || !registrations[0].enabled || registrations[0].shortcut != want {
		t.Fatalf("registrations after the profile loaded = %+v, want one enable of %+v", registrations, want)
	}
}

func TestGlobalShortcutReconcileReleasesAndReports(t *testing.T) {
	type registration struct {
		shortcut app.GlobalShortcut
		enabled  bool
	}
	var calls []registration
	var registerErr error
	options := testOptions(t)
	options.SetGlobalToggleShortcut = func(shortcut app.GlobalShortcut, enabled bool) error {
		calls = append(calls, registration{shortcut, enabled})
		if enabled {
			return registerErr
		}
		return nil
	}
	state := newTestState(t, options)
	state.globalToggleShortcut = keymap.Chord{}
	state.applyGlobalToggleShortcut()
	if len(calls) != 1 || calls[0].enabled || calls[0].shortcut != (app.GlobalShortcut{}) {
		t.Fatalf("an unbound profile registered %+v, want a single release", calls)
	}

	calls = nil
	registerErr = errors.New("hotkey already registered")
	state.setGlobalToggleChord(keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'm'})
	state.applyGlobalToggleShortcut()
	if len(calls) != 1 || !calls[0].enabled {
		t.Fatalf("a bound profile registered %+v, want one enable", calls)
	}
	if !strings.Contains(state.globalToggleError, "hotkey already registered") {
		t.Fatalf("the failed registration is not shown on the settings row: %q", state.globalToggleError)
	}
}
