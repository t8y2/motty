package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

// The terminal's detached file list has its own window callbacks and page.
func TestDetachedFilesPanelInputAndTooltip(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, session, _, _ := openTestSFTP(t)
		useTestApplication(state, application)
		if !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("could not detach the terminal file list")
		}
		w := state.detachedPanelFor(sidePanelFiles, session.ID)
		if w == nil {
			t.Fatal("missing terminal file list window")
		}
		width, height := w.module.defaultSize()
		window, err := headless.Open(w.config(width, height, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer window.Close()

		t.Run("path", func(t *testing.T) {
			path := state.messages.Tools.FilesPathLabel
			hit, err := window.Locate(path)
			if err != nil {
				t.Fatal(err)
			}
			// The trailing blank part edits the path. The crumbs navigate.
			if err := window.Click(hit.Bounds.X+hit.Bounds.Width-4, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := window.Driver().SelectText(0, len("/home/test")); err != nil {
				t.Fatal(err)
			}
			if err := window.Type("/home/test/docs"); err != nil {
				t.Fatal(err)
			}
			if err := window.Keys("enter"); err != nil {
				t.Fatal(err)
			}
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && view.path == "/home/test/docs" && len(view.rows) == 1 &&
					view.rows[0].entry.Name == "guide.md"
			})
		})

		t.Run("toolbar tooltip", func(t *testing.T) {
			if err := window.Frame(); err != nil {
				t.Fatal(err)
			}
			label := state.messages.Tools.FilesMore
			hit, err := window.Locate(label)
			if err != nil {
				t.Fatal(err)
			}
			if err := window.Move(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := window.Advance(state.Theme().TooltipDelay + time.Millisecond); err != nil {
				t.Fatal(err)
			}
			if !window.HasText(label) {
				t.Fatal("the toolbar button did not show its tooltip")
			}
		})
	})
}
