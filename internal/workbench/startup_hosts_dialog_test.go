package workbench

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/localshell"
)

func startupSettingsState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	state.localShellMenu.discover = func() []localshell.Choice {
		return []localshell.Choice{{Name: "Bash", Path: "/bin/bash", Default: true}, {Name: "Fish", Path: "/bin/fish"}}
	}
	return state
}

func paintStartupHosts(state *State) *gfx.Canvas {
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 760})
	return &canvas
}

func startupCheckbox(t *testing.T, canvas *gfx.Canvas, id gfx.ID, checked bool) gfx.Hit {
	t.Helper()
	hit, ok := hitByID(canvas, id)
	if !ok || hit.Role != gfx.RoleCheckbox || hit.Checked != checked {
		t.Fatalf("%v: found=%v role=%v checked=%v, want checkbox checked=%v", id, ok, hit.Role, hit.Checked, checked)
	}
	return hit
}

func TestStartupHostsTriggerAndDisable(t *testing.T) {
	state := startupSettingsState(t)
	trigger := func(disabled bool) {
		t.Helper()
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 2400})
		button, ok := hitByID(&canvas, hitSettingsStartupHosts)
		if !ok || button.Role != gfx.RoleButton || button.Disabled != disabled || button.Value != state.startupSummary() {
			t.Fatalf("trigger found=%v role=%v disabled=%v value=%q, want disabled=%v summary=%q", ok, button.Role, button.Disabled, button.Value, disabled, state.startupSummary())
		}
	}
	trigger(false)
	state.Click(hitSettingsStartupHosts)
	if state.modal != modalStartupHosts {
		t.Fatal("enabled trigger did not open the picker")
	}
	state.Click(hitStartupHostsLocal)
	state.Click(hitStartupHostsSelectedOnly)
	state.Click(hitSettingsStartupEnable)
	if state.modal != modalNone || state.startupEnabled || state.startupHostsDialog.selectedOnly {
		t.Fatal("disabling startup did not dismiss and reset the picker")
	}
	trigger(true)
	state.Click(hitSettingsStartupHosts)
	if state.modal != modalNone {
		t.Fatal("disabled trigger opened the picker")
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || !saved.StartupDisabled || !saved.StartupLocal {
		t.Fatalf("disabled=%v local=%v err=%v, want disabled with choice kept", saved.StartupDisabled, saved.StartupLocal, err)
	}
	state.Click(hitSettingsStartupEnable)
	trigger(false)
}

