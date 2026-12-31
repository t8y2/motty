package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func replaceSFTPFilter(t *testing.T, state *State, session *Session, local bool, value string) {
	t.Helper()
	folder := &session.files.sftpFolder
	if local {
		folder = &session.files.lfolder
	}
	folder.filterEditor.SetSelection(text.Range{End: folder.filterEditor.RuneCount()})
	state.sftpFilterText(session.ID, local, app.TextEvent{Kind: app.TextInsert, Text: value})
}

// assertSFTPHiddenToggle checks the panel's hidden-files toggle: it is on the
// bar whether or not hidden entries show, and keeps one name in both states.
func assertSFTPHiddenToggle(t *testing.T, state *State) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := hitByID(&canvas, contextID(hitSFTPHiddenToggle))
	if !ok || hit.Label != state.messages.Tools.FilesShowHidden {
		t.Fatalf("hidden toggle=%+v, present=%v, want label %q", hit, ok, state.messages.Tools.FilesShowHidden)
	}
}

func rowNames(rows []*sftpRow) []string {
	names := make([]string, len(rows))
	for index := range rows {
		names[index] = rows[index].entry.Name
	}
	return names
}

func containsCanvasHitLabel(canvas *gfx.Canvas, role gfx.Role, label string) bool {
	for _, hit := range canvas.Hits() {
		if hit.Role == role && strings.HasPrefix(hit.Label, label) {
			return true
		}
	}
	return false
}

func containsCanvasText(canvas *gfx.Canvas, value string) bool {
	for _, text := range canvas.Texts() {
		if text.Value == value {
			return true
		}
	}
	return false
}
