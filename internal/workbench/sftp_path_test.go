package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func TestSFTPPathSettingPreservesBreadcrumbsByDefaultAndSavesTheChoice(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	paint := func() *gfx.Canvas {
		canvas := &gfx.Canvas{}
		state.Paint(canvas, gfx.Size{Width: 1400, Height: 900})
		return canvas
	}
	if _, ok := hitByID(paint(), contextID(hitSFTPPath)); ok || state.EditorFor(hitSFTPPath) != nil {
		t.Fatal("path input is enabled by default")
	}
	if _, ok := hitByID(paint(), contextID(hitSFTPBreadcrumbList.At(1))); !ok {
		t.Fatal("default breadcrumbs are missing")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	if !state.settings.advOpen[settingsAdvFiles] {
		state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvFiles)))
	}
	// The path bar setting is in the shared settings group, below the initial viewport.
	state.settings.jump = state.messages.Tools.FilesPathStyle
	paint()
	for _, input := range []bool{false, true} {
		hit, ok := settingsChoiceIn(paint(), state.settingsPathLabel(input))
		if !ok || hit.Role != gfx.RoleRadio || hit.Selected != !input {
			t.Fatalf("path style option %q = %+v, present = %v", state.settingsPathLabel(input), hit, ok)
		}
	}
	clickSettingsChoice(t, state, state.settingsPathLabel(true))
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || !saved.SFTPPathInput {
		t.Fatalf("saved path input = %v, error = %v", saved.SFTPPathInput, err)
	}
	restarted := newTestState(t, state.options)
	if !restarted.sftpPathInput {
		t.Fatal("path input choice was not restored")
	}
	state.ActivatePane(session.ID)
	// The panel was opened before the settings detour; coming back must not
	// need a second click that would now toggle it shut.
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path != "" })
	canvas := paint()
	if hit, ok := hitByID(canvas, contextID(hitSFTPPath)); !ok || hit.Role != gfx.RoleTextField || hit.Value != session.files.path {
		t.Fatalf("path input hit = %+v, present = %v", hit, ok)
	}
	if _, ok := hitByID(canvas, contextID(hitSFTPBreadcrumbList.At(1))); ok {
		t.Fatal("input mode still paints breadcrumbs")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	if !state.settings.advOpen[settingsAdvFiles] {
		state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvFiles)))
	}
	state.settings.jump = state.messages.Tools.FilesPathStyle
	paint()
	clickSettingsChoice(t, state, state.settingsPathLabel(false))
	saved, _, err = loadState(state.options.StatePath)
	if err != nil || saved.SFTPPathInput {
		t.Fatalf("disabled path input = %v, error = %v", saved.SFTPPathInput, err)
	}
}

func TestSFTPPathEnterNavigatesRelativeAndAbsoluteRemoteDirectories(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.sftpPathInput = true
	for _, step := range []struct{ input, want string }{
		{"docs", "/home/test/docs"},
		{"..", "/home/test"},
		{"/home/test/docs/../docs", "/home/test/docs"},
		{"/home/test", "/home/test"},
	} {
		editor := state.EditorFor(contextID(hitSFTPPath))
		if editor == nil {
			t.Fatal("mounted path input has no editor")
		}
		*editor = *text.NewEditor(step.input)
		result := windowKeyRoutes(state, gfx.KeyEvent{Target: contextID(hitSFTPPath), Key: gfx.KeyEnter})
		if !result.Handled {
			t.Fatal("Enter was not handled")
		}
		waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == step.want })
		if got := state.EditorFor(hitSFTPPath).String(); got != step.want {
			t.Fatalf("input after navigating %q = %q, want %q", step.input, got, step.want)
		}
	}
}

func TestSFTPPathKeepsDraftAcrossRefreshAndSeparatesLocalAndRemote(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.sftpPathInput = true
	view := session.files
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("unfinished draft")
	state.showSFTPListing(view, view.path, nil)
	if got := state.EditorFor(hitSFTPPath).String(); got != "unfinished draft" {
		t.Fatalf("refresh overwrote draft with %q", got)
	}
	openLocalPane(t, state, session, localFixture(t))
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("local draft")
	state.Click(hitSFTPPaneToggle)
	if got := state.EditorFor(hitSFTPPath).String(); got != "unfinished draft" {
		t.Fatalf("remote draft = %q", got)
	}
	state.Click(hitSFTPPaneToggle)
	if got := state.EditorFor(hitSFTPPath).String(); got != "local draft" {
		t.Fatalf("local draft = %q", got)
	}
}