func TestStartupHostsDisabledInAnotherWindow(t *testing.T) {
	for _, next := range []string{"wake-reuse", "wake-link", "paint", "click", "key", "scroll"} {
		t.Run(next, func(t *testing.T) {
			options := testOptions(t)
			options.Group = NewGroup()
			raises := 0
			options.Raise = func() { raises++ }
			first := newTestState(t, options)
			first.animationsOff = true
			options.WindowID = 2
			options.Raise = nil
			second := newTestState(t, options)
			for _, window := range []*State{first, second} {
				window.Click(hitSettings)
				window.selectSettingsCategory(settingsConnection)
			}
			first.Click(hitSettingsStartupHosts)
			var invalidator app.Invalidator
			first.options.Invalidate = invalidator.Invalidate
			driver, err := app.NewDriver(first.WindowConfig(app.Config{
				Title: "startup hosts", Width: 960, Height: 760, Tree: Tree(),
				Invalidator: &invalidator,
				Paint:       first.Paint, OnWake: first.Wake, OnPointer: first.Pointer, OnKey: first.Key, OnScroll: first.Scroll,
				TextInput: func(c app.TextInputContext) *app.TextInput {
					if editor := first.EditorFor(c.ID); editor != nil {
						return &app.TextInput{Editor: editor}
					}
					return nil
				},
			}), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(driver.Close)
			local, ok := hitByIDInSnapshot(driver.Snapshot(), hitStartupHostsLocal)
			if !ok {
				t.Fatal("default terminal chip not painted")
			}
			switch next {
			case "wake-reuse":
				first.launchBacklog = [][]string{{"--reuse-window"}}
			case "wake-link":
				first.launchBacklog = [][]string{{"ssh://alice@example.com"}}
			}
			second.Click(hitSettingsStartupEnable)
			if first.startupEnabled || second.startupEnabled {
				t.Fatal("startup was not disabled in both windows")
			}
			if first.EditorFor(hitStartupHostsQuery) != nil {
				t.Error("disabled picker still routed search input")
			}
			switch next {
			case "wake-reuse":
				if err := driver.Pump(); err != nil {
					t.Fatal(err)
				}
				if len(first.launchBacklog) != 0 || raises != 1 || first.modal != modalNone {
					t.Fatalf("wake-reuse: backlog=%d raises=%d modal=%v", len(first.launchBacklog), raises, first.modal)
				}
			case "wake-link":
				if err := driver.Pump(); err != nil {
					t.Fatal(err)
				}
				if len(first.launchBacklog) != 0 || first.modal != modalOpenLink {
					t.Fatalf("wake-link: backlog=%d modal=%v, want modalOpenLink", len(first.launchBacklog), first.modal)
				}
				return
			case "paint":
				paintStartupHosts(first)
			case "click":
				first.Click(local.ID)
			case "key":
				if result := first.Key(gfx.KeyEvent{Key: gfx.KeyEnter}); !result.Handled || !result.Repaint {
					t.Errorf("key after disable: %+v", result)
				}
			case "scroll":
				if result := first.Scroll(gfx.ScrollEvent{X: 480, Y: 220, DeltaY: 48}); !result.Handled || !result.Repaint {
					t.Errorf("scroll after disable: %+v", result)
				}
			}
			if first.modal != modalNone || first.startupLocal {
				t.Fatalf("after %s: modal=%v local=%v", next, first.modal, first.startupLocal)
			}
			first.Click(local.ID)
			saved, _, err := loadState(options.StatePath)
			if err != nil || first.startupLocal || !saved.StartupDisabled || saved.StartupLocal {
				t.Fatalf("stale click: local=%v saved disabled=%v local=%v err=%v", first.startupLocal, saved.StartupDisabled, saved.StartupLocal, err)
			}
		})
	}
}

func TestStartupHostsBlocksNewTab(t *testing.T) {
	state := startupSettingsState(t)
	state.Click(hitSettingsStartupHosts)
	before := len(state.sessions)
	state.Click(hitNewTab)
	if state.modal != modalStartupHosts || len(state.sessions) != before {
		t.Fatalf("New Tab changed picker: modal=%v sessions=%d, want %d", state.modal, len(state.sessions), before)
	}
}

func TestStartupHostsLocalWithoutCatalog(t *testing.T) {
	state := startupSettingsState(t)
	state.hosts = nil
	state.hiddenShells = []string{"/bin/fish"}
	state.Click(hitSettingsStartupHosts)
	canvas := paintStartupHosts(state)
	if !containsCanvasText(canvas, state.messages.HostsEmpty) {
		t.Fatal("no empty catalog message")
	}
	local := startupCheckbox(t, canvas, hitStartupHostsLocal, false)
	fish := startupCheckbox(t, canvas, hitStartupHostsShells.At(1), false)
	if local.Label != state.messages.LocalShellDefault || fish.Label != "Fish" || !state.shellHidden(state.localShellMenu.choices[1]) {
		t.Fatal("expected the default and the shell hidden from ordinary pickers")
	}
	check := func(wantLocal bool, wantShell string) {
		t.Helper()
		canvas := paintStartupHosts(state)
		startupCheckbox(t, canvas, local.ID, wantLocal)
		startupCheckbox(t, canvas, fish.ID, wantShell != "")
		saved, _, err := loadState(state.options.StatePath)
		if err != nil || saved.StartupLocal != wantLocal || saved.StartupShell != wantShell {
			t.Fatalf("saved local=%v shell=%q err=%v, want %v %q", saved.StartupLocal, saved.StartupShell, err, wantLocal, wantShell)
		}
	}
	state.Click(local.ID)
	check(true, "")
	state.Click(fish.ID)
	check(false, "/bin/fish")
	state.Click(hitStartupHostsShells.At(99))
	check(false, "/bin/fish")
	state.Click(fish.ID)
	check(false, "")
	state.Click(fish.ID)
	state.Click(local.ID)
	check(true, "")
	state.Click(fish.ID)
	reloaded := newTestState(t, state.options)
	if reloaded.startupLocal || reloaded.startupShell != "/bin/fish" {
		t.Fatalf("reload: local=%v shell=%q", reloaded.startupLocal, reloaded.startupShell)
	}
}

func TestStartupHostsMissingShellAndLiveWSL(t *testing.T) {
	state := startupSettingsState(t)
	state.startupShell = "/opt/lost-shell"
	state.save()
	state.Click(hitSettingsStartupHosts)
	canvas := paintStartupHosts(state)
	missing := startupCheckbox(t, canvas, hitStartupHostsMissingShell, true)
	if missing.Label != "lost-shell" || !slices.ContainsFunc(canvas.Texts(), func(label gfx.Text) bool {
		return label.Value == "lost-shell" && label.Style.Color == state.pal.warning
	}) {
		t.Fatal("missing shell was not shown by basename in warning color")
	}
	state.Click(missing.ID)
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.StartupShell != "" {
		t.Fatalf("removed shell still saved as %q, err=%v", saved.StartupShell, err)
	}
	if _, ok := hitByID(paintStartupHosts(state), missing.ID); ok {
		t.Fatal("removed shell still visible")
	}

	state.startupShell = "wsl:Debian"
	state.localShellMenu.listing = make(chan []localshell.Choice, 1)
	if got := state.startupSummary(); got != "WSL: Debian" {
		t.Fatalf("pending WSL summary = %q, want %q", got, "WSL: Debian")
	}
	canvas = paintStartupHosts(state)
	if _, ok := hitByID(canvas, hitStartupHostsMissingShell); ok {
		t.Fatal("pending WSL distribution shown as missing warning while discovery is running")
	}
	pending := startupCheckbox(t, canvas, hitStartupHostsPendingShell, true)
	if pending.Label != "WSL: Debian" || !slices.ContainsFunc(canvas.Texts(), func(label gfx.Text) bool {
		return label.Value == "WSL: Debian" && label.Style.Color == state.pal.text
	}) {
		t.Fatalf("pending WSL shell label = %q, expected normal text style", pending.Label)
	}

	state.localShellMenu.listing <- []localshell.Choice{{Name: "WSL: Debian", Path: "WSL:Debian"}}
	canvas = paintStartupHosts(state)
	if _, ok := hitByID(canvas, hitStartupHostsMissingShell); ok {
		t.Fatal("detected distribution still marked missing")
	}
	if _, ok := hitByID(canvas, hitStartupHostsPendingShell); ok {
		t.Fatal("detected distribution still shown as pending")
	}
	distro := startupCheckbox(t, canvas, hitStartupHostsShells.At(2), true)
	state.Click(distro.ID)
	if state.startupShell != "" {
		t.Fatal("case-insensitive WSL choice did not toggle off")
	}

	state.startupShell = "wsl:Removed"
	state.localShellMenu.listing = nil
	canvas = paintStartupHosts(state)
	missingWSL := startupCheckbox(t, canvas, hitStartupHostsMissingShell, true)
	if missingWSL.Label != "WSL: Removed" || !slices.ContainsFunc(canvas.Texts(), func(label gfx.Text) bool {
		return label.Value == "WSL: Removed" && label.Style.Color == state.pal.warning
	}) {
		t.Fatalf("missing WSL shell label = %q, expected warning style", missingWSL.Label)
	}
	state.Click(missingWSL.ID)
	if state.startupShell != "" {
		t.Fatal("missing WSL shell did not clear on click")
	}
}

func TestStartupHostsWSLClickAfterDistroRemoval(t *testing.T) {
	state := startupSettingsState(t)
	state.Click(hitSettingsStartupHosts)
	update := func(distros ...localshell.Choice) *gfx.Canvas {
		state.localShellMenu.listing = make(chan []localshell.Choice, 1)
		state.localShellMenu.listing <- distros
		return paintStartupHosts(state)
	}
	debian := localshell.Choice{Name: "Debian", Path: "wsl:Debian"}
	fedora := localshell.Choice{Name: "Fedora", Path: "wsl:Fedora"}
	canvas := update(debian, fedora)
	pressed := startupCheckbox(t, canvas, hitStartupHostsShells.At(2), false)
	remaining := startupCheckbox(t, canvas, hitStartupHostsShells.At(3), false)
	if pressed.Label != debian.Name || remaining.Label != fedora.Name {
		t.Fatal("expected Debian followed by Fedora")
	}
	canvas = update(fedora)
	state.Click(pressed.ID)
	if state.startupShell != "" {
		t.Fatalf("stale Debian click selected %q", state.startupShell)
	}
	if _, ok := hitByID(canvas, pressed.ID); ok {
		t.Fatal("removed Debian hit was reused")
	}
	state.Click(startupCheckbox(t, canvas, remaining.ID, false).ID)
	if state.startupShell != fedora.Path {
		t.Fatalf("original Fedora hit selected %q", state.startupShell)
	}
	fedora.Path = "WSL:fedora"
	state.Click(startupCheckbox(t, update(fedora), remaining.ID, true).ID)
	if state.startupShell != "" {
		t.Fatal("case-only path change prevented toggling Fedora off")
	}
}

func TestStartupHostsSummaryAfterDeletion(t *testing.T) {
	state := startupSettingsState(t)
	hosts := []Host{{ID: 1, CatalogID: "a", Label: "Gateway"}, {ID: 2, CatalogID: "b", Label: "Storage"}}
	state.Click(hitSettingsStartupHosts)
	for _, tc := range []struct {
		ids  []string
		want string
	}{
		{[]string{"b"}, state.messages.SettingsStartupNone},
		{[]string{"b", "a"}, "Gateway"},
	} {
		state.startupHosts = slices.Clone(tc.ids)
		state.hosts = hosts
		paintStartupHosts(state)
		if state.startupHostsDialog.selectedCount != len(tc.ids) {
			t.Fatalf("before deletion: expected %d selected hosts", len(tc.ids))
		}
		state.hosts = hosts[:1]
		summary := state.startupSummary()
		canvas := paintStartupHosts(state)
		count := fmt.Sprintf(state.messages.Dashboard.PickerCount, len(tc.ids)-1, 1, 1)
		if summary != tc.want || !containsCanvasText(canvas, count) || !slices.Equal(state.startupHosts, tc.ids) {
			t.Fatalf("after deletion: summary=%q selected=%d ids=%v, want %q, %q, %v", summary, state.startupHostsDialog.selectedCount, state.startupHosts, tc.want, count, tc.ids)
		}
	}
}

func TestStartupHostsAllProtocols(t *testing.T) {
	state := startupSettingsState(t)
	state.hosts = nil
	protocols := []hostProtocol{protocolSSH, protocolRDP, protocolVNC, protocolTelnet, protocolFTP, protocolSFTP,
		protocolSerial, protocolADB, protocolLocal, protocolWSL, protocolWeb, protocolSPICE}
	for i, protocol := range protocols {
		id := fmt.Sprintf("choice-%d", i)
		state.hosts = append(state.hosts, Host{ID: uint32(i + 1), CatalogID: id, Protocol: protocol, Label: id})
	}
	state.hosts = append(state.hosts, Host{ID: 99, Label: "Unsaved"})
	state.Click(hitSettingsStartupHosts)
	canvas := paintStartupHosts(state)
	var want []string
	for _, host := range state.hosts {
		card := startupCheckbox(t, canvas, hitStartupHostsList.At(int(host.ID)), false)
		state.Click(card.ID)
		if host.CatalogID != "" {
			want = append(want, host.CatalogID)
		}
	}
	if !slices.Equal(state.startupHosts, want) {
		t.Fatalf("selected %v, want only all saved hosts %v", state.startupHosts, want)
	}
	canvas = paintStartupHosts(state)
	for _, host := range state.hosts {
		startupCheckbox(t, canvas, hitStartupHostsList.At(int(host.ID)), host.CatalogID != "")
	}
}

func TestStartupHostsGroupsSearchAndOrder(t *testing.T) {
	state := startupSettingsState(t)
	state.hosts = []Host{
		{ID: 1, CatalogID: "alpha", Label: "Gateway", Address: "10.2.3.4", User: "Alice", Group: " West ", Tags: "edge"},
		{ID: 2, CatalogID: "beta", Label: "Graphics", Protocol: protocolRDP, Group: "East"},
		{ID: 3, CatalogID: "gamma", Label: "Storage", Protocol: protocolVNC, Group: "West"},
	}
	state.Click(hitSettingsStartupHosts)
	canvas := paintStartupHosts(state)
	view := &state.startupHostsDialog
	if len(view.rows) != 4 || view.rows[0].header != "East  1 / 1" || view.rows[2].header != "West  2 / 2" {
		t.Fatal("groups were not trimmed, sorted and counted")
	}
	alpha, beta, gamma := hitStartupHostsList.At(1), hitStartupHostsList.At(2), hitStartupHostsList.At(3)
	state.Click(startupCheckbox(t, canvas, gamma, false).ID)
	for _, tc := range []struct {
		query string
		want  gfx.ID
	}{{"gATEway", alpha}, {"10.2", alpha}, {"ALICE", alpha}, {"EdGe", alpha}, {" east ", beta}, {"rdp", beta}} {
		view.queryField.SetText(tc.query)
		canvas = paintStartupHosts(state)
		if _, ok := hitByID(canvas, tc.want); !ok || view.shown != 1 || view.total != 3 || view.selectedCount != 1 {
			t.Fatalf("query %q hit=%v, counts selected=%d shown=%d total=%d", tc.query, ok, view.selectedCount, view.shown, view.total)
		}
		if _, ok := hitByID(canvas, gamma); ok {
			t.Fatalf("query %q left unrelated card visible", tc.query)
		}
	}
	state.Click(beta)
	view.queryField.SetText("West")
	state.Click(hitStartupHostsSelectedOnly)
	canvas = paintStartupHosts(state)
	startupCheckbox(t, canvas, hitStartupHostsSelectedOnly, true)
	startupCheckbox(t, canvas, gamma, true)
	if view.shown != 1 || view.selectedCount != 2 || view.rows[0].header != "West  1 / 2" {
		t.Fatal("selected-only filter lost the group or overall totals")
	}
	state.Click(gamma)
	if !containsCanvasText(paintStartupHosts(state), state.messages.HostPickerNoMatches) {
		t.Fatal("empty selection under filter did not show no matches")
	}
	state.Click(hitStartupHostsSelectedOnly)
	state.Click(alpha)
	state.Click(gamma)
	want := []string{"beta", "alpha", "gamma"}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || !slices.Equal(saved.StartupHosts, want) || !slices.Equal(state.startupHosts, want) {
		t.Fatalf("selection=%v saved=%v err=%v, want %v", state.startupHosts, saved.StartupHosts, err, want)
	}
	view.queryField.SetText("mosh")
	paintStartupHosts(state)
	state.hosts[0].Terminal = terminalMosh
	startupCheckbox(t, paintStartupHosts(state), alpha, true)
}

func TestStartupHostsVirtualListKeepsPosition(t *testing.T) {
	state := startupSettingsState(t)
	state.hosts = make([]Host, 1200)
	for i := range state.hosts {
		label := fmt.Sprintf("Server-%04d", i)
		state.hosts[i] = Host{ID: uint32(i + 1), CatalogID: label, Label: label, Group: "Fleet"}
	}
	state.Click(hitSettingsStartupHosts)
	canvas := paintStartupHosts(state)
	view := &state.startupHostsDialog
	painted := 0
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitStartupHostsList {
			painted++
		}
	}
	// Viva includes overscan in Visible and estimates the viewport on first paint.
	start, end := view.list.Visible()
	if view.shown != 1200 || painted == 0 || end >= len(view.rows)-1 || painted > (end-start+1)*view.key.columns {
		t.Fatalf("showing %d hosts with %d cards painted for rows %d..%d", view.shown, painted, start, end)
	}
	firstCard := startupCheckbox(t, canvas, hitStartupHostsList.At(1), false)
	scroll := state.Scroll(gfx.ScrollEvent{
		X: firstCard.Bounds.X + 8, Y: firstCard.Bounds.Y + 8, Target: firstCard.ID,
		DeltaY: 480, Precise: true, Viewport: gfx.Size{Width: 960, Height: 760},
	})
	paintStartupHosts(state)
	if first, _ := view.list.Visible(); !scroll.Handled || first == 0 {
		t.Fatalf("wheel handled=%v first row=%d, want scrolled list", scroll.Handled, first)
	}
	view.list.ScrollTo(200, ui.ListStart)
	paintStartupHosts(state)
	canvas = paintStartupHosts(state)
	first, last := view.list.Visible()
	if first < 100 || last <= first+1 {
		t.Fatalf("unexpected virtual range %d..%d", first, last)
	}
	card := hitStartupHostsList.At(int(view.rows[(first+last)/2].hosts[0].ID))
	state.Click(startupCheckbox(t, canvas, card, false).ID)
	canvas = paintStartupHosts(state)
	startupCheckbox(t, canvas, card, true)
	if now, _ := view.list.Visible(); now != first {
		t.Fatalf("checking moved first row from %d to %d", first, now)
	}
	view.queryField.SetText("server")
	paintStartupHosts(state)
	if now, _ := view.list.Visible(); now != 0 {
		t.Fatalf("new query kept first row at %d", now)
	}
}

