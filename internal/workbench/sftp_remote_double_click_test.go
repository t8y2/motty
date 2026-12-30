package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

type editorLaunch struct {
	mu      sync.Mutex
	paths   []string
	schemes []string
	links   []string
	customs [][2]string
}

func (launch *editorLaunch) recordPath(path string) {
	launch.mu.Lock()
	launch.paths = append(launch.paths, path)
	launch.mu.Unlock()
}

func (launch *editorLaunch) recordScheme(scheme, link string) {
	launch.mu.Lock()
	launch.schemes = append(launch.schemes, scheme)
	launch.links = append(launch.links, link)
	launch.mu.Unlock()
}

func (launch *editorLaunch) recordCustom(executable, path string) {
	launch.mu.Lock()
	launch.customs = append(launch.customs, [2]string{executable, path})
	launch.mu.Unlock()
}

func (launch *editorLaunch) snapshot() (paths, schemes, links []string, customs [][2]string) {
	launch.mu.Lock()
	defer launch.mu.Unlock()
	return append([]string(nil), launch.paths...), append([]string(nil), launch.schemes...), append([]string(nil), launch.links...), append([][2]string(nil), launch.customs...)
}

func stubEditorLaunch(state *State) *editorLaunch {
	launch := &editorLaunch{}
	state.options.OpenPath = func(path string) error {
		launch.recordPath(path)
		return nil
	}
	state.options.OpenSchemeURL = func(scheme, link string) error {
		launch.recordScheme(scheme, link)
		return nil
	}
	state.options.LaunchCustomEditor = func(executable, path string) error {
		launch.recordCustom(executable, path)
		return nil
	}
	return launch
}

func chooseRemoteEditor(state *State, editor ExternalEditor) {
	state.chooseDefaultEditor(editor)
}

func waitExternalEdit(t *testing.T, state *State, session *Session, view *sftpView) *externalEdit {
	t.Helper()
	waitSFTPWorkspace(t, state, func() bool { return state.editForRemoteView(view, session.ID, "/home/test/notes.txt") != nil })
	edit := state.editForRemoteView(view, session.ID, "/home/test/notes.txt")
	if edit == nil {
		t.Fatal("external edit did not start")
	}
	if len(state.fileWindows.documents) != 0 {
		t.Fatal("also opened a built-in editor")
	}
	return edit
}

func waitBuiltInEditor(t *testing.T, state *State) {
	t.Helper()
	if state.edits.opening.active || len(state.fileWindows.documents) != 1 {
		t.Fatal("expected only the built-in editor")
	}
}

func doubleClickPanelFile(t *testing.T, state *State, view *sftpView, name string) {
	t.Helper()
	index := sftpRowIndex(t, view, name)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: contextID(hitSFTPEntryList.At(index - view.first))})
}

func assertReceivingApp(t *testing.T, state *State, launch *editorLaunch, editor ExternalEditor, local, customPath string) {
	t.Helper()
	waitSFTPWorkspace(t, state, func() bool {
		paths, schemes, _, customs := launch.snapshot()
		return len(paths)+len(schemes)+len(customs) > 0
	})
	paths, schemes, links, customs := launch.snapshot()
	switch editor {
	case editorNone:
		if len(paths) != 1 || paths[0] != local || len(schemes) != 0 || len(customs) != 0 {
			t.Fatalf("system app got paths=%v schemes=%v customs=%v, want %q", paths, schemes, customs, local)
		}
	case editorVSCode, editorZed:
		if len(schemes) != 1 || schemes[0] != string(editor) || len(paths) != 0 || len(customs) != 0 {
			t.Fatalf("%s got schemes=%v links=%v paths=%v customs=%v", editor, schemes, links, paths, customs)
		}
		if !strings.Contains(links[0], string(editor)+"://file") || !strings.Contains(links[0], filepath.Base(local)) {
			t.Fatalf("%s link = %q, want a file URL for %q", editor, links[0], local)
		}
	case editorCustom:
		if len(customs) != 1 || customs[0][0] != customPath || customs[0][1] != local || len(paths) != 0 || len(schemes) != 0 {
			t.Fatalf("custom editor got customs=%v paths=%v schemes=%v, want %q %q", customs, paths, schemes, customPath, local)
		}
	default:
		t.Fatalf("unexpected editor %q", editor)
	}
}