func TestSFTPPathLocalNavigationAndErrorsLeaveTheCurrentFolderIntact(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.sftpPathInput = true
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	for _, step := range []struct{ input, want string }{
		{"photos", filepath.Join(dir, "photos")},
		{dir, dir},
	} {
		*state.EditorFor(hitSFTPPath) = *text.NewEditor(step.input)
		windowKeyRoutes(state, gfx.KeyEvent{Target: contextID(hitSFTPPath), Key: gfx.KeyEnter})
		if view.lfolder.path != step.want || state.EditorFor(hitSFTPPath).String() != step.want {
			t.Fatalf("local path = %q after %q, want %q", view.lfolder.path, step.input, step.want)
		}
	}
	for _, invalid := range []string{"missing-folder", "report.txt", ""} {
		*state.EditorFor(hitSFTPPath) = *text.NewEditor(invalid)
		windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
		if view.lfolder.path != dir || view.errorText != "" || state.EditorFor(hitSFTPPath).String() != invalid || len(state.fileNotices.items) == 0 {
			t.Fatalf("invalid %q: path = %q, error = %q", invalid, view.lfolder.path, view.errorText)
		}
	}
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEscape})
	if state.EditorFor(hitSFTPPath).String() != dir || session.files == nil {
		t.Fatal("Escape did not reset the path while keeping the panel open")
	}
}

func TestSFTPPathStyleSelectorSupportsKeyboardAndSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	if !state.settings.advOpen[settingsAdvFiles] {
		state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvFiles)))
	}
	row := state.messages.Tools.FilesPathStyle
	from := settingsChoiceHitInRow(t, state, row, state.settingsPathLabel(false))
	to := settingsChoiceHitInRow(t, state, row, state.settingsPathLabel(true))
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: from.ID, Key: gfx.KeyRight})
	if !result.Handled || result.Focus != to.ID || result.Activate != to.ID {
		t.Fatalf("right arrow = %+v", result)
	}
	var rove gfx.Canvas
	rove.BeginEventPass(result.Activate, gfx.ClickInfo{})
	state.Paint(&rove, gfx.Size{Width: 1400, Height: 3400})
	rove.EndEventPass()
	if !state.sftpPathInput {
		t.Fatal("the right arrow did not select the input field")
	}
	clickSettingsChoice(t, state, state.settingsPathLabel(true)) // selecting the same option must not toggle it off
	if !state.sftpPathInput {
		t.Fatal("selecting Input field twice changed the style")
	}
	result = windowKeyRoutes(state, gfx.KeyEvent{Target: to.ID, Key: gfx.KeyLeft})
	if !result.Handled || result.Activate != from.ID {
		t.Fatalf("left arrow = %+v", result)
	}
	rove.Reset()
	rove.BeginEventPass(result.Activate, gfx.ClickInfo{})
	state.Paint(&rove, gfx.Size{Width: 1400, Height: 3400})
	rove.EndEventPass()
	if state.sftpPathInput {
		t.Fatal("left arrow did not select breadcrumbs")
	}
	state.setLanguage(i18n.Chinese)
	searchSettings(t, state, "输入框")
	if state.settings.count == 0 || state.settings.results[0].category != settingsFiles {
		t.Fatal("path style is not searchable")
	}
}

type pathErrorRemote struct {
	*workbenchSFTPRemote
	err error
}

func (remote pathErrorRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	if directory == "/home/test/missing" {
		return nil, remote.err
	}
	return remote.workbenchSFTPRemote.ReadDir(directory)
}

