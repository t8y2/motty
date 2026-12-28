package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// A masked password field in the connection prompt keeps the host input method off
// its native editor, so keys are taken as the keyboard layout types them;
// revealing the password hands the input method back.
func TestPasswordPromptKeepsHostInputMethodOffUntilRevealed(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	if state.modal != modalPassword {
		t.Fatalf("modal = %d, want the password prompt", state.modal)
	}
	var native app.TextInput
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "password input method", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			editor := state.EditorFor(context.ID)
			if editor == nil {
				return nil
			}
			native = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
			return &native
		},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	click := func(hit gfx.Hit) {
		t.Helper()
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	click(hitOf(t, driver, hitPasswordField))
	if editor := driver.Snapshot().Editor; editor == nil || !editor.Secure || !editor.DisableIME {
		t.Fatalf("masked field editor = %+v, want Secure with the host input method off", editor)
	}
	show, ok := hitByLabelSnapshot(driver.Snapshot().Hits, state.messages.ShowSecret)
	if !ok {
		t.Fatal("the masked field has no show-password button")
	}
	click(show)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if editor := driver.Snapshot().Editor; editor == nil || editor.Secure || editor.DisableIME {
		t.Fatalf("revealed field editor = %+v, want neither Secure nor the host input method off", editor)
	}
}

// An account password prompt in the terminal keeps the host input method off
// the terminal's native input, as a masked field does, and gives it back when
// output moves past the prompt.
func TestTerminalPasswordPromptKeepsHostInputMethodOff(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	session := &state.sessions[0]
	context := app.TextInputContext{ID: terminalHit(state, 0), Terminal: true}
	if input := state.TerminalInput(context); input == nil || input.DisableIME {
		t.Fatalf("terminal input before the prompt = %+v, want the host input method on", input)
	}
	state.applyOutput(session, []byte("su\r\nPassword: "))
	if input := state.TerminalInput(context); input == nil || !input.DisableIME {
		t.Fatalf("terminal input at a password prompt = %+v, want the host input method off", input)
	}
	state.applyOutput(session, []byte("\r\nroot@server:~# "))
	if input := state.TerminalInput(context); input == nil || input.DisableIME {
		t.Fatalf("terminal input after the prompt = %+v, want the host input method on", input)
	}
}
