package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func sftpRemoteReads(remote *workbenchSFTPRemote) int {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	return len(remote.reads)
}

// The completed filter and search summaries are built from stored counts, so
// the next paint must use the current catalog without listing or searching again.
func TestSFTPComposedStatusFollowsLanguageOnRepaint(t *testing.T) {
	english, russian := i18n.For(i18n.English), i18n.For(i18n.Russian)

	t.Run("filter", func(t *testing.T) {
		state, session, _, remote := openTestSFTP(t)
		state.language, state.messages = i18n.English, english
		view := session.files
		state.Click(hitSFTPFilterToggle)
		replaceSFTPFilter(t, state, session, false, "notes")
		waitSFTP(t, state, session, func(view *sftpView) bool {
			return len(view.rows) == 1 && view.filterInputEditor().String() == "notes"
		})
		if got := state.sftpPanelStatus(view, false); got != fmt.Sprintf(english.Tools.FilesFilterCountFmt, 1, 2) {
			t.Fatalf("English filter status = %q", got)
		}

		accepted, navigation, reads := view.acceptedListID, view.navigationID, sftpRemoteReads(remote)
		if !state.setLanguage(i18n.Russian) {
			t.Fatal("language did not change")
		}
		if got, want := state.sftpPanelStatus(view, false), fmt.Sprintf(russian.Tools.FilesFilterCountFmt, 1, 2); got != want {
			t.Fatalf("Russian filter status = %q, want %q", got, want)
		}
		if view.filterInputEditor().String() != "notes" || view.acceptedListID != accepted || view.navigationID != navigation || sftpRemoteReads(remote) != reads {
			t.Fatal("language change changed the filter query or listed again")
		}

		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if !containsCanvasText(&canvas, fmt.Sprintf(russian.Tools.FilesFilterCountFmt, 1, 2)) {
			t.Fatal("Russian filter summary was not painted")
		}

		if !state.setLanguage(i18n.English) {
			t.Fatal("language did not switch back")
		}
		if got, want := state.sftpPanelStatus(view, false), fmt.Sprintf(english.Tools.FilesFilterCountFmt, 1, 2); got != want {
			t.Fatalf("filter status after switching back = %q, want %q", got, want)
		}

		// Clearing the filter returns to the ordinary item count in the
		// language currently on screen.
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		state.Click(hitSFTPFilterClear)
		waitSFTP(t, state, session, func(view *sftpView) bool {
			return view.filterInputEditor().String() == "" && len(view.rows) == 2
		})
		if got, want := state.sftpPanelStatus(view, false), fmt.Sprintf(english.SFTPItemsFmt, 2); got != want {
			t.Fatalf("cleared filter status = %q, want %q", got, want)
		}
	})

	t.Run("recursive search", func(t *testing.T) {
		state, session, _, remote := openTestSFTP(t)
		state.language, state.messages = i18n.English, english
		view := session.files
		folder := &view.sftpFolder
		state.Click(hitSFTPFilterToggle)
		state.Click(hitSFTPSearchToggle)
		replaceSFTPFilter(t, state, session, false, "guide")
		waitSFTP(t, state, session, func(view *sftpView) bool {
			return view.searching() && view.search != nil && !view.search.running && !view.busy
		})
		search := folder.search
		if search == nil {
			t.Fatal("recursive search was not created")
		}
		wantEnglish := fmt.Sprintf(english.Tools.FilesSearchDoneFmt, search.matched, len(search.items))
		if got := state.sftpPanelStatus(view, false); got != wantEnglish {
			t.Fatalf("English search status = %q, want %q", got, wantEnglish)
		}

		accepted, navigation, reads := view.acceptedListID, view.navigationID, sftpRemoteReads(remote)
		if !state.setLanguage(i18n.Russian) {
			t.Fatal("language did not change")
		}
		wantRussian := fmt.Sprintf(russian.Tools.FilesSearchDoneFmt, search.matched, len(search.items))
		if got := state.sftpPanelStatus(view, false); got != wantRussian {
			t.Fatalf("Russian search status = %q, want %q", got, wantRussian)
		}
		if folder.search != search || view.filterInputEditor().String() != "guide" || view.acceptedListID != accepted || view.navigationID != navigation || sftpRemoteReads(remote) != reads {
			t.Fatal("language change restarted the search or listed again")
		}

		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if !containsCanvasText(&canvas, wantRussian) {
			t.Fatal("Russian search summary was not painted")
		}

		if !state.setLanguage(i18n.English) {
			t.Fatal("language did not switch back")
		}
		if got := state.sftpPanelStatus(view, false); got != wantEnglish {
			t.Fatalf("search status after switching back = %q, want %q", got, wantEnglish)
		}
	})
}
