package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestQuickConnectShortcutOpensTheDialog(t *testing.T) {
	state := newTestState(t, testOptions(t))
	chord := state.shortcuts.chords.Chord(shortcutQuickConnect)
	if !chord.Valid() {
		t.Fatal("Quick Connect has no default shortcut")
	}
	result := state.Shortcut(gfx.KeyEvent{Modifiers: chord.Modifiers, Text: string([]byte{chord.Char})})
	if !result.Handled || state.modal != modalQuickConnect {
		t.Fatalf("shortcut result %+v, modal %d; want the quick connect dialog", result, state.modal)
	}
}

func TestQuickConnectDefaultShortcutIsUnclaimed(t *testing.T) {
	shortcuts := defaultShortcuts()
	chord := shortcuts.chords.Chord(shortcutQuickConnect)
	if !chord.Valid() {
		t.Fatal("Quick Connect has no default shortcut")
	}
	for other := shortcutAction(1); other < shortcutActionCount; other++ {
		if other != shortcutQuickConnect && shortcuts.chords.Chord(other) == chord {
			t.Fatalf("Quick Connect and %v share %s", other, chordLabel(chord))
		}
	}
}

func TestQuickConnectDialogDeclaresInitialFocusAndFieldEditors(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var canvas gfx.Canvas

	state.Click(hitQuickConnect)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if canvas.TrappedFocusScope() != dialogScope || canvas.InitialFocus() != hitQuickConnectAddress {
		t.Fatalf("dialog scope=%d initial focus=%d, want %d/%d",
			canvas.TrappedFocusScope(), canvas.InitialFocus(), dialogScope, hitQuickConnectAddress)
	}
	seen := map[*text.Editor]bool{}
	for _, hit := range []gfx.ID{hitQuickConnectAddress, hitQuickConnectUser, hitQuickConnectPort} {
		editor := state.EditorFor(hit)
		if editor == nil || seen[editor] {
			t.Fatalf("hit %d editor = %p (nil or shared)", hit, editor)
		}
		seen[editor] = true
	}
}

func TestQuickConnectIsOnTheToolbarAndInTheCommandPalette(t *testing.T) {
	state := newTestState(t, testOptions(t))
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(canvas, hitQuickConnect); !ok {
		t.Fatal("the hosts toolbar does not offer Quick Connect")
	}
	state.openCommandPalette()
	if !paletteOffers(state, hitQuickConnect) {
		t.Fatal("the command palette does not offer Quick Connect")
	}
}

func TestQuickConnectLeavesATooNarrowToolbarButStaysInTheCommandPalette(t *testing.T) {
	state := newTestState(t, testOptions(t))
	canvas, _ := narrowSection(t, state)
	if _, ok := hitByID(canvas, hitQuickConnect); ok {
		t.Fatal("Quick Connect spilled out of a toolbar too narrow for its icons")
	}
	state.openCommandPalette()
	if !paletteOffers(state, hitQuickConnect) {
		t.Fatal("the command palette does not offer Quick Connect in a narrow section")
	}
}

func paletteOffers(state *State, target gfx.ID) bool {
	for _, entry := range state.commandPalette.entries {
		if entry.target == target {
			return true
		}
	}
	return false
}

// An input method that is mid-composition owns Enter: the key confirms the
// composition, so it must not submit the dialog or start a connection.
func TestQuickConnectIMEConfirmationDoesNotSubmit(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.openQuickConnect()
	state.quickConnect.address.SetMarkedText("quick.example.com", text.Range{End: len("quick.example.com")})

	result := state.Key(gfx.KeyEvent{Target: hitQuickConnectAddress, Key: gfx.KeyEnter})
	if !result.Handled {
		t.Fatal("IME Enter fell through to another handler")
	}
	if state.modal != modalQuickConnect {
		t.Fatal("confirming IME composition submitted the quick connect dialog")
	}
	if len(world.configs) != 0 {
		t.Fatalf("confirming IME composition dialed %d time(s)", len(world.configs))
	}

	state.quickConnect.address.Unmark()
	state.Key(gfx.KeyEvent{Target: hitQuickConnectAddress, Key: gfx.KeyEnter})
	if state.modal != modalNone || len(world.configs) != 1 {
		t.Fatalf("Enter after the composition did not connect: modal %d, dials %d", state.modal, len(world.configs))
	}
}

func TestQuickConnectConnectsWithoutSavingAHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	hosts := len(state.hosts)

	state.Click(hitQuickConnect)
	if state.modal != modalQuickConnect {
		t.Fatalf("modal = %d, want the quick connect dialog", state.modal)
	}
	typeInto(state, hitQuickConnectAddress, "10.1.2.3")
	state.quickConnect.port = text.Editor{}
	typeInto(state, hitQuickConnectPort, "2222")
	typeInto(state, hitQuickConnectUser, "alice")
	state.Click(hitQuickConnectSubmit)

	if state.modal != modalNone {
		t.Fatalf("modal = %d after connecting, want none", state.modal)
	}
	if len(state.hosts) != hosts {
		t.Fatal("quick connect saved a host")
	}
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d times, want 1", len(world.configs))
	}
	config := world.configs[0]
	if config.Host != "10.1.2.3" || config.Port != 2222 || config.User != "alice" {
		t.Fatalf("dialed %s@%s:%d, want alice@10.1.2.3:2222", config.User, config.Host, config.Port)
	}
}