func TestSFTPPathRemoteFailureUsesAGlobalToastWithTheRequestedPath(t *testing.T) {
	for _, cause := range []error{os.ErrNotExist, &sftp.StatusError{Code: uint32(sftp.ErrSSHFxNoSuchFile)}, os.ErrPermission} {
		t.Run(cause.Error(), func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			state.setLanguage(i18n.Chinese)
			state.sftpPathInput = true
			view := session.files
			view.worker.Close()
			<-view.worker.Done()
			view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return pathErrorRemote{remote, cause}, nil }, nil)
			// A manual request must be checked even when this directory was cached.
			view.remember("/home/test/missing", nil)
			for attempt := 0; attempt < 2; attempt++ {
				*state.EditorFor(hitSFTPPath) = *text.NewEditor("missing")
				windowKeyRoutes(state, gfx.KeyEvent{Target: contextID(hitSFTPPath), Key: gfx.KeyEnter})
				waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
			}
			if view.path != "/home/test" || view.errorText != "" || state.EditorFor(hitSFTPPath).String() != "missing" || view.pathRequest != "" {
				t.Fatalf("failed path changed the view: path=%q error=%q request=%q", view.path, view.errorText, view.pathRequest)
			}
			if len(state.fileNotices.items) != 1 {
				t.Fatalf("duplicate error toasts = %d", len(state.fileNotices.items))
			}
			notice := state.fileNotices.items[0]
			if !strings.Contains(notice.detail, "/home/test/missing") || notice.kind != components.ToastError {
				t.Fatalf("toast = %+v", notice)
			}
			if cause != os.ErrPermission && notice.detail != "路径不存在：/home/test/missing" {
				t.Fatalf("missing path message = %q", notice.detail)
			}
			if cause == os.ErrPermission && !strings.Contains(notice.detail, cause.Error()) {
				t.Fatalf("failure reason missing from %q", notice.detail)
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
			if hit, ok := hitByID(&canvas, notice.id); !ok || hit.Bounds.Y > 250 {
				t.Fatalf("global toast close button = %+v, present = %v", hit, ok)
			}
			state.Click(notice.id)
			if len(state.fileNotices.items) != 0 || state.fileNotices.queue.Len() != 0 {
				t.Fatal("global toast did not dismiss")
			}
		})
	}
}

func TestSFTPPathMissingLocalDirectoryShowsItsPathInTheGlobalToast(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.setLanguage(i18n.Chinese)
	state.sftpPathInput = true
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("不存在的目录")
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
	want := fmt.Sprintf(state.messages.Tools.FilesPathNotFoundFmt, filepath.Join(dir, "不存在的目录"))
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].detail != want || view.errorText != "" || view.lfolder.path != dir {
		t.Fatalf("local path failure: notices=%+v, path=%q, inline error=%q", state.fileNotices.items, view.lfolder.path, view.errorText)
	}
}

func TestSFTPPathDoesNotNavigateOnRepeatsModifiersOrIMEConfirmation(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	state.sftpPathInput = true
	view := session.files
	editor := state.EditorFor(hitSFTPPath)
	*editor = *text.NewEditor("docs")
	before := remote.readCount("/home/test/docs")
	for _, event := range []gfx.KeyEvent{
		{Target: hitSFTPPath, Key: gfx.KeyEnter, Repeat: true},
		{Target: hitSFTPPath, Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift},
	} {
		windowKeyRoutes(state, event)
	}
	editor.SetMarkedText("目录", text.Range{Start: 0, End: 2})
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
	if view.busy || view.path != "/home/test" || remote.readCount("/home/test/docs") != before {
		t.Fatal("an uncommitted input started navigation")
	}
}

func TestSFTPPathShortcutOpensTemporaryEditorWithoutChangingPreference(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	shortcut := state.shortcuts.chords.Chord(shortcutFilesPath)
	result := state.Shortcut(gfx.KeyEvent{
		Target: contextID(hitSFTPEntryList.At(0)), Modifiers: shortcut.Modifiers, Text: string(shortcut.Char),
	})
	if !result.Handled || result.Focus != contextID(hitSFTPPath) || !result.FocusVisible || !view.sftpFolder.pathEditing {
		t.Fatalf("path shortcut result=%+v editing=%v", result, view.sftpFolder.pathEditing)
	}
	if state.sftpPathInput {
		t.Fatal("temporary path editing changed the saved path-bar preference")
	}
	var canvas gfx.Canvas
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, result.Focus, result.FocusVisible)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, contextID(hitSFTPPath)); !ok || hit.Role != gfx.RoleTextField || hit.Value != view.path {
		t.Fatalf("temporary path field=%+v, present=%v", hit, ok)
	}

	*state.EditorFor(hitSFTPPath) = *text.NewEditor("remote draft")
	openLocalPane(t, state, session, localFixture(t))
	result = state.Shortcut(gfx.KeyEvent{Target: contextID(hitSFTPEntryList.At(0)), Modifiers: shortcut.Modifiers, Text: string(shortcut.Char)})
	if !result.Handled || !view.lfolder.pathEditing || state.EditorFor(hitSFTPPath).String() != view.lfolder.path {
		t.Fatalf("local temporary editor result=%+v value=%q", result, state.EditorFor(hitSFTPPath).String())
	}
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("local draft")
	state.Click(hitSFTPPaneToggle)
	if !view.sftpFolder.pathEditing || state.EditorFor(hitSFTPPath).String() != "remote draft" {
		t.Fatalf("remote temporary draft=%q editing=%v", state.EditorFor(hitSFTPPath).String(), view.sftpFolder.pathEditing)
	}
	state.tooltip.Dismiss()
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEscape})
	if view.sftpFolder.pathEditing || state.EditorFor(hitSFTPPath) != nil || view.sftpFolder.pathInput().String() != view.path {
		t.Fatalf("Escape left editing=%v value=%q", view.sftpFolder.pathEditing, view.sftpFolder.pathInput().String())
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.SFTPPathInput {
		t.Fatalf("saved path preference=%v, error=%v", saved.SFTPPathInput, err)
	}
}

