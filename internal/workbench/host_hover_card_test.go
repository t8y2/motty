package workbench

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
)

func hostDetailDriver(t *testing.T, state *State) *app.Driver {
	t.Helper()
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open, state.hostsPanel.stale = true, true
	return desktopDriver(t, state)
}

func hoverHostDetail(t *testing.T, state *State, driver *app.Driver, hostID uint32) gfx.Hit {
	t.Helper()
	row := state.hostsPanelRowIndex(hostID)
	if row < 0 {
		t.Fatalf("missing session manager row for host %d", hostID)
	}
	bounds := hitOf(t, driver, state.hostsPanel.tree.RowID(row)).Bounds
	if err := driver.Move(bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	buttonID := hitHostDetailCopy.At(int(hostID))
	advanceHover(t, driver, hostDetailDelay-time.Millisecond)
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), buttonID); ok {
		t.Fatal("copy button appeared before the hover delay")
	}
	advanceHover(t, driver, 150*time.Millisecond) // let the popover's entrance finish before measuring text
	button := hitOf(t, driver, buttonID)
	if button.Role != gfx.RoleButton || button.Label != state.messages.HostsPanel.CopyDetails {
		t.Fatalf("copy button role=%v label=%q", button.Role, button.Label)
	}
	return button
}

func TestHostDetailCopyFromHoveredCard(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	state, secret, host := copyCredentialFixture(t)
	notes := "first line\n\n" + strings.Repeat("备注", 320) + strings.Repeat("\nnext line", 13)
	host.Notes = " \r\n" + strings.ReplaceAll(notes, "\n", "\r\n") + "\rlast line "
	host.Tags = " web, staging "
	host.Identity, host.linkPassword, host.LoginCommand = "private-key-id", "link-secret", "login-command"
	host.finish()
	state.hosts[1] = host
	state.hostDataChanged()
	var writes []string
	state.options.SetClipboardText = func(text string) error {
		writes = append(writes, text)
		return nil
	}
	driver := hostDetailDriver(t, state)
	must(driver.Resize(1050, MinimumWindowHeight))
	active, selected := state.activeSessionID, state.hostsPanel.selected
	focus := driver.Snapshot().Focused
	button := hoverHostDetail(t, state, driver, host.ID)
	card := hitOf(t, driver, hitHostDetailCard).Bounds
	if card.Y < 0 || card.Bottom() > MinimumWindowHeight {
		t.Fatalf("long notes pushed the card off screen: %+v", card)
	}
	checkButtonLabels(t, driver, card, button)
	// Moving diagonally from the name to Copy crosses other rows for longer
	// than the normal linger. Pause just inside the card's padding as well.
	row := hitOf(t, driver, state.hostsPanel.tree.RowID(state.hostsPanelRowIndex(host.ID))).Bounds
	startX, startY := row.X+40, row.Y+row.Height/2
	x, y := button.Bounds.X+button.Bounds.Width/2, button.Bounds.Y+button.Bounds.Height/2
	for step := 0; step <= 20; step++ {
		f := float32(step) / 20
		must(driver.Move(startX+(card.X+2-startX)*f, startY+(y-startY)*f))
		advanceHover(t, driver, 20*time.Millisecond)
	}
	advanceHover(t, driver, hostDetailLinger)
	must(driver.Move(x, y))
	advanceHover(t, driver, hostDetailLinger+time.Millisecond)
	if got := driver.Snapshot().Hovered; got != button.ID {
		t.Fatalf("pointer over copy reached %v", got)
	}
	must(driver.Press(x, y, gfx.PointerButtonPrimary))
	must(driver.Move(card.Right()+10, y))
	must(driver.Paint())
	advanceHover(t, driver, hostDetailLinger+time.Millisecond)
	if len(writes) != 0 || hitOf(t, driver, button.ID).Bounds != button.Bounds {
		t.Fatal("press copied early or moved the button")
	}
	must(driver.Move(x, y))
	must(driver.Release(x, y, gfx.PointerButtonPrimary))
	want := "Label: Staging\nProtocol: SSH\nAddress: staging.example.com\nPort: 22\nUser: deploy\nTags: web, staging\nNotes: " + notes + "\nlast line"
	if len(writes) != 1 || writes[0] != want || secret.sensitiveCalls != 0 {
		t.Fatalf("clipboard writes=%q sensitive calls=%d", writes, secret.sensitiveCalls)
	}
	if state.status != state.messages.HostsPanel.DetailsCopied || state.modal != modalNone || driver.Snapshot().Focused != focus ||
		state.activeSessionID != active || len(state.sessions) != 1 || state.hostsPanel.selected != selected {
		t.Fatalf("copy changed session or missed feedback: session=%d selected=%d status=%q", state.activeSessionID, state.hostsPanel.selected, state.status)
	}
	// Even a slow diagonal return to the row's left side must keep the card
	// open, including after the pointer passes the row's horizontal center.
	for step := 1; step <= 20; step++ {
		progress := float32(step) / 20
		must(driver.Move(x+(startX-x)*progress, y+(startY-y)*progress))
		advanceHover(t, driver, 100*time.Millisecond)
		if _, ok := hitByIDInSnapshot(driver.Snapshot(), button.ID); !ok {
			t.Fatal("card disappeared while returning diagonally to its row")
		}
	}
	advanceHover(t, driver, hostDetailLinger+time.Millisecond)
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), button.ID); !ok {
		t.Fatal("card disappeared on returning to its row")
	}
	must(driver.Leave())
	advanceHover(t, driver, hostDetailLinger+20*time.Millisecond)
	state.Click(button.ID)
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), button.ID); ok || len(writes) != 1 {
		t.Fatal("the dismissed card still accepts copies")
	}
}