func TestRemoteDoubleClickHonorsDefaultEditor(t *testing.T) {
	customPath := filepath.Join(t.TempDir(), "editor"+customEditorExtension())
	if err := os.WriteFile(customPath, []byte("editor"), 0o755); err != nil {
		t.Fatal(err)
	}
	previousCustom := customEditorChoice
	customEditorChoice = func() bool { return true }
	t.Cleanup(func() { customEditorChoice = previousCustom })

	editors := []ExternalEditor{editorMotty, editorNone, editorVSCode, editorZed, editorCustom}
	for _, editor := range editors {
		t.Run("panel/"+editorTestName(editor), func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			launch := stubEditorLaunch(state)
			chooseRemoteEditor(state, editor)
			state.customEditorPath = customPath
			view := session.files
			doubleClickPanelFile(t, state, view, "notes.txt")
			if editor == editorMotty {
				waitBuiltInEditor(t, state)
				paths, schemes, _, customs := launch.snapshot()
				if len(paths)+len(schemes)+len(customs) != 0 {
					t.Fatalf("Motty handed the file to paths=%v schemes=%v customs=%v", paths, schemes, customs)
				}
				return
			}
			edit := waitExternalEdit(t, state, session, view)
			assertReceivingApp(t, state, launch, editor, edit.local, customPath)
		})
		t.Run("workspace/"+editorTestName(editor), func(t *testing.T) {
			state, _, w, _, tab, _, _ := openSFTPWorkspaceFixture(t)
			launch := stubEditorLaunch(state)
			chooseRemoteEditor(state, editor)
			state.customEditorPath = customPath
			w.activateEntry(1, rowIndexOnSide(t, w, 1, "notes.txt"), true)
			if editor == editorMotty {
				waitBuiltInEditor(t, state)
				paths, schemes, _, customs := launch.snapshot()
				if len(paths)+len(schemes)+len(customs) != 0 {
					t.Fatalf("Motty handed the file to paths=%v schemes=%v customs=%v", paths, schemes, customs)
				}
				return
			}
			edit := waitExternalEdit(t, state, &tab.session, tab.view)
			assertReceivingApp(t, state, launch, editor, edit.local, customPath)
		})
	}
}

func TestRemoteDoubleClickKeepsEditorDuringDownload(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	launch := stubEditorLaunch(state)
	state.chooseDefaultEditor(editorVSCode)
	doubleClickPanelFile(t, state, view, "notes.txt")
	if !state.edits.opening.active {
		t.Fatal("expected a pending download")
	}
	state.chooseDefaultEditor(editorMotty)
	edit := waitExternalEdit(t, state, session, view)
	assertReceivingApp(t, state, launch, editorVSCode, edit.local, "")

	// Reopening an idle copy starts another read with a fresh choice.
	previous := customEditorChoice
	customEditorChoice = func() bool { return true }
	t.Cleanup(func() { customEditorChoice = previous })
	launch = stubEditorLaunch(state)
	executable := filepath.Join(t.TempDir(), "first"+customEditorExtension())
	state.chooseDefaultEditor(editorCustom)
	state.customEditorPath = executable
	doubleClickPanelFile(t, state, view, "notes.txt")
	if state.edits.opening.refresh != edit.id {
		t.Fatal("expected a pending refresh")
	}
	state.customEditorPath = filepath.Join(t.TempDir(), "second"+customEditorExtension())
	assertReceivingApp(t, state, launch, editorCustom, edit.local, executable)
}

