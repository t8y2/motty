package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func sftpMenuRowIDs(rows menuRows) map[gfx.ID]bool {
	ids := make(map[gfx.ID]bool, rows.count)
	for i := range rows.count {
		entry := rows.entry(i)
		if !entry.separator {
			ids[entry.item.ID] = true
		}
	}
	return ids
}

func checkSFTPBackgroundCopiesPath(t *testing.T, state *State, preview *headless.Session, list gfx.Rect, want string) {
	t.Helper()
	var copied string
	state.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}
	if err := preview.RightClick(list.X+24, list.Y+list.Height-12); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	action, ok := snapshotMenuHit(preview, state.messages.SFTPWindow.CopyCurrentPath)
	if !ok || action.Disabled {
		t.Fatal("missing enabled Copy current path in the background menu")
	}
	if err := preview.Click(action.Bounds.X+action.Bounds.Width/2, action.Bounds.Y+action.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if copied != want {
		t.Fatalf("copied %q, want current directory %q", copied, want)
	}
}
