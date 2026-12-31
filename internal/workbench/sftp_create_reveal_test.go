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
	area := sftpColumnMinName + sftpColumnMinSize + sftpColumnMinModified +
		sftpColumnMinimums[sftpColumnOwner] + sftpColumnMinimums[sftpColumnGroup] + sftpColumnMinimums[sftpColumnPermissions]
	if _, compact := state.sftpPanelColumnPreferences(area, 0, false); compact {
		t.Fatal("regular columns fit the file panel without gaps")
	}
	if _, compact := state.sftpPanelColumnPreferences(area, sftpColumnNameGap, false); !compact {
		t.Fatal("the same area cannot fit the independent window's column gaps")
	}
}

func TestSFTPAutoColumnsCompactIgnoresChosenWidths(t *testing.T) {
	state := &State{sftpColumns: defaultSFTPColumnPreferences()}
	state.sftpColumnWidthsChosen = true
	state.sftpColumnDraggedWidths = sftpColumnMetrics{300, 300, 300, 300, 300, 300}
	state.sftpColumnNameMinWidth = 300
	fit := sftpColumnMinName + sftpColumnMinSize + sftpColumnMinModified +
		sftpColumnMinimums[sftpColumnOwner] + sftpColumnMinimums[sftpColumnGroup] + sftpColumnMinimums[sftpColumnPermissions] +
		5*sftpColumnNameGap
	if _, compact := state.sftpPanelColumnPreferences(fit, sftpColumnNameGap, false); compact {
		t.Fatalf("intrinsic minimum fit %v reported compact because another layout chose widths", fit)
	}
	if _, compact := state.sftpPanelColumnPreferences(fit-1, sftpColumnNameGap, false); !compact {
		t.Fatalf("area %v below the intrinsic minimum fit stayed regular", fit-1)
	}
}

