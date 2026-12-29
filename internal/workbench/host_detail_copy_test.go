package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
)

func TestHostDetailSelectAndCopy(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.setLanguage(i18n.Chinese)
	state.setAppearance(appearanceDark)
	shell.say("\x1b[32mdeploy@gateway\x1b[0m:~$ ")
	state.Wake()
	host := addStreamHost(state, Host{Label: "生产网关", Address: "10.24.8.16", Port: 2222, User: "deploy", Protocol: protocolSSH, Tags: "生产, 华东", Notes: "发布服务 · 仅限内网访问"})
	state.hostsPanel.open, state.hostsPanel.stale = true, true
	var copied string
	state.options.SetClipboardText = func(s string) error { copied = s; return nil }
	var inv app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 950, Height: 550, Tree: Tree(), Invalidator: &inv,
		WindowMode: app.WindowCustomTitlebar, TitlebarHeight: TitlebarHeight,
		Paint: state.Paint, OnWake: state.Wake, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
	}), nil, headless.Options{Scale: 1.5})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	defer view.Close()
	driver := view.Driver()
	state.options.Invalidate = inv.Invalidate
	state.options.Now = driver.Now
	must(driver.Paint())
	snap := func(name string) {
		t.Helper()
		must(driver.Paint())
		if dir := os.Getenv("MOTTY_CARD_PREVIEW"); dir != "" {
			must(view.Screenshot(filepath.Join(dir, name+".png")))
		}
	}
	row := state.hostsPanelRowIndex(host.ID)
	if row < 0 {
		t.Fatal("missing row")
	}
	moveToTabHit(t, driver, state.hostsPanel.tree.RowID(row))
	must(driver.Paint())
	advanceHover(t, driver, hostDetailDelay+time.Millisecond)
	advanceHover(t, driver, 200*time.Millisecond)
	snap("hover")
	d := &state.hostDetail
	if !d.open || d.showing != host.ID {
		t.Fatalf("wrong card %d, want %d", d.showing, host.ID)
	}
	find := func(word string) gfx.Rect {
		t.Helper()
		var r gfx.Rect
		for _, item := range driver.Snapshot().Texts {
			if item.Value == word {
				r = item.Bounds
			}
		}
		if r.Width == 0 {
			t.Fatalf("missing %q", word)
		}
		return r
	}
	r := find(host.Address)
	x, y := r.X+1, r.Y+r.Height/2
	must(driver.Move(x, y))
	advanceHover(t, driver, 2*hostDetailLinger)
	must(driver.Press(x, y, gfx.PointerButtonPrimary))
	must(driver.Move(x+28, y))
	must(driver.Move(x+96, y))
	must(driver.Release(x+96, y, gfx.PointerButtonPrimary))
	snap("card")
	if got := d.selection.Text(); got != host.Address {
		t.Fatalf("selection %q, want address %q (open %v, rect %v)", got, host.Address, d.open, r)
	}
	driver.SetClipboard("")
	_, err = driver.ShortcutChord(keymap.Primary, 'c')
	must(err)
	must(driver.Paint())
	if driver.Clipboard() != host.Address && copied != host.Address {
		t.Errorf("shortcut copied %q / %q", driver.Clipboard(), copied)
	}
	must(driver.ClickButton(x+32, y, gfx.PointerButtonSecondary))
	advanceHover(t, driver, 2*hostDetailLinger)
	snap("secondary")
	if !d.open || d.selection.Text() != host.Address {
		t.Fatal("secondary press lost the selected address")
	}
	for _, text := range driver.Snapshot().Texts {
		if text.Value == state.messages.MenuCopy || text.Value == state.messages.MenuSelectAll {
			t.Fatal("secondary press opened an edit menu")
		}
	}
	copied = ""
	moveToTabHit(t, driver, hitHostDetailCopy.At(int(host.ID)))
	icon := hitOf(t, driver, hitHostDetailCopy.At(int(host.ID))).Bounds
	must(driver.Click(icon.X+icon.Width/2, icon.Y+icon.Height/2))
	must(driver.Paint())
	if !strings.Contains(copied, host.Address) || !strings.Contains(copied, host.Notes) {
		t.Fatalf("icon copied %q", copied)
	}
	must(driver.Press(x, y, gfx.PointerButtonPrimary))
	must(driver.Move(x+400, y+120))
	advanceHover(t, driver, hostDetailLinger*2)
	if !d.open {
		t.Fatal("lost card while dragging")
	}
	must(driver.Release(x+400, y+120, gfx.PointerButtonPrimary))
	must(driver.Paint())
	advanceHover(t, driver, hostDetailLinger*2)
	if d.open || d.selection.Has() {
		t.Fatal("stale selection")
	}

	// A new host gets a fresh selection even after a long scrollable note.
	other := addStreamHost(state, Host{Label: "gateway-2", Address: "10.0.0.2", Protocol: protocolSSH, Notes: strings.Repeat("line two\n", 48) + "final note"})
	state.hostsPanel.stale = true
	must(driver.Paint())
	moveToTabHit(t, driver, state.hostsPanel.tree.RowID(state.hostsPanelRowIndex(other.ID)))
	must(driver.Paint())
	advanceHover(t, driver, hostDetailDelay+time.Millisecond)
	advanceHover(t, driver, 200*time.Millisecond)
	snap("long")
	if !d.open || d.showing != other.ID || d.selection.Has() {
		t.Fatal("host change did not reset selection")
	}
	find("line two")
	copied = ""
	state.clickHostsPanel(hitHostDetailCopy.At(int(host.ID)))
	if copied != "" {
		t.Fatal("stale icon copied a different host")
	}
	state.copyHostDetails()
	if !strings.HasSuffix(copied, "final note") || strings.Contains(copied, host.Address) {
		t.Fatalf("wrong host or truncated notes: %q", copied)
	}
	copied = ""
	state.hostPrivacy.enabled = true
	state.copyHostDetails()
	must(driver.Paint())
	if copied != "" || d.open {
		t.Fatal("privacy mode left details available")
	}
}

func TestHostDetailRedactsUserinfo(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	url := "https://deploy:secret@host.example/path"
	host := Host{Protocol: protocolSSH, Label: url, Address: url, Notes: "visit " + url}
	var d hostDetailState
	d.fillFields(state, host)
	for _, field := range d.fields[:d.fieldCount] {
		if strings.Contains(field.value, "secret") {
			t.Fatalf("exposed password in %s", field.label)
		}
	}
	if !strings.Contains(d.fields[0].value, "deploy:xxxxx@host.example") {
		t.Fatal("missing masked URL")
	}
}