func TestSFTPEditCopyKeepsEditorDuringDownload(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	launch := stubEditorLaunch(state)
	local := filepath.Join(t.TempDir(), "copy.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return local, nil }
	clickSFTPRow(t, state, view, "notes.txt")
	state.chooseDefaultEditor(editorZed)
	state.startSFTPEditCopy(view)
	state.chooseDefaultEditor(editorVSCode)
	assertReceivingApp(t, state, launch, editorZed, local, "")
}

func TestRemoteDoubleClickKeepsBuiltInOpenAndNavigation(t *testing.T) {
	t.Run("default double click", func(t *testing.T) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		w.activateEntry(1, rowIndexOnSide(t, w, 1, "notes.txt"), true)
		waitBuiltInEditor(t, state)
	})
	t.Run("explicit open", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		chooseRemoteEditor(state, editorVSCode)
		clickSFTPRow(t, state, session.files, "notes.txt")
		state.clickSFTP(hitSFTPOpenEntry)
		waitBuiltInEditor(t, state)
	})
	t.Run("workspace explicit open", func(t *testing.T) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		chooseRemoteEditor(state, editorVSCode)
		w.openEntry(1, rowIndexOnSide(t, w, 1, "notes.txt"))
		waitBuiltInEditor(t, state)
	})
	t.Run("panel directory", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		chooseRemoteEditor(state, editorVSCode)
		doubleClickPanelFile(t, state, session.files, "docs")
		waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	})
	t.Run("workspace directory", func(t *testing.T) {
		state, _, w, _, tab, _, _ := openSFTPWorkspaceFixture(t)
		chooseRemoteEditor(state, editorVSCode)
		w.activateEntry(1, rowIndexOnSide(t, w, 1, "docs"), true)
		waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && tab.folder().path == "/home/test/docs" })
	})
}

func TestRemoteDoubleClickSaveBack(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	launch := stubEditorLaunch(state)
	chooseRemoteEditor(state, editorVSCode)
	view := session.files
	doubleClickPanelFile(t, state, view, "notes.txt")
	edit := waitExternalEdit(t, state, session, view)
	assertReceivingApp(t, state, launch, editorVSCode, edit.local, "")
	if err := os.WriteFile(edit.local, []byte("saved back\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.sendExternalEdit(edit, []byte("saved back\n"))
	waitSFTP(t, state, session, func(*sftpView) bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return string(remote.files["/home/test/notes.txt"]) == "saved back\n"
	})
}

func TestDefaultEditorMigrationKeepsMottyDoubleClick(t *testing.T) {
	customPath := filepath.Join(t.TempDir(), "custom-editor"+customEditorExtension())
	for _, tc := range []struct {
		name   string
		saved  savedState
		editor ExternalEditor
		folder bool
	}{
		{"empty legacy default", savedState{}, editorMotty, false},
		{"vscode", savedState{DefaultEditor: "vscode"}, editorVSCode, true},
		{"zed", savedState{DefaultEditor: "zed"}, editorZed, true},
		{"custom", savedState{DefaultEditor: "custom", CustomEditorPath: customPath}, editorCustom, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			state.restoreDefaultEditor(tc.saved)
			state.restoreSFTPSettings(tc.saved)
			if state.defaultEditor != tc.editor {
				t.Fatalf("editor = %q, want %q", state.defaultEditor, tc.editor)
			}
			if tc.saved.CustomEditorPath != "" && state.customEditorPath != customPath {
				t.Fatalf("custom path = %q, want %q", state.customEditorPath, customPath)
			}
			label, _ := state.sftpEditorItem(session.files, &session.files.sftpFolder)
			if tc.folder && label == "" {
				t.Fatal("remote-folder action disappeared after upgrade")
			}
			if !tc.folder && label != "" {
				t.Fatalf("remote-folder action = %q, want hidden", label)
			}
			doubleClickPanelFile(t, state, session.files, "notes.txt")
			waitBuiltInEditor(t, state)
		})
	}
}

