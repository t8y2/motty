//go:build darwin || linux || windows

package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// The docked files panel sits at the window's left by default, so a places
// menu wider than the room left of the chevron would be pushed back against
// the window edge. It opens below the chevron with its right edge lined up
// with the button's, whatever the panel's width.
func TestSFTPPanelDirectoryFavoritesMenuFollowsChevron(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	view := openSFTPColumnPreview(t, state)
	chevron, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPBookmarkList)
	if !ok {
		t.Fatal("docked file panel places button is not visible")
	}
	if err := view.Click(chevron.Bounds.X+chevron.Bounds.Width/2, chevron.Bounds.Y+chevron.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	item := dualLabelHit(t, view, state.messages.SFTPWindow.FavoriteAdd, gfx.RoleMenuItem)
	chevronRight := chevron.Bounds.X + chevron.Bounds.Width
	menuRight := item.Bounds.X + item.Bounds.Width + components.DropdownMenuPadding
	if diff := menuRight - chevronRight; diff < -0.5 || diff > 0.5 {
		t.Fatalf("places menu right edge %.1f, chevron right edge %.1f", menuRight, chevronRight)
	}
	if item.Bounds.Y < chevron.Bounds.Y+chevron.Bounds.Height {
		t.Fatalf("places menu top %.1f is not below the chevron bottom %.1f", item.Bounds.Y, chevron.Bounds.Y+chevron.Bounds.Height)
	}
	if item.Bounds.X-components.DropdownMenuPadding < 0 {
		t.Fatalf("places menu left edge %.1f is outside the window", item.Bounds.X-components.DropdownMenuPadding)
	}
}
