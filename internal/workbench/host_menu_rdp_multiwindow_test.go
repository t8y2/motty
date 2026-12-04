package workbench

import (
	"strconv"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestRDPHostMenuChoosesOnlyTheMatchingSessionAcrossWindows(t *testing.T) {
	target := Host{Protocol: protocolRDP, Label: "Production", CatalogID: "production", Address: "rdp.example.test", Port: 3389}
	other := target
	other.Label, other.CatalogID = "Separate bookmark", "another-catalog-entry"

	// Independent windows allocate the same numeric session IDs. The menu is
	// opened in the third window, where that ID belongs to another bookmark.
	// The same unrelated bookmark is also live in another window.
	first, firstSession := openedDesktopSession(t, target, newPictureOnly())
	second, secondSession := openedDesktopSession(t, target, newPictureOnly())
	source, otherSession := openedDesktopSession(t, other, newPictureOnly())
	unrelated, unrelatedSession := openedDesktopSession(t, other, newPictureOnly())
	if firstSession.ID != secondSession.ID || secondSession.ID != otherSession.ID {
		t.Fatalf("fixture needs colliding window-local IDs, got %d, %d, %d", firstSession.ID, secondSession.ID, otherSession.ID)
	}
	// A session name is unique within a window and can repeat across windows.
	firstSession.Mention = "production-desktop"
	secondSession.Mention = firstSession.Mention
	otherSession.Mention = "other-bookmark-session"
	unrelatedSession.Mention = "other-window-bookmark-session"
	group := NewGroup()
	windows := []*State{first, second, source, unrelated}
	for index, window := range windows {
		window.options.Group = group
		window.windowID = index + 1
		group.join(window)
	}
	selected := addStreamHost(source, target)
	source.Click(hitHosts)
	rightClickHost(source, selected.ID)
	if !source.hostMenu.open {
		t.Fatal("right-click did not open the selected RDP bookmark")
	}
	canvas, _ := paintedTexts(source)
	if hit, ok := hitByLabelRoleLast(canvas, source.messages.Connect, gfx.RoleMenuItem); !ok || !hit.Disabled {
		t.Fatal("Connect should be disabled for the two live sessions in other windows")
	}
	clickPageMenuRow(t, source, source.messages.MenuDisconnect)
	if firstSession.disconnected || secondSession.disconnected || otherSession.disconnected {
		t.Fatal("opening the session chooser disconnected a session")
	}
	canvas, _ = paintedTexts(source)
	var firstChoice, secondChoice string
	for _, hit := range canvas.Hits() {
		if hit.Role != gfx.RoleMenuItem {
			continue
		}
		switch {
		case strings.Contains(hit.Label, firstSession.Mention) && strings.Contains(hit.Label, strconv.Itoa(first.windowID)):
			firstChoice = hit.Label
		case strings.Contains(hit.Label, secondSession.Mention) && strings.Contains(hit.Label, strconv.Itoa(second.windowID)):
			secondChoice = hit.Label
		case strings.Contains(hit.Label, otherSession.Mention), strings.Contains(hit.Label, unrelatedSession.Mention):
			t.Fatalf("another bookmark with the same address was offered: %q", hit.Label)
		}
	}
	if firstChoice == "" || secondChoice == "" {
		t.Fatalf("missing choice for a live session: first %q, second %q", firstChoice, secondChoice)
	}
	clickPageMenuRow(t, source, secondChoice)
	if source.modal != modalSessionLink || firstSession.disconnected || secondSession.disconnected || otherSession.disconnected {
		t.Fatal("selecting a session must ask before disconnecting it")
	}
	source.Click(hitSessionLinkConfirm)
	if firstSession.disconnected || !secondSession.disconnected || otherSession.disconnected || unrelatedSession.disconnected {
		t.Fatalf("wrong session disconnected: first=%t, chosen=%t, local unrelated=%t, remote unrelated=%t", firstSession.disconnected, secondSession.disconnected, otherSession.disconnected, unrelatedSession.disconnected)
	}
}