func TestCancelCustomEditorSelectionRollsBack(t *testing.T) {
	previousChoice := customEditorChoice
	customEditorChoice = func() bool { return true }
	t.Cleanup(func() { customEditorChoice = previousChoice })

	state, _, _, _ := openTestSFTP(t)
	state.restoreDefaultEditor(savedState{DefaultEditor: "vscode"})
	state.customEditorPath = ""
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		return nil, app.ErrCanceled
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.Tools.FilesEditor)
	clickPageLabel(t, state, gfx.RoleOption, state.messages.Tools.FilesEditorCustom)
	if state.defaultEditor != editorVSCode || state.customEditorPath != "" || state.defaultEditorOpensFiles {
		t.Fatalf("canceled custom editor left editor=%q path=%q opens=%v", state.defaultEditor, state.customEditorPath, state.defaultEditorOpensFiles)
	}
}

func TestMigratedDefaultEditorSettingsHint(t *testing.T) {
	state, window := openSettingsNavSession(t, 3000)
	state.restoreDefaultEditor(savedState{DefaultEditor: "vscode"})
	state.selectSettingsCategory(settingsFiles)
	check := func(want, hidden string) {
		t.Helper()
		if err := window.Frame(); err != nil {
			t.Fatal(err)
		}
		// A wrapped paragraph may break at spaces or between characters.
		compact := func(s string) string { return strings.Join(strings.Fields(s), "") }
		page := compact(strings.Join(window.Texts(), ""))
		if !strings.Contains(page, compact(want)) || strings.Contains(page, compact(hidden)) {
			t.Fatalf("expected %q, without %q in %v", want, hidden, window.Texts())
		}
	}
	m := state.messages.Tools
	check(m.FilesEditorReselect, m.FilesEditorDescription)
	clickPageLabel(t, state, gfx.RoleCombobox, m.FilesEditor)
	clickPageLabel(t, state, gfx.RoleOption, m.FilesEditorVSCode)
	check(m.FilesEditorDescription, m.FilesEditorReselect)
}

func TestMigratedDefaultEditorReselectEnablesExternalDoubleClick(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	launch := stubEditorLaunch(state)
	state.restoreDefaultEditor(savedState{DefaultEditor: "vscode"})
	if state.defaultEditor != editorVSCode || state.defaultEditorOpensFiles || state.remoteDoubleClickOpensExternally() {
		t.Fatalf("migrated vscode = %q opens=%v external=%v", state.defaultEditor, state.defaultEditorOpensFiles, state.remoteDoubleClickOpensExternally())
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.Tools.FilesEditor)
	clickPageLabel(t, state, gfx.RoleOption, state.messages.Tools.FilesEditorVSCode)
	if state.defaultEditor != editorVSCode || !state.defaultEditorOpensFiles {
		t.Fatalf("reselecting vscode left editor=%q opens=%v", state.defaultEditor, state.defaultEditorOpensFiles)
	}
	state.closeSettingsTab()
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) > 0 })
	doubleClickPanelFile(t, state, session.files, "notes.txt")
	edit := waitExternalEdit(t, state, session, session.files)
	assertReceivingApp(t, state, launch, editorVSCode, edit.local, "")
}

func TestDefaultEditorChoiceAfterMigrationOpensExternally(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	launch := stubEditorLaunch(state)
	state.restoreDefaultEditor(savedState{DefaultEditor: "vscode"})
	if state.remoteDoubleClickOpensExternally() {
		t.Fatal("upgrade started opening files externally")
	}
	state.chooseDefaultEditor(editorVSCode)
	doubleClickPanelFile(t, state, session.files, "notes.txt")
	edit := waitExternalEdit(t, state, session, session.files)
	assertReceivingApp(t, state, launch, editorVSCode, edit.local, "")
}

func editorTestName(editor ExternalEditor) string {
	if editor == editorNone {
		return "system"
	}
	return string(editor)
}