func TestHostDetailCopyIncludesWSLUser(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := addStreamHost(state, Host{Label: "Build", Protocol: protocolWSL, Address: "Ubuntu", User: "builder"})
	var copied string
	state.options.SetClipboardText = func(text string) error {
		copied = text
		return nil
	}
	driver := hostDetailDriver(t, state)
	button := hoverHostDetail(t, state, driver, host.ID)
	clickPaintedHit(t, driver, button.ID)
	if copied != "Label: Build\nProtocol: WSL\nAddress: Ubuntu\nUser: builder" {
		t.Fatalf("WSL details = %q", copied)
	}
}

func TestHostDetailCopyFitsShortFieldsWithLargeText(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Russian)
	defer state.setInterfaceTextSize(state.interfaceTextSize)
	state.setInterfaceTextSize(interfaceTextSizeMax)
	host := addStreamHost(state, Host{Label: "Dev", Address: "COM2", Protocol: protocolSerial})
	driver := hostDetailDriver(t, state)
	button := hoverHostDetail(t, state, driver, host.ID)
	checkButtonLabels(t, driver, hitOf(t, driver, hitHostDetailCard).Bounds, button)
}

func TestHostDetailCopyFromKeyboard(t *testing.T) {
	for _, remapped := range []bool{false, true} {
		name := "default binding"
		if remapped {
			name = "remapped binding"
		}
		t.Run(name, func(t *testing.T) {
			state, secret, host := copyCredentialFixture(t)
			var copied string
			state.options.SetClipboardText = func(text string) error {
				copied = text
				return nil
			}
			if remapped {
				state.shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt, Char: 'c'})
			}
			state.openHostSession(state.hosts[0])
			state.hostsPanel.open = false
			driver := desktopDriver(t, state)
			chord := state.shortcuts.chords.Chord(shortcutHostsPanel)
			if handled, err := driver.ShortcutChord(chord.Modifiers, rune(chord.Char)); !handled || err != nil {
				t.Fatalf("open session manager: handled=%v error=%v", handled, err)
			}
			for step := 0; step < 30; step++ {
				if _, ok := state.hostsPanelHostFromHit(driver.Snapshot().Focused); ok {
					break
				}
				if err := driver.Key(gfx.KeyTab, 0); err != nil {
					t.Fatal(err)
				}
			}
			rowID := state.hostsPanel.tree.RowID(state.hostsPanelRowIndex(host.ID))
			for step := 0; driver.Snapshot().Focused != rowID && step < len(state.hostsPanel.rows); step++ {
				if err := driver.Key(gfx.KeyDown, 0); err != nil {
					t.Fatal(err)
				}
			}
			if got := driver.Snapshot().Focused; got != rowID {
				t.Fatalf("keyboard focus = %v, want host row %v", got, rowID)
			}
			advanceHover(t, driver, hostDetailDelay+150*time.Millisecond)
			hitOf(t, driver, hitHostDetailCopy.At(int(host.ID)))
			active, selected := state.activeSessionID, state.hostsPanel.selected
			chord = state.shortcuts.chords.Chord(shortcutCopy)
			if handled, err := driver.ShortcutChord(chord.Modifiers, rune(chord.Char)); !handled || err != nil {
				t.Fatalf("copy details: handled=%v error=%v", handled, err)
			}
			const want = "Label: Staging\nProtocol: SSH\nAddress: staging.example.com\nPort: 22\nUser: deploy"
			if copied != want || secret.sensitiveCalls != 0 {
				t.Fatalf("copied details = %q, sensitive calls = %d", copied, secret.sensitiveCalls)
			}
			if driver.Snapshot().Focused != rowID || state.activeSessionID != active || state.hostsPanel.selected != selected {
				t.Fatal("copying details changed keyboard focus, the active session or the selected host")
			}
		})
	}
}

