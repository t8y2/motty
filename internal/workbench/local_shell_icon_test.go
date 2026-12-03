package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

func TestALocalShellWithoutItsOwnMarkWearsTheSystemBadge(t *testing.T) {
	state := &State{pal: &lightPalette}
	host := Host{ID: localHostID, System: sshconn.SystemDarwin, localShell: "/bin/zsh"}
	var canvas gfx.Canvas
	state.paintLocalShellIcon(&canvas, host, gfx.Rect{Width: 28, Height: 28}, lightPalette.workspace)
	art, ok := systemBadgeArt(sshconn.SystemDarwin, false)
	if !ok {
		t.Fatal("macOS has no badge")
	}
	rectangles := canvas.Rectangles()
	if !slices.ContainsFunc(rectangles, func(rectangle gfx.Rectangle) bool { return rectangle.Color == art.background }) {
		t.Fatalf("a local zsh terminal did not wear its system badge: %v", rectangles)
	}
}