func TestWebRemoteDoubleClickStaysInMotty(t *testing.T) {
	previous := browserPlatform
	browserPlatform = func() bool { return true }
	t.Cleanup(func() { browserPlatform = previous })

	state, session, _, _ := openTestSFTP(t)
	launch := stubEditorLaunch(state)
	state.chooseDefaultEditor(editorVSCode)
	doubleClickPanelFile(t, state, session.files, "notes.txt")
	waitBuiltInEditor(t, state)
	paths, schemes, _, customs := launch.snapshot()
	if len(paths)+len(schemes)+len(customs) != 0 {
		t.Fatalf("web double-click launched paths=%v schemes=%v customs=%v", paths, schemes, customs)
	}

	state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
	launch = stubEditorLaunch(state)
	state.chooseDefaultEditor(editorNone)
	w.activateEntry(1, rowIndexOnSide(t, w, 1, "notes.txt"), true)
	waitBuiltInEditor(t, state)
	paths, schemes, _, customs = launch.snapshot()
	if len(paths)+len(schemes)+len(customs) != 0 {
		t.Fatalf("web workspace double-click launched paths=%v schemes=%v customs=%v", paths, schemes, customs)
	}
}

func TestWebSettingsHideDesktopEditors(t *testing.T) {
	previous := browserPlatform
	browserPlatform = func() bool { return true }
	t.Cleanup(func() { browserPlatform = previous })

	state := newTestState(t, Options{})
	state.refreshEditors()
	if len(state.editorMenu.choices) != 1 || state.editorMenu.choices[0] != editorMotty {
		t.Fatalf("web editor choices = %v, want only Motty", state.editorMenu.choices)
	}
	var labels []string
	state.eachSettingsEntry(func(entry settingsEntry) { labels = append(labels, entry.label) })
	joined := strings.Join(labels, "\n")
	for _, hidden := range []string{state.messages.Tools.FilesEditor, state.messages.Tools.FilesEditorVSCode, state.messages.Tools.FilesEditorZed, state.messages.Tools.FilesEditorNone, state.messages.Tools.FilesCustomEditor} {
		if strings.Contains(joined, hidden) {
			t.Fatalf("web settings search still lists %q", hidden)
		}
	}
	for _, row := range publicPreferences(state, &state.pristine, false, state.ai.settings) {
		if row.id == "default_editor" || row.id == "sftp_remote_double_click_external" {
			t.Fatalf("web preferences still expose %s", row.id)
		}
	}
}

func TestVSCodeAndZedFolderActionsRemain(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	for _, editor := range []ExternalEditor{editorVSCode, editorZed} {
		state.chooseDefaultEditor(editor)
		label, disabled := state.sftpEditorItem(session.files, &session.files.sftpFolder)
		if label == "" || disabled {
			t.Fatalf("%s folder action = %q disabled=%v", editor, label, disabled)
		}
	}
	state.chooseDefaultEditor(editorMotty)
	if label, _ := state.sftpEditorItem(session.files, &session.files.sftpFolder); label != "" {
		t.Fatalf("Motty still shows folder action %q", label)
	}
}

func TestMigrateDefaultEditor(t *testing.T) {
	editor, opens := migrateDefaultEditor(savedState{})
	if editor != editorMotty || !opens {
		t.Fatalf("legacy empty = %q opens=%v", editor, opens)
	}
	editor, opens = migrateDefaultEditor(savedState{DefaultEditor: "vscode"})
	if editor != editorVSCode || opens {
		t.Fatalf("legacy vscode = %q opens=%v", editor, opens)
	}
	editor, opens = migrateDefaultEditor(savedState{DefaultEditor: "system", DefaultEditorOpensFiles: true})
	if editor != editorNone || !opens {
		t.Fatalf("system = %q opens=%v", editor, opens)
	}
	editor, opens = migrateDefaultEditor(savedState{DefaultEditor: "motty", DefaultEditorOpensFiles: true})
	if editor != editorMotty || !opens {
		t.Fatalf("motty = %q opens=%v", editor, opens)
	}
}
