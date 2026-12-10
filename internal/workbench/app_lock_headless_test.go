//go:build windows || darwin || linux

package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/systemauth"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

func TestAppLockKeepsWindowChromeAvailable(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if err := finishAppLock(t, state, appLockEnable, "", "fixture password"); err != nil {
		t.Fatal(err)
	}
	state.lockApplication()
	if !state.appLocked() {
		t.Fatal("profile did not lock")
	}

	config := state.WindowConfig(app.Config{
		Title: "Motty", Width: 1200, Height: 840, Tree: Tree(),
		WindowMode: app.WindowCustomTitlebar, TitlebarHeight: TitlebarHeight,
		WindowControls: state.WindowControlsStyle, Paint: state.Paint, OnPointer: state.Pointer,
	})
	var releaseTarget gfx.ID
	var releaseHandled bool
	pointer := config.OnPointer
	config.OnPointer = func(event gfx.PointerEvent) gfx.EventResult {
		result := pointer(event)
		if event.Kind == gfx.PointerUp {
			releaseTarget, releaseHandled = event.Target, result.Handled
		}
		return result
	}
	var canvas gfx.Canvas
	driver, err := app.NewDriver(config, &canvas)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	x := state.viewport.Width / 2
	if got := driver.PressAt(x, windowBarHeight/2); got != app.PressMove {
		t.Errorf("locked titlebar press=%v, want a native move region", got)
	}
	if got := driver.PressAt(x, windowBarHeight+1); got != app.PressClient {
		t.Errorf("press below the titlebar=%v, want client area", got)
	}
	stale := gfx.PointerEvent{Kind: gfx.PointerUp, X: 20, Y: 20, Viewport: state.viewport, Target: hitWindowSettings}
	if !pointer(stale).Handled {
		t.Fatal("lock screen let a stale workbench control handle a release")
	}
	if runtime.GOOS == "windows" && config.OnShortcut(gfx.KeyEvent{Text: " ", Modifiers: gfx.ModifierAlt}).Handled {
		t.Error("lock screen consumed the Windows window-menu shortcut")
	}
	if state.titlebarTrailing == 0 {
		return // The system draws and routes the buttons.
	}

	style := state.WindowControlsStyle()
	for _, label := range []string{style.Minimize, style.Maximize, style.CloseName} {
		hit, ok := hitByLabelRoleLast(&canvas, label, gfx.RoleButton)
		if !ok {
			t.Fatalf("missing window button %q", label)
		}
		x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
		if got := driver.PressAt(x, y); got != app.PressControl {
			t.Errorf("window button %q press=%v, want a control", label, got)
		}
		if err := driver.Click(x, y); err != nil {
			t.Fatal(err)
		}
		if releaseTarget != hit.ID || releaseHandled {
			t.Errorf("window button %q release target=%v, handled=%t", label, releaseTarget, releaseHandled)
		}
	}
}