func TestRemoteFilesPanelRespectsCustomizedColumns(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified")
	if prefs, _ := state.sftpPanelColumnPreferences(253, 0, false); !prefs.detailsEnabled() {
		t.Fatal("legacy preferences should auto-fill detail columns")
	}
	state.openSFTPColumnSettings()
	dialog := openSFTPColumnPreview(t, state)
	assertEnabled := func(key sftpColumnKey, want bool) {
		t.Helper()
		hit, ok := hitByIDSnapshot(dialog.Snapshot().Hits, hitSFTPColumnSettingsToggles.At(int(key)))
		if !ok || hit.Checked != want {
			t.Fatalf("column %v: switch visible=%t checked=%t, want visible and checked=%t", key, ok, hit.Checked, want)
		}
	}
	details := []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions}
	for _, key := range details {
		assertEnabled(key, true)
	}
	if got, want := state.sftpFilesColumnsSummary(), fmt.Sprintf(state.messages.Tools.FilesColumnsEnabledFmt, 5, 5); got != want {
		t.Fatalf("default column summary = %q, want %q", got, want)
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
	toggle(sftpColumnSize)
	if err := dialog.Frame(); err != nil {
		t.Fatal(err)
	}
	assertEnabled(sftpColumnSize, false)
	for _, key := range details {
		assertEnabled(key, true)
	}
	for _, key := range details {
		toggle(key)
	}
	toggle(sftpColumnModified)

	state.restoreSFTPSettings(savedState{SFTPColumns: state.sftpColumns.String()})
	if prefs, _ := state.sftpPanelColumnPreferences(490, 0, false); prefs.visibleOptional() != 0 {
		t.Fatalf("remote columns after restore = %s, want only Name", prefs)
	}

	state.clickSFTPColumnSettings(hitSFTPColumnSettingsReset)
	if prefs, _ := state.sftpPanelColumnPreferences(490, 0, false); prefs.customized || prefs.visibleOptional() != 5 {
		t.Fatal("reset should restore automatic detail columns")
	}
	if err := dialog.Frame(); err != nil {
		t.Fatal(err)
	}
	for _, key := range details {
		assertEnabled(key, true)
	}
	toggle(sftpColumnOwner)
	if state.sftpColumns.enabled(sftpColumnOwner) || !state.sftpColumns.enabled(sftpColumnGroup) || !state.sftpColumns.enabled(sftpColumnPermissions) {
		t.Fatalf("first Owner toggle saved %s, want only Owner off", state.sftpColumns)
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

func TestSFTPColumnSettingsValueKeepsOnlyNecessaryCustomizedMarker(t *testing.T) {
	defaults := defaultSFTPColumnPreferences()
	if got := defaults.settingsValue(); got != defaults.String() {
		t.Fatalf("default settings value = %q, want %q", got, defaults.String())
	}
	const legacy = "name:1,permissions:0,owner:0,group:0,size:0,modified:1"
	restored := restoreSFTPColumnPreferences(legacy)
	if !restored.customized || restored.settingsValue() != legacy {
		t.Fatalf("legacy layout settings value = %q customized=%t, want %q", restored.settingsValue(), restored.customized, legacy)
	}
	if back := restoreSFTPColumnPreferences(restored.settingsValue()); back != restored {
		t.Fatalf("legacy layout settings roundtrip = %q, want %q", back.String(), restored.String())
	}
	explicit := defaults.withDetails()
	for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
		explicit.setEnabled(key, false)
	}
	if !explicit.customized || explicit.entries != defaults.entries {
		t.Fatal("explicit all-hidden detail columns did not stay customized on the default layout")
	}
	want := sftpColumnCustomizedPrefix + defaults.String()
	if got := explicit.settingsValue(); got != want {
		t.Fatalf("explicit default settings value = %q, want %q", got, want)
	}
	if back := restoreSFTPColumnPreferences(explicit.settingsValue()); back != explicit {
		t.Fatalf("explicit default settings roundtrip = %q, want %q", back.String(), explicit.String())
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
		const files = localListingInlineEntries
		for index := 0; index < files; index++ {
			name := filepath.Join(dir, fmt.Sprintf("file-%02d.txt", index))
			if err := os.WriteFile(name, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		view := openLocalPane(t, state, session, dir)
		waitLocalRows(t, state, view, files)
		view.lfolder.setFilter("file-00")
		state.applySFTPFilter(view, &view.lfolder, true)
		state.Click(hitSFTPNewDirectory)
		const name = ".new-folder"
		replaceSFTPDialogText(t, state, name)
		state.Click(hitSFTPDialogSubmit)
		waitLocalRows(t, state, view, files+1)
		index := sftpRowNameIndex(view.lfolder.rows, name)
		if index < 0 || view.lfolder.selected != index || !view.lfolder.rows[index].selected {
			t.Fatalf("new local folder not revealed: index=%d selected=%d", index, view.lfolder.selected)
		}
		if want := fmt.Sprintf(state.messages.SFTPDirectoryCreatedFmt, filepath.Join(dir, name)); view.status.text != want {
			t.Fatalf("local creation status = %q, want %q", view.status.text, want)
		}
	})

	t.Run("remote hidden", func(t *testing.T) {
		state, session, _, remote := openTestSFTP(t)
		view := session.files
		if view.showHidden {
			state.clickSFTPFilter(view, hitSFTPHiddenToggle)
		}
		if err := remote.Mkdir("/home/test/.other"); err != nil {
			t.Fatal(err)
		}
		state.Click(hitSFTPNewDirectory)
		replaceSFTPDialogText(t, state, ".drafts")
		state.Click(hitSFTPDialogSubmit)
		waitSFTP(t, state, session, func(view *sftpView) bool {
			return !view.busy && view.hasEntry(".drafts")
		})
		index := sftpRowIndexOrNegative(view, ".drafts")
		if index < 0 || view.selected != index || !view.rows[index].selected {
			t.Fatalf("new hidden folder not revealed: index=%d selected=%d", index, view.selected)
		}
		if !view.hasEntry(".other") || sftpRowIndexOrNegative(view, ".other") >= 0 || view.showHidden || state.sftpShowHidden {
			t.Fatal("revealing the created folder changed hidden-file visibility for other entries")
		}
		if want := fmt.Sprintf(state.messages.SFTPDirectoryCreatedFmt, "/home/test/.drafts"); view.status.text != want {
			t.Fatalf("remote creation status = %q, want %q", view.status.text, want)
		}
		state.clickSFTPFilter(view, hitSFTPHiddenToggle)
		state.clickSFTPFilter(view, hitSFTPHiddenToggle)
		if sftpRowIndexOrNegative(view, ".drafts") >= 0 {
			t.Fatal("turning off hidden files should also hide the previously revealed folder")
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
