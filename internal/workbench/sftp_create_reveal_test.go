package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

func TestDetachedFilesPanelShowsOwnershipColumnsAtNarrowWidth(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, session, _, _ := openTestSFTP(t)
		useTestApplication(state, application)
		state.sftpColumns = defaultSFTPColumnPreferences()
		if !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("could not detach the file panel")
		}
		w := state.detachedPanelFor(sidePanelFiles, session.ID)
		if w == nil {
			t.Fatal("missing detached files panel window")
		}
		window, err := headless.Open(w.config(490, 720, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached files panel: %v", err)
		}
		defer window.Close()
		if err := window.Frame(); err != nil {
			t.Fatalf("Frame: %v", err)
		}
		if !w.sftpPanel.columns.detailsEnabled() {
			t.Fatalf("detached files panel columns = %+v, want ownership columns", w.sftpPanel.columns.entries)
		}
		captureSFTPReviewFrame(t, window, "detached-files-panel.png")
		for _, label := range []string{
			state.messages.SFTPWindow.PropertiesOwner,
			state.messages.SFTPWindow.PropertiesGroup,
			state.messages.SFTPWindow.PropertiesPermissions,
		} {
			if err := window.Expect("text", label); err != nil {
				t.Fatalf("detached files panel missing %q header: %v", label, err)
			}
		}
	})
}

func TestDockedFilesPanelAlsoShowsOwnershipColumns(t *testing.T) {
	state := &State{sftpColumns: defaultSFTPColumnPreferences()}
	prefs, compact := state.sftpPanelColumnPreferences(253, 0, false)
	if !prefs.detailsEnabled() || !compact {
		t.Fatalf("docked panel columns = %+v compact=%t, want compact ownership columns", prefs.entries, compact)
	}
	if local, _ := state.sftpPanelColumnPreferences(253, 0, true); local.detailsEnabled() {
		t.Fatalf("local panel columns = %+v, want saved columns", local.entries)
	}
}

func TestSFTPAutoColumnsUseEachPanesGap(t *testing.T) {
	state := &State{sftpColumns: defaultSFTPColumnPreferences()}
	const area = sftpColumnMinName + sftpColumnMinSize + sftpColumnMinModified + 3*56
	if _, compact := state.sftpPanelColumnPreferences(area, 0, false); compact {
		t.Fatal("regular columns fit the file panel without gaps")
	}
	if _, compact := state.sftpPanelColumnPreferences(area, sftpColumnNameGap, false); !compact {
		t.Fatal("the same area cannot fit the independent window's column gaps")
	}
}

func TestRemoteFilesPanelRespectsCustomizedColumns(t *testing.T) {
	state := &State{sftpColumns: restoreSFTPColumnPreferences("name,size,modified")}
	if prefs, _ := state.sftpPanelColumnPreferences(253, 0, false); !prefs.detailsEnabled() {
		t.Fatal("legacy preferences should auto-fill detail columns")
	}

	toggle := func(key sftpColumnKey) {
		state.clickSFTPColumnSettings(hitSFTPColumnSettingsToggles.At(int(key)))
		for _, width := range []float32{253, 490, 800} {
			prefs, _ := state.sftpPanelColumnPreferences(width, 0, false)
			if prefs != state.sftpColumns {
				t.Fatalf("remote columns after toggling %v at width %v = %s, want %s", key, width, prefs, state.sftpColumns)
			}
		}
	}
	for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
		toggle(key)
	}
	for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
		toggle(key)
	}
	toggle(sftpColumnSize)
	toggle(sftpColumnModified)

	state.restoreSFTPSettings(savedState{SFTPColumns: state.sftpColumns.String()})
	if prefs, _ := state.sftpPanelColumnPreferences(490, 0, false); prefs.visibleOptional() != 0 {
		t.Fatalf("remote columns after restore = %s, want only Name", prefs)
	}

	state.clickSFTPColumnSettings(hitSFTPColumnSettingsReset)
	if prefs, _ := state.sftpPanelColumnPreferences(490, 0, false); !prefs.detailsEnabled() {
		t.Fatal("reset should restore automatic detail columns")
	}
}

func TestRemoteFilesPanelPreservesLegacyColumnLayouts(t *testing.T) {
	for _, tc := range []struct {
		name, layout string
		autoDetails  bool
	}{
		{"default", "name:1,size:1,modified:1,owner:0,group:0,permissions:0", true},
		{"hidden size", "name:1,size:0,modified:1,owner:0,group:0,permissions:0", false},
		{"reordered", "name,modified,size", false},
		{"name only", "name", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &State{}
			state.restoreSFTPSettings(savedState{SFTPColumns: tc.layout})
			prefs, _ := state.sftpPanelColumnPreferences(490, 0, false)
			if prefs.detailsEnabled() != tc.autoDetails {
				t.Fatalf("remote columns = %s, want automatic details %t", prefs, tc.autoDetails)
			}
			if !tc.autoDetails && prefs != state.sftpColumns {
				t.Fatalf("remote columns = %s, want saved layout %s", prefs, state.sftpColumns)
			}
		})
	}
}

func TestSFTPCreateDirectoryRevealsNewFolder(t *testing.T) {
	t.Run("remote", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		session.files.filterOpen = true
		session.files.setFilter("notes")
		state.applySFTPFilter(session.files, &session.files.sftpFolder, true)
		var preview *headless.Session
		if os.Getenv("MOTTY_SFTP_REVIEW_DIR") != "" {
			preview = openSFTPColumnPreview(t, state)
			captureSFTPReviewFrame(t, preview, "reveal-01.png")
		}
		state.Click(hitSFTPNewDirectory)
		replaceSFTPDialogText(t, state, "drafts")
		if preview != nil {
			captureSFTPReviewFrame(t, preview, "reveal-02.png")
		}
		state.Click(hitSFTPDialogSubmit)
		waitSFTP(t, state, session, func(view *sftpView) bool {
			index := sftpRowIndexOrNegative(view, "drafts")
			return !view.busy && index >= 0 && view.selected == index && view.rows[index].selected
		})
		if preview != nil {
			captureSFTPReviewFrame(t, preview, "reveal-03.png")
		}
	})

	t.Run("local", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		dir := t.TempDir()
		for index := 0; index < 40; index++ {
			name := filepath.Join(dir, fmt.Sprintf("file-%02d.txt", index))
			if err := os.WriteFile(name, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		view := openLocalPane(t, state, session, dir)
		waitLocalRows(t, state, view, 40)
		view.lfolder.setFilter("file-00")
		state.applySFTPFilter(view, &view.lfolder, true)
		state.Click(hitSFTPNewDirectory)
		replaceSFTPDialogText(t, state, "zzz-new-folder")
		state.Click(hitSFTPDialogSubmit)
		waitLocalRows(t, state, view, 41)
		index := -1
		for i := range view.lfolder.rows {
			if view.lfolder.rows[i].entry.Name == "zzz-new-folder" {
				index = i
				break
			}
		}
		if index < 0 || view.lfolder.selected != index || !view.lfolder.rows[index].selected {
			t.Fatalf("new local folder not revealed: index=%d selected=%d rows=%+v",
				index, view.lfolder.selected, view.lfolder.rows)
		}
	})
}

func captureSFTPReviewFrame(t *testing.T, view *headless.Session, name string) {
	t.Helper()
	if dir := os.Getenv("MOTTY_SFTP_REVIEW_DIR"); dir != "" {
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.Screenshot(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}