func TestStartupHostsEscapeAndDone(t *testing.T) {
	state := startupSettingsState(t)
	state.Click(hitSettingsStartupHosts)
	paintStartupHosts(state)
	editor := state.EditorFor(hitStartupHostsQuery)
	if editor == nil {
		t.Fatal("query editor is not routed")
	}
	editor.Insert("abc")
	editor.SetMarkedText("候选", text.Range{})
	escape := gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitStartupHostsQuery}
	before := editor.String()
	if result := state.Key(escape); !result.Handled || state.modal != modalStartupHosts || !editor.CompositionActive() || editor.String() != before {
		t.Fatal("Escape interrupted composition or closed the dialog")
	}
	editor.CancelComposition()
	if result := state.Key(escape); !result.Handled || !result.Repaint || result.Focus != hitStartupHostsQuery || editor.String() != "" || state.modal != modalStartupHosts {
		t.Fatalf("first Escape did not clear and refocus the query: %+v", result)
	}
	editor.Insert("\r\n" + strings.Repeat("主", 260))
	if editor.RuneCount() != 256 || strings.ContainsAny(editor.String(), "\r\n") {
		t.Fatal("reset search lost its single-line or length restriction")
	}
	state.Key(escape)
	if result := state.Key(escape); !result.Handled || !result.Repaint || result.Focus != hitSettingsStartupHosts || !result.FocusVisible || state.modal != modalNone {
		t.Fatalf("empty Escape did not close and refocus the trigger: %+v", result)
	}
	state.Click(hitSettingsStartupHosts)
	state.Click(hitStartupHostsSelectedOnly)
	state.EditorFor(hitStartupHostsQuery).Insert("abc")
	canvas := paintStartupHosts(state)
	done, ok := hitByID(canvas, hitStartupHostsClose)
	if !ok || done.Label != state.messages.SettingsManageDone {
		t.Fatal("Done is missing")
	}
	state.Click(done.ID)
	view := &state.startupHostsDialog
	if state.modal != modalNone || state.EditorFor(hitStartupHostsQuery) != nil || view.selectedOnly || view.query.String() != "" || view.rows != nil || view.chosen != nil {
		t.Fatal("Done left dialog state behind")
	}
	state.Click(hitSettingsStartupHosts)
	canvas = paintStartupHosts(state)
	startupCheckbox(t, canvas, hitStartupHostsSelectedOnly, false)
	if view.queryField.Text() != "" || view.shown != len(state.hosts) {
		t.Fatal("reopened dialog retained a filter")
	}
}

