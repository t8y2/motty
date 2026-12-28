//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestRightClickOnHostMenuPaddingDoesNotOpenTheBlankMenu(t *testing.T) {
	state := manyHostsState(t, 3)
	state.hostView = hostViewGrid
	state.setActiveSection(sectionHosts)
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Rest())
	card, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostList.At(int(state.hosts[0].ID)))
	if !ok {
		t.Fatal("missing host card")
	}
	x, y := card.Bounds.X+card.Bounds.Width/2, card.Bounds.Y+card.Bounds.Height/2
	must(view.RightClick(x, y))
	must(view.Rest())
	if !state.hostMenu.open {
		t.Fatal("missing host menu")
	}
	// The menu opens at the pointer. Its corner belongs to the menu even
	// though no actionable row owns it.
	must(view.RightClick(x, y))
	must(view.Rest())
	if state.hostBlankMenu.open || !state.hostMenu.open {
		t.Fatal("the menu's padding acted like empty grid space")
	}
	room := state.hostsGridViewport
	must(view.RightClick(room.X+room.Width/2, room.Y+room.Height-10))
	must(view.Rest())
	if !state.hostBlankMenu.open || state.hostMenu.open {
		t.Fatal("right click outside the menu did not reach the grid")
	}
}

func TestNewTabCopiesSSHConnectionWithoutPassword(t *testing.T) {
	state := manyHostsState(t, 1)
	host := &state.hosts[0]
	host.Address, host.User, host.Port = "127.0.0.1", "root", 23001
	host.finish()
	openEmptyTab(state)
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	row, ok := hitByIDSnapshot(view.Snapshot().Hits, hitNewTabHostList.At(0))
	if !ok {
		t.Fatal("missing new-tab host")
	}
	if err := view.RightClick(row.Bounds.X+20, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !state.hostMenu.newTab || !state.hostMenu.open {
		t.Fatal("missing new-tab menu")
	}
	clickPageMenuRow(t, state, state.messages.CopySSHConnectionInfo)
	if copied != "root@127.0.0.1 -p 23001" {
		t.Fatalf("copied %q", copied)
	}
}

func TestNewTabPickerCopiesRightClickedSSHHost(t *testing.T) {
	state := manyHostsState(t, 2)
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.Click(hitNewTab)
	visible := switchPickerRow(t, state, hitConnectPickList.At(int(state.hosts[1].ID)))
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Rest())
	row, ok := hitByIDSnapshot(view.Snapshot().Hits, hitCommandPaletteItems.At(visible))
	if !ok {
		t.Fatal("missing SSH host in new-tab picker")
	}
	must(view.RightClick(row.Bounds.X+20, row.Bounds.Y+row.Bounds.Height/2))
	must(view.Rest())
	choice, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostMenuCopySSH)
	if !ok {
		t.Fatal("missing copy action in new-tab picker")
	}
	must(view.Click(choice.Bounds.X+20, choice.Bounds.Y+choice.Bounds.Height/2))
	must(view.Rest())
	if copied != "ops@10.0.0.2 -p 22" || state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatalf("copied %q, modal %v, connect %v", copied, state.modal, state.commandPalette.connect)
	}

	must(view.RightClick(row.Bounds.X+20, row.Bounds.Y+row.Bounds.Height/2))
	must(view.Rest())
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostMenuCopySSH); !ok {
		t.Fatal("copy menu did not reopen")
	}
	must(view.Keys("Escape"))
	must(view.Rest())
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostMenuCopySSH); ok || state.modal != modalCommandPalette {
		t.Fatal("first Escape should dismiss only the copy menu")
	}
	must(view.Keys("Escape"))
	must(view.Rest())
	if state.modal != modalNone {
		t.Fatal("second Escape should dismiss the picker")
	}
}

func TestNewTabCopySSHOmitsPromptedUsername(t *testing.T) {
	state := manyHostsState(t, 1)
	state.sshPromptUsername = true
	state.systemUser = "local-user"
	host := state.hosts[0]
	host.User = ""
	host.finish()
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.copySSHConnectionInfo(host)
	if copied != "10.0.0.1 -p 22" {
		t.Fatalf("copied %q before the login was supplied", copied)
	}
}
