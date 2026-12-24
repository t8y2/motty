package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// The find bar's option toggles show captions like "Aa" and ".*"; resting the
// pointer on one shows what it means in the interface language.
func TestFileFindBarOptionsShowTooltips(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Invalidate = func() {}
	doc := &fileDocument{
		owner: state, cacheKey: "file-find-tooltip", location: "/tmp/sample.txt", name: "sample.txt",
		source: state.messages.FileWindow.Local, local: true, ready: true, previewMB: 10,
	}
	doc.loadEditor("alpha beta gamma\nalpha delta")
	state.openDocumentInMainTab(doc)
	doc.openFind(false)

	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for _, test := range []struct {
		id    gfx.ID
		label string
	}{
		{hitDocumentFindCase, state.messages.CodeEditor.FindMatchCase},
		{hitDocumentFindWord, state.messages.CodeEditor.FindWholeWord},
		{hitDocumentFindRegexp, state.messages.CodeEditor.FindRegexp},
	} {
		if _, ok := hitByID(&canvas, test.id); !ok {
			t.Fatalf("find option %s was not painted", tree.Text(test.id))
		}
		var hover gfx.Canvas
		hover.SetClock(func() time.Duration { return time.Second })
		hover.SetInteraction(test.id, gfx.ID{}, gfx.ID{}, false)
		state.Paint(&hover, size)
		shown := false
		for _, painted := range hover.Texts() {
			if painted.Value == test.label {
				shown = true
				break
			}
		}
		if !shown {
			t.Errorf("hovering %s showed no tooltip %q", tree.Text(test.id), test.label)
		}
	}
}
