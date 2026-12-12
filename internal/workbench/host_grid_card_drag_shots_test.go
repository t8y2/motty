//go:build darwin || windows || linux

package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

// TestWriteIssue2704Shots writes the frames that show a host card dragged out of
// its group in the card view onto another group's header. It is opt-in because it
// writes files:
//
//	MOTTY_ISSUE2704_SHOTS=/tmp go test -tags vivahead ./internal/workbench \
//	    -run '^TestWriteIssue2704Shots$' -count=1
func TestWriteIssue2704Shots(t *testing.T) {
	dir := os.Getenv("MOTTY_ISSUE2704_SHOTS")
	if dir == "" {
		t.Skip("set MOTTY_ISSUE2704_SHOTS to write the card-drag shots")
	}
	options := testOptions(t)
	hosts := []savedHost{
		{Label: "prod-1", Group: "Servers", Address: "10.0.0.1", User: "deploy", Port: 22},
		{Label: "prod-2", Group: "Servers", Address: "10.0.0.2", User: "deploy", Port: 22},
		{Label: "prod-3", Group: "Servers", Address: "10.0.0.3", User: "deploy", Port: 22},
		{Label: "web-1", Group: "Network", Address: "10.0.1.1", User: "admin", Port: 22},
		{Label: "web-2", Group: "Network", Address: "10.0.1.2", User: "admin", Port: 22},
		{Label: "web-3", Group: "Network", Address: "10.0.1.3", User: "admin", Port: 22},
	}
	if err := saveState(options.StatePath, savedState{Hosts: hosts}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	state.hostView = hostViewGrid
	state.setLanguage(i18n.Chinese)
	size := gfx.Size{Width: 1200, Height: 820}
	config := state.WindowConfig(app.Config{Title: "Motty", Width: int(size.Width), Height: int(size.Height),
		Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key})
	view, err := headless.Open(config, nil, headless.Options{Scale: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	shot := func(name string) {
		t.Helper()
		if err := view.Screenshot(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	find := func(id gfx.ID) (gfx.Hit, bool) {
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}

	sourceID := state.hosts[0].ID // prod-1, in Servers
	source, ok := find(hitHostList.At(int(sourceID)))
	if !ok {
		t.Fatal("source card not painted")
	}
	header, ok := find(hitHostGroupOpenList.At(state.hostGroupIndex("Network")))
	if !ok {
		t.Fatal("Network header not painted")
	}
	shot("issue2704-card-before.png")

	startX, startY := source.Bounds.X+source.Bounds.Width/2, source.Bounds.Y+source.Bounds.Height/2
	atX, atY := header.Bounds.X+header.Bounds.Width/2, header.Bounds.Y+header.Bounds.Height/2
	if err := view.Press(startX, startY); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(startX, startY+hostDragSlop+4); err != nil {
		t.Fatal(err)
	}
	view.Snapshot() // the frame that declares the drag's handles
	if err := view.Move(atX, atY); err != nil {
		t.Fatal(err)
	}
	view.Snapshot()
	shot("issue2704-card-dragging.png")

	if err := view.Release(atX, atY); err != nil {
		t.Fatal(err)
	}
	view.Snapshot()
	shot("issue2704-card-after.png")
}