func TestHostDetailCopyUsesCurrentCardAndWaitsForClipboard(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{Protocol: protocolWeb, Address: "https://viewer:secret@example.com/", Tags: " ", Notes: " \r\n "}
	host.Label = autoHostLabel(host)
	host = addStreamHost(state, host)
	var copied string
	var finish func(error)
	state.options.SetClipboardText = func(string) error {
		t.Fatal("used the desktop clipboard instead of the asynchronous writer")
		return nil
	}
	state.options.SetClipboardTextAsync = func(text string, done func(error)) error {
		copied, finish = text, done
		return nil
	}
	driver := hostDetailDriver(t, state)
	old := hoverHostDetail(t, state, driver, state.hosts[0].ID)
	button := hoverHostDetail(t, state, driver, host.ID)
	state.Click(old.ID)
	if finish != nil {
		t.Fatal("old button copied a different card")
	}
	state.secretClipboard.active = true
	clickPaintedHit(t, driver, button.ID)
	const address = "https://viewer:xxxxx@example.com/"
	want := "Label: " + address + "\nProtocol: Web\nAddress: " + address
	if finish == nil || copied != want || state.status == state.messages.HostsPanel.DetailsCopied {
		t.Fatalf("pending clipboard copy=%q status=%q", copied, state.status)
	}
	finish(errors.New("denied"))
	if state.status != state.messages.ActionFeedback.WebClipboardFailed || !state.secretClipboard.active {
		t.Fatalf("failed write status=%q", state.status)
	}
	finish = nil
	clickPaintedHit(t, driver, button.ID)
	if finish == nil {
		t.Fatal("retry did not request a write")
	}
	finish(nil)
	if state.status != state.messages.HostsPanel.DetailsCopied || state.secretClipboard.active {
		t.Fatalf("accepted write status=%q", state.status)
	}
}