func TestAppLockHeadlessEnableLockAndPasswordUnlock(t *testing.T) {
	_, options := newWorld(t)
	options.Group = NewGroup()
	s := newTestState(t, options)
	s.chooseLanguage(i18n.Chinese)
	s.appProtection.supportChecked = true
	s.appProtection.method = systemauth.VerificationUnavailable
	// Use the same invalidator for background KDF completion and the driver,
	// so completion is adopted by Wake on the UI thread, as in a real window.
	s.options.Invalidate = s.options.Invalidator.Invalidate
	view, err := headless.Open(s.WindowConfig(app.Config{
		Title: "Motty", Width: 1200, Height: 840, Tree: Tree(), Invalidator: s.options.Invalidator,
		Paint: s.Paint, OnWake: s.Wake, OnKey: s.Key, OnShortcut: s.Shortcut, OnPointer: s.Pointer, OnScroll: s.Scroll, OnResize: s.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	click := func(id gfx.ID) {
		t.Helper()
		hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok {
			t.Fatalf("missing UI control %v", id)
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	typeField := func(id gfx.ID, value string) {
		t.Helper()
		click(id)
		editor := s.appLockEditor(id)
		if editor == nil {
			t.Fatal("missing password editor")
		}
		editor.SetSelection(text.Range{Start: 0, End: editor.RuneCount()})
		// Deliver key events through OnShortcut before the text event, as
		// a Windows keyboard does. Type inserts text directly and bypasses it.
		for _, r := range value {
			key := string(r)
			if r == ' ' {
				key = "space"
			}
			if err := view.Keys(key); err != nil {
				t.Fatal(err)
			}
		}
		if editor.String() != value {
			t.Fatal("password field did not receive keyboard input")
		}
	}
	waitOperation := func() {
		t.Helper()
		if err := view.WaitFor(func(app.Snapshot) bool { return !s.appLockBusy() }, 15*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	click(hitSettings)
	click(hitSettingsCategoryList.At(int(settingsSecurity)))
	change, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAppLockChange)
	if !ok || !change.Disabled {
		t.Fatal("change-password row is not visibly disabled before enrollment")
	}
	click(hitAppLockToggle)
	if s.appLockEnabled() {
		t.Fatal("the switch enabled protection before password confirmation")
	}
	if err := view.Wait(250 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// An empty master password is still refused; a five-character one that
	// the six-character floor used to reject is now accepted.
	click(hitAppLockFormSubmit)
	if s.appLockBusy() || s.lockUI.error != s.messages.AppLock.Required {
		t.Fatal("accepted an empty master password")
	}
	const password = "test1"
	typeField(hitAppLockFormFields.At(0), password)
	typeField(hitAppLockFormFields.At(1), password)
	click(hitAppLockFormSubmit)
	waitOperation()
	if !s.appLockEnabled() || s.appLocked() || s.modal != modalNone {
		t.Fatalf("enable did not complete: enabled=%v locked=%v modal=%d error=%q", s.appLockEnabled(), s.appLocked(), s.modal, s.lockUI.error)
	}
	click(hitAppLockChange)
	if err := view.Wait(250 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	const changedPassword = "Changed fixture password 2"
	const incorrect = "incorrect"
	typeField(hitAppLockFormFields.At(0), incorrect)
	typeField(hitAppLockFormFields.At(1), changedPassword)
	typeField(hitAppLockFormFields.At(2), changedPassword)
	click(hitAppLockFormSubmit)
	waitOperation()
	if s.modal != modalAppLock || s.lockUI.error != s.messages.AppLock.WrongPassword {
		t.Fatal("wrong current password did not leave the change form open")
	}
	for i, want := range []string{incorrect, changedPassword, changedPassword} {
		if s.lockUI.formFields[i].editor.String() != want {
			t.Fatalf("password field %d was cleared after failed verification", i)
		}
	}
	typeField(hitAppLockFormFields.At(0), password)
	click(hitAppLockFormSubmit)
	waitOperation()
	if s.modal != modalNone {
		t.Fatal("password change did not finish")
	}

	// Open the enrollment dialog without invoking a real system authenticator.
	s.appProtection.method = systemauth.VerificationWindowsHello
	s.appProtection.supportChecked = true
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	click(hitAppLockSystemToggle)
	if err := view.Wait(250 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if s.modal != modalAppLock || s.lockUI.formAction != appLockEnroll {
		t.Fatal("system enrollment dialog did not open")
	}
	typeField(hitAppLockFormFields.At(0), changedPassword)
	click(hitAppLockFormClose)

	click(hitAppLock)
	if !s.appLocked() {
		t.Fatal("sidebar button did not lock the profile")
	}
	s.appProtection.supportChecked = true
	s.appProtection.method = systemauth.VerificationUnavailable
	typeField(hitAppLockPassword, "incorrect password")
	click(hitAppLockSubmit)
	waitOperation()
	if !s.appLocked() || s.lockUI.error != s.messages.AppLock.WrongPassword {
		t.Fatalf("wrong password did not stay locked: locked=%v error=%q", s.appLocked(), s.lockUI.error)
	}
	typeField(hitAppLockPassword, changedPassword)
	click(hitAppLockSubmit)
	waitOperation()
	if s.appLocked() || s.lockUI.error != "" {
		t.Fatalf("password unlock failed: locked=%v error=%q", s.appLocked(), s.lockUI.error)
	}
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAppLockPassword); ok {
		t.Fatal("unlock left the lock page on screen")
	}
	click(hitAppLockToggle)
	if !s.appLockEnabled() || s.lockUI.formAction != appLockDisable {
		t.Fatal("disable switch changed committed protection before confirmation")
	}
	click(hitAppLockFormClose)
	if !s.appLockEnabled() {
		t.Fatal("canceling disable changed protection")
	}
	click(hitAppLockToggle)
	if err := view.Wait(250 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	typeField(hitAppLockFormFields.At(0), changedPassword)
	click(hitAppLockFormSubmit)
	waitOperation()
	if s.appLockEnabled() || s.modal != modalNone {
		t.Fatalf("disable did not finish: enabled=%v error=%q", s.appLockEnabled(), s.lockUI.error)
	}
	if change, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAppLockChange); !ok || !change.Disabled {
		t.Fatal("change-password control did not return to disabled state")
	}
}

// TestAppLockPrefersSystemVerificationWhenTheUserReturns guards the lock
// page's preference for the enrolled system method: Touch ID or Windows Hello
// starts on its own once a locked window has the user's attention, so they do
// not click the button and then touch the sensor. A lock the user asks for
// waits for them to come back instead of asking as they walk away, a canceled
// prompt must leave the master password focused and must not reopen while they
// stay, and returning to the window asks again. A window that opens locked
// asks at once.
func TestAppLockPrefersSystemVerificationWhenTheUserReturns(t *testing.T) {
	_, options := newWorld(t)
	options.Group = NewGroup()
	s := newTestState(t, options)
	prompted := make(chan error, 4)
	var promptErr error
	markers := map[string][]byte{}
	s.appProtection.system = appLockSystem{
		method: func() systemauth.VerificationMethod { return systemauth.VerificationWindowsHello },
		verify: func(context.Context, string) error { prompted <- promptErr; return promptErr },
		load:   func(_, id string) ([]byte, error) { return markers[id], nil },
		store:  func(_, id string, data []byte) error { markers[id] = data; return nil },
		remove: func(_, id string) error { delete(markers, id); return nil },
	}
	const password = "fixture password"
	if err := finishAppLock(t, s, appLockEnable, "", password); err != nil {
		t.Fatal(err)
	}
	if err := finishAppLock(t, s, appLockEnroll, password, ""); err != nil {
		t.Fatal(err)
	}
	<-prompted // the enrollment asked for the system prompt itself

	s.options.Invalidate = s.options.Invalidator.Invalidate
	view, err := headless.Open(s.WindowConfig(app.Config{
		Title: "Motty", Width: 1200, Height: 840, Tree: Tree(), Invalidator: s.options.Invalidator,
		Paint: s.Paint, OnWake: s.Wake, OnKey: s.Key, OnShortcut: s.Shortcut, OnPointer: s.Pointer, OnScroll: s.Scroll, OnResize: s.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	shot := func(name string) {
		t.Helper()
		dir := os.Getenv("MOTTY_APP_LOCK_SCREENSHOTS")
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := view.Screenshot(filepath.Join(dir, name)); err != nil && !errors.Is(err, headless.ErrNoRenderer) {
			t.Fatal(err)
		}
	}

	// Locking is something the user does on the way out. The page waits with
	// the master password focused instead of putting a prompt in front of
	// someone who is leaving.
	released := make(chan struct{})
	promptErr = systemauth.ErrCanceled
	s.appProtection.system.verify = func(context.Context, string) error {
		prompted <- promptErr
		<-released
		return promptErr
	}
	s.lockApplication()
	if !s.appLocked() {
		t.Fatal("profile did not lock")
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-prompted:
		t.Fatal("a lock the user asked for opened the system prompt as they left")
	default:
	}

	// Coming back to the locked window starts the prompt, which is held open so
	// the frame it leaves behind is the one a user sees before touching
	// anything.
	if err := view.Driver().DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-prompted:
		if !errors.Is(err, systemauth.ErrCanceled) {
			t.Fatalf("the automatic prompt failed with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("coming back to the locked window did not start system verification")
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !s.appLockBusy() {
		t.Fatal("the automatic prompt did not put the lock page in its verifying state")
	}
	shot("app-lock-system-verifying.png")
	close(released)
	if err := view.WaitFor(func(app.Snapshot) bool { return !s.appLockBusy() }, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	snapshot := view.Snapshot()
	if !s.appLocked() || s.lockUI.error != "" {
		t.Fatalf("a canceled prompt changed the lock state: locked=%v error=%q", s.appLocked(), s.lockUI.error)
	}
	if snapshot.Focused != hitAppLockPassword {
		t.Fatalf("focus after the prompt = %v, want the master password %v", snapshot.Focused, hitAppLockPassword)
	}
	if _, ok := hitByIDSnapshot(snapshot.Hits, hitAppLockSystem); !ok {
		t.Fatal("the canceled prompt left no system button for a deliberate retry")
	}
	// Staying put does not reopen a prompt the user dismissed.
	shot("app-lock-system-fallback.png")
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := view.Wait(200 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-prompted:
		t.Fatalf("the canceled prompt reopened while the user stayed with %v", err)
	default:
	}

	// The fallback works: the focused field takes the master password, which
	// unlocks without the system method.
	for _, r := range password {
		key := string(r)
		if r == ' ' {
			key = "space"
		}
		if err := view.Keys(key); err != nil {
			t.Fatal(err)
		}
	}
	if submit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAppLockSubmit); !ok {
		t.Fatal("missing the master-password unlock button")
	} else if err := view.Click(submit.Bounds.X+submit.Bounds.Width/2, submit.Bounds.Y+submit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.WaitFor(func(app.Snapshot) bool { return !s.appLocked() }, 15*time.Second); err != nil {
		t.Fatal(err)
	}

	// A later lock the user asks for waits the same way; coming back unlocks
	// through the system method alone, with no input at all.
	released = make(chan struct{})
	promptErr = nil
	s.lockApplication()
	if !s.appLocked() {
		t.Fatal("the profile did not lock again")
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-prompted:
		t.Fatal("a lock the user asked for opened the system prompt as they left")
	default:
	}
	if err := view.Driver().DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-prompted:
		if err != nil {
			t.Fatalf("the automatic prompt failed with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("coming back to the locked window did not start system verification")
	}
	close(released)
	if err := view.WaitFor(func(app.Snapshot) bool { return !s.appLocked() }, 15*time.Second); err != nil {
		t.Fatal(err)
	}

	// A window that opens locked asks at once: this is the startup case the
	// system prompt is for.
	promptErr = systemauth.ErrCanceled
	coldOptions := options
	coldOptions.Group = nil
	coldOptions.WindowID = 2
	cold := newTestState(t, coldOptions)
	cold.options.Invalidate = cold.options.Invalidator.Invalidate
	cold.appProtection.system = appLockSystem{
		method: func() systemauth.VerificationMethod { return systemauth.VerificationWindowsHello },
		verify: func(context.Context, string) error { prompted <- promptErr; return promptErr },
		load:   func(_, id string) ([]byte, error) { return markers[id], nil },
		store:  func(_, id string, data []byte) error { markers[id] = data; return nil },
		remove: func(_, id string) error { delete(markers, id); return nil },
	}
	if !cold.appLocked() || !cold.profileDeferred {
		t.Fatal("the cold window did not start locked")
	}
	coldView, err := headless.Open(cold.WindowConfig(app.Config{
		Title: "Motty", Width: 1200, Height: 840, Tree: Tree(), Invalidator: cold.options.Invalidator,
		Paint: cold.Paint, OnWake: cold.Wake, OnKey: cold.Key, OnShortcut: cold.Shortcut, OnPointer: cold.Pointer, OnScroll: cold.Scroll, OnResize: cold.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer coldView.Close()
	select {
	case err := <-prompted:
		if !errors.Is(err, systemauth.ErrCanceled) {
			t.Fatalf("the cold window's automatic prompt failed with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a window that opened locked waited for a click before starting system verification")
	}
	if err := coldView.WaitFor(func(app.Snapshot) bool { return !cold.appLockBusy() }, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if !cold.appLocked() {
		t.Fatal("a canceled prompt unlocked the window")
	}
}