func TestQuickConnectAddressPortWinsOverTheDefaultPort(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	state.Click(hitQuickConnect)
	typeInto(state, hitQuickConnectAddress, "quick.example.com:2200")
	state.Click(hitQuickConnectSubmit)

	if len(world.configs) != 1 {
		t.Fatalf("dialed %d times, want 1", len(world.configs))
	}
	if config := world.configs[0]; config.Host != "quick.example.com" || config.Port != 2200 {
		t.Fatalf("dialed %s:%d, want quick.example.com:2200", config.Host, config.Port)
	}
}

func TestQuickConnectProtocolSwitchFollowsTheDefaultPort(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openQuickConnect()

	state.quickConnect.protocol = connectionVNC
	state.quickConnectProtocolChanged()
	if got := state.quickConnect.port.String(); got != "5900" {
		t.Fatalf("VNC port = %q, want 5900", got)
	}

	// A port the user typed is not replaced when the protocol changes.
	state.quickConnect.port = text.Editor{}
	state.quickConnect.port.Insert("5959")
	state.quickConnect.protocol = connectionRDP
	state.quickConnectProtocolChanged()
	if got := state.quickConnect.port.String(); got != "5959" {
		t.Fatalf("typed port = %q, want it kept", got)
	}
}

func TestQuickConnectRejectsAnAddressWithoutAHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openQuickConnect()
	state.Click(hitQuickConnectSubmit)

	if state.modal != modalQuickConnect {
		t.Fatalf("modal = %d, want the dialog to stay open", state.modal)
	}
	if state.dialogError == "" {
		t.Fatal("no error was shown for an empty address")
	}
}

func TestQuickConnectReadsALoginFromTheAddress(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	state.Click(hitQuickConnect)
	typeInto(state, hitQuickConnectAddress, "bob@quick.example.com:2200")
	state.Click(hitQuickConnectSubmit)

	if len(world.configs) != 1 {
		t.Fatalf("dialed %d times, want 1", len(world.configs))
	}
	if config := world.configs[0]; config.User != "bob" || config.Host != "quick.example.com" || config.Port != 2200 {
		t.Fatalf("dialed %s@%s:%d, want bob@quick.example.com:2200", config.User, config.Host, config.Port)
	}
}

// A URL scheme or a password in the userinfo must not become the login: that
// text would otherwise be kept in the connected session.
func TestQuickConnectRejectsURLCredentials(t *testing.T) {
	for _, test := range []struct {
		name, address, user string
	}{
		{"scheme", "ssh://alice:password@quick.example.com", ""},
		{"userinfo password", "alice:password@quick.example.com", ""},
		{"password in the user field", "quick.example.com", "alice:password"},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			hosts := len(state.hosts)
			state.Click(hitQuickConnect)
			typeInto(state, hitQuickConnectAddress, test.address)
			if test.user != "" {
				typeInto(state, hitQuickConnectUser, test.user)
			}
			state.Click(hitQuickConnectSubmit)

			if state.modal != modalQuickConnect || state.dialogError == "" {
				t.Fatalf("modal %d, error %q; want the dialog open with an error", state.modal, state.dialogError)
			}
			if len(world.configs) != 0 || len(state.sessions) != 0 || len(state.hosts) != hosts {
				t.Fatalf("dialed %d, sessions %d, hosts %d→%d; want nothing connected or saved",
					len(world.configs), len(state.sessions), hosts, len(state.hosts))
			}
		})
	}
}

func TestQuickConnectEditedPortWinsOverTheAddressPort(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitQuickConnect)
	typeInto(state, hitQuickConnectAddress, "quick.example.com:2200")
	// Retype the default value: the edit still means the user chose the port.
	port := &state.quickConnect.port
	port.SetSelection(text.Range{Start: 0, End: port.RuneCount()})
	port.Insert("22")
	state.Click(hitQuickConnectSubmit)

	if len(world.configs) != 1 {
		t.Fatalf("dialed %d times, want 1", len(world.configs))
	}
	if config := world.configs[0]; config.Port != 22 {
		t.Fatalf("dialed port %d, want the edited 22", config.Port)
	}
}

func TestQuickConnectAsksForTheRDPAccount(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openQuickConnect()
	state.quickConnect.protocol = connectionRDP
	typeInto(state, hitQuickConnectAddress, "desk.example.com")
	state.Click(hitQuickConnectSubmit)

	if state.modal != modalQuickConnect || state.dialogError == "" {
		t.Fatalf("modal %d, error %q: want the dialog open with an account error", state.modal, state.dialogError)
	}
}

func TestQuickConnectRejectsAnInvalidPort(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openQuickConnect()
	typeInto(state, hitQuickConnectAddress, "quick.example.com")
	state.quickConnect.port = text.Editor{}
	typeInto(state, hitQuickConnectPort, "70000")
	state.Click(hitQuickConnectSubmit)

	if state.modal != modalQuickConnect || state.dialogError == "" {
		t.Fatalf("modal %d, error %q: want the dialog open with an error", state.modal, state.dialogError)
	}
}