func TestSFTPPathBreadcrumbBackgroundStartsTemporaryEditing(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := hitByID(&canvas, contextID(hitSFTPPathEdit))
	if !ok || hit.Role != gfx.RoleButton || hit.Label != state.messages.Tools.FilesPathLabel {
		t.Fatalf("breadcrumb edit hit=%+v, present=%v", hit, ok)
	}
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: contextID(hitSFTPPathEdit),
	})
	if !result.Handled || result.Focus != contextID(hitSFTPPath) || !session.files.sftpFolder.pathEditing {
		t.Fatalf("breadcrumb pointer result=%+v editing=%v", result, session.files.sftpFolder.pathEditing)
	}
}

func TestSFTPPathEditingDoesNotStartWhileRemoteBusy(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	view.busy = true
	result := state.startSFTPPathEditing(view)
	if result.Handled || view.sftpFolder.pathEditing {
		t.Fatalf("busy remote path editing result=%+v editing=%v", result, view.sftpFolder.pathEditing)
	}
}

func TestSFTPPathBreadcrumbClickDoesNotStartWhileRemoteBusy(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.sftpPathInput = false
	view := session.files
	view.busy = true
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, contextID(hitSFTPPathEdit)); !ok {
		t.Fatal("busy remote panel did not paint the breadcrumb edit target")
	}
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
		Target: contextID(hitSFTPPathEdit),
	})
	if result.Handled || view.sftpFolder.pathEditing {
		t.Fatalf("busy breadcrumb pointer result=%+v editing=%v", result, view.sftpFolder.pathEditing)
	}
}

func TestSFTPPathTemporaryEditorExitsOnSuccessAndKeepsFailedDraft(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	state.startSFTPPathEditing(view)
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("docs")
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	if view.sftpFolder.pathEditing || state.EditorFor(hitSFTPPath) != nil {
		t.Fatal("successful remote navigation kept temporary editing open")
	}

	view.worker.Close()
	<-view.worker.Done()
	view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return pathErrorRemote{remote, os.ErrNotExist}, nil }, nil)
	state.startSFTPPathEditing(view)
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("/home/test/missing")
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	if !view.sftpFolder.pathEditing || state.EditorFor(hitSFTPPath).String() != "/home/test/missing" || view.path != "/home/test/docs" {
		t.Fatalf("failed remote path editing=%v draft=%q path=%q", view.sftpFolder.pathEditing, state.EditorFor(hitSFTPPath).String(), view.path)
	}

	dir := localFixture(t)
	openLocalPane(t, state, session, dir)
	state.startSFTPPathEditing(view)
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("photos")
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
	if view.lfolder.pathEditing || view.lfolder.path != filepath.Join(dir, "photos") {
		t.Fatalf("successful local path editing=%v path=%q", view.lfolder.pathEditing, view.lfolder.path)
	}
	state.startSFTPPathEditing(view)
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("missing")
	windowKeyRoutes(state, gfx.KeyEvent{Target: hitSFTPPath, Key: gfx.KeyEnter})
	if !view.lfolder.pathEditing || state.EditorFor(hitSFTPPath).String() != "missing" || view.lfolder.path != filepath.Join(dir, "photos") {
		t.Fatalf("failed local path editing=%v draft=%q path=%q", view.lfolder.pathEditing, state.EditorFor(hitSFTPPath).String(), view.lfolder.path)
	}
}

func TestSFTPPathTemporaryEditorSurvivesAnUnrelatedRefresh(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	state.startSFTPPathEditing(view)
	*state.EditorFor(hitSFTPPath) = *text.NewEditor("unfinished draft")
	before := remote.readCount(view.path)
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && remote.readCount(view.path) > before })
	if !view.sftpFolder.pathEditing || state.EditorFor(hitSFTPPath) == nil || state.EditorFor(hitSFTPPath).String() != "unfinished draft" {
		t.Fatalf("refresh closed temporary path editing=%v editor=%v", view.sftpFolder.pathEditing, state.EditorFor(hitSFTPPath))
	}
}