func TestStartupHostsWindowEvents(t *testing.T) {
	state := startupSettingsState(t)
	driver := modalEventDriverSize(t, state, 1280, 1400)
	clickPaintedHit(t, driver, hitSettingsStartupHosts)
	if state.modal != modalStartupHosts || driver.Snapshot().Focused != hitStartupHostsQuery {
		t.Fatal("clicking the settings trigger did not focus search")
	}
	if err := driver.Type("Router"); err != nil {
		t.Fatal(err)
	}
	if state.startupHostsDialog.shown != 1 {
		t.Fatalf("typing Router left %d hosts", state.startupHostsDialog.shown)
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalStartupHosts || state.startupHostsDialog.query.String() != "" {
		t.Fatal("window Escape did not clear search first")
	}
	clickPaintedHit(t, driver, hitStartupHostsLocal)
	clickPaintedHit(t, driver, hitStartupHostsList.At(int(state.hosts[0].ID)))
	clickPaintedHit(t, driver, hitStartupHostsSelectedOnly)
	if !state.startupLocal || !state.startupHostSelected(state.hosts[0]) || state.startupHostsDialog.shown != 1 {
		t.Fatal("window clicks did not select the terminal and filter to the chosen host")
	}
	state.launchBacklog = [][]string{{"--reuse-window", "--background"}}
	clickPaintedHit(t, driver, hitStartupHostsClose)
	if state.modal != modalNone || len(state.launchBacklog) != 0 {
		t.Fatalf("Done: modal=%v pending launches=%d", state.modal, len(state.launchBacklog))
	}
}

func TestStartupHostsWheelAtWindowMargin(t *testing.T) {
	state := startupSettingsState(t)
	state.Click(hitSettingsStartupHosts)
	driver := modalEventDriverSize(t, state, 960, 760)
	event := gfx.ScrollEvent{X: -1, Y: 220, DeltaY: 48}
	if err := driver.Scroll(event); err != nil {
		t.Fatal(err)
	}
	if result := state.Scroll(event); !result.Handled || state.modal != modalStartupHosts {
		t.Fatalf("margin wheel: handled=%v modal=%v", result.Handled, state.modal)
	}
}

func TestStartupHostsManyShellsAtMinimumWindow(t *testing.T) {
	state := startupSettingsState(t)
	for i := range 18 {
		state.localCustomShells = append(state.localCustomShells, localCustomShell{
			Name: fmt.Sprintf("PowerShell Enterprise Local Environment %d", i),
			Path: fmt.Sprintf("/my/bin/shell%d", i),
		})
	}
	state.Click(hitSettingsStartupHosts)
	driver := modalEventDriverSize(t, state, MinimumWindowWidth, MinimumWindowHeight)
	hit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		control, ok := hitByIDInSnapshot(driver.Snapshot(), id)
		if !ok || control.Bounds.Width <= 0 || control.Bounds.Height <= 0 || control.Bounds.Y+control.Bounds.Height > MinimumWindowHeight {
			t.Fatalf("control %v found=%v bounds=%v", id, ok, control.Bounds)
		}
		return control
	}
	hit(hitStartupHostsQuery)
	hit(hitStartupHostsClose)
	host := hit(hitStartupHostsList.At(int(state.hosts[0].ID)))
	local := hit(hitStartupHostsLocal)
	if err := driver.Scroll(gfx.ScrollEvent{
		X: local.Bounds.X + 8, Y: local.Bounds.Y + 8, DeltaY: 1000, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	last := len(state.localShellMenu.choices) - 1
	shell := hit(hitStartupHostsShells.At(last))
	clickPaintedHit(t, driver, shell.ID)
	clickPaintedHit(t, driver, host.ID)
	if state.startupShell != state.localShellMenu.choices[last].Path || !state.startupHostSelected(state.hosts[0]) {
		t.Fatal("expected both the final shell and first host to be selectable")
	}
}

func TestStartupHostsCaseDistinctUnixShells(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows shell paths are case-insensitive")
	}
	state := startupSettingsState(t)
	state.localCustomShells = []localCustomShell{
		{Name: "Legacy", Path: "/opt/tools/cli"},
		{Name: "Current", Path: "/opt/tools/CLI"},
	}
	state.Click(hitSettingsStartupHosts)
	driver := modalEventDriverSize(t, state, 960, 760)
	var legacyHit, currentHit gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID.Scope() != hitStartupHostsShells {
			continue
		}
		switch hit.Label {
		case "Legacy":
			legacyHit = hit
		case "Current":
			currentHit = hit
		}
	}
	if legacyHit.ID.IsZero() || currentHit.ID.IsZero() || legacyHit.ID == currentHit.ID {
		t.Fatalf("expected distinct hits for Legacy (%v) and Current (%v)", legacyHit.ID, currentHit.ID)
	}
	clickPaintedHit(t, driver, currentHit.ID)
	if state.startupShell != "/opt/tools/CLI" {
		t.Fatalf("startupShell = %q, want /opt/tools/CLI", state.startupShell)
	}
	if got := state.startupSummary(); got != "Current" {
		t.Fatalf("startupSummary = %q, want Current", got)
	}
	var legacyChecked, currentChecked bool
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == legacyHit.ID {
			legacyChecked = hit.Checked
		}
		if hit.ID == currentHit.ID {
			currentChecked = hit.Checked
		}
	}
	if legacyChecked || !currentChecked {
		t.Fatalf("checked state Legacy=%v Current=%v, want false/true", legacyChecked, currentChecked)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.StartupShell != "/opt/tools/CLI" {
		t.Fatalf("saved StartupShell = %q err=%v, want /opt/tools/CLI", saved.StartupShell, err)
	}
}