func TestHostDetailRedactsWebPasswordsAfterAddressEdit(t *testing.T) {
	const originalAddress = "https://viewer:old-secret@example.com/"
	for _, scenario := range []struct {
		name        string
		label       string
		address     string
		wantLabel   string
		wantAddress string
	}{
		{
			name: "rotated password", label: originalAddress,
			address:     "https://viewer:new-secret@example.com/",
			wantLabel:   "https://viewer:xxxxx@example.com/",
			wantAddress: "https://viewer:xxxxx@example.com/",
		},
		{
			name: "removed password", label: originalAddress,
			address:     "https://viewer@example.com/",
			wantLabel:   "https://viewer:xxxxx@example.com/",
			wantAddress: "https://viewer@example.com/",
		},
		{
			name: "removed userinfo", label: originalAddress,
			address:     "https://example.com/",
			wantLabel:   "https://viewer:xxxxx@example.com/",
			wantAddress: "https://example.com/",
		},
		{
			name: "embedded links", label: "Primary (" + originalAddress + ") / http://other:second-secret@backup.example.com/",
			address:     "https://example.com/",
			wantLabel:   "Primary (https://viewer:xxxxx@example.com/) / http://other:xxxxx@backup.example.com/",
			wantAddress: "https://example.com/",
		},
		{
			name: "encoded password", label: "HTTPS://viewer:old%40secret@[::1]:8443/path?q=1#section",
			address:     "https://viewer:new%3Asecret@example.com/path?q=1#section",
			wantLabel:   "HTTPS://viewer:xxxxx@[::1]:8443/path?q=1#section",
			wantAddress: "https://viewer:xxxxx@example.com/path?q=1#section",
		},
		{
			name: "ordinary label", label: "Production portal",
			address:     "https://viewer:new-secret@example.com/",
			wantLabel:   "Production portal",
			wantAddress: "https://viewer:xxxxx@example.com/",
		},
		{
			name: "username containing at", label: "https://viewer@team:old-secret@example.com/",
			address:     "https://example.com/",
			wantLabel:   "https://viewer@team:xxxxx@example.com/",
			wantAddress: "https://example.com/",
		},
		{
			name: "empty password", label: "https://viewer:@example.com/",
			address:     "https://example.com/",
			wantLabel:   "https://viewer:xxxxx@example.com/",
			wantAddress: "https://example.com/",
		},
		{
			name: "username only", label: "https://viewer@example.com/",
			address:     "https://example.com/path:part?email=viewer@example.com",
			wantLabel:   "https://viewer@example.com/",
			wantAddress: "https://example.com/path:part?email=viewer@example.com",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			host := addStreamHost(state, Host{Protocol: protocolWeb, Address: originalAddress, Label: scenario.label})
			var copied string
			state.options.SetClipboardText = func(text string) error {
				copied = text
				return nil
			}
			driver := hostDetailDriver(t, state)
			button := hoverHostDetail(t, state, driver, host.ID)
			for index := range state.hosts {
				if state.hosts[index].ID == host.ID {
					state.hosts[index].Address = scenario.address
					break
				}
			}
			state.hostDataChanged()
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			if got := state.hostDetail.fields[0].value; got != scenario.wantLabel {
				t.Errorf("preview label = %q, want %q", got, scenario.wantLabel)
			}
			if got := state.hostDetail.fields[2].value; got != scenario.wantAddress {
				t.Errorf("preview address = %q, want %q", got, scenario.wantAddress)
			}
			if got := hitOf(t, driver, hitHostDetailCard).Label; got != scenario.wantLabel {
				t.Errorf("accessible card label = %q, want %q", got, scenario.wantLabel)
			}
			clickPaintedHit(t, driver, button.ID)
			want := "Label: " + scenario.wantLabel + "\nProtocol: Web\nAddress: " + scenario.wantAddress
			if copied != want {
				t.Errorf("copied details = %q, want %q", copied, want)
			}
		})
	}
}

func TestHostDetailCopyRejectsStalePress(t *testing.T) {
	for _, mode := range []string{"privacy", "reorder", "removed", "closed"} {
		t.Run(mode, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.options.SetClipboardText = func(string) error {
				t.Fatal("stale button wrote to the clipboard")
				return nil
			}
			driver := hostDetailDriver(t, state)
			button := hoverHostDetail(t, state, driver, state.hosts[1].ID)
			x, y := button.Bounds.X+button.Bounds.Width/2, button.Bounds.Y+button.Bounds.Height/2
			if err := driver.Press(x, y, gfx.PointerButtonPrimary); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "privacy":
				state.hostPrivacy.enabled = true
			case "reorder":
				state.hostSort.enabled = true
			case "removed":
				state.hosts = append(state.hosts[:1], state.hosts[2:]...)
				state.hostDataChanged()
			case "closed":
				state.hostsPanel.open = false
			}
			state.Click(button.ID) // a queued activation before the next paint
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			if err := driver.Release(x, y, gfx.PointerButtonPrimary); err != nil {
				t.Fatal(err)
			}
			if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitHostDetailCard); ok {
				t.Fatal("stale hover card remained visible")
			}
		})
	}
}
