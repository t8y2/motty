package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sshconn"

	"motty/internal/i18n"
)

// TestSettingsManageListsTheRecordsAndComesBack opens each list from its row,
// opens a row's dialog from the list and closes it: the list shows again, and
// Done leaves the page as it was.
func TestSettingsManageListsTheRecordsAndComesBack(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.proxyProfiles = append(state.proxyProfiles, proxyProfile{ID: "p1", Name: "office", Kind: sshconn.ProxyHTTPConnect, Address: "127.0.0.1:8080"})
	state.shellProfiles = append(state.shellProfiles, shellProfile{ID: "s1", Name: "base", Source: shellProfileInline, Script: "alias a=1", confirmed: true})
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	size := gfx.Size{Width: 1280, Height: 6000}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	canvas := paint()
	if _, ok := hitByID(canvas, hitProxyProfileEditList.At(0)); ok {
		t.Fatal("the page lists the profiles itself")
	}
	for _, step := range []struct {
		manage gfx.ID
		row    gfx.ID
	}{
		{hitSettingsProxyProfilesManage, hitProxyProfileEditList.At(0)},
		{hitSettingsShellProfilesManage, hitShellProfileEditList.At(0)},
		{hitSettingsHostTagsManage, hitHostTagRenameList.At(0)},
	} {
		if _, ok := hitByID(canvas, step.manage); !ok {
			t.Fatalf("the page has no Manage for %v", step.manage)
		}
		state.Click(step.manage)
		canvas = paint()
		if state.modal != modalSettingsManage {
			t.Fatalf("Manage opened modal %v", state.modal)
		}
		if _, ok := hitByID(canvas, step.row); !ok {
			t.Fatalf("the list has no %v", step.row)
		}
		state.Click(step.row)
		paint()
		if state.modal == modalSettingsManage {
			t.Fatalf("%v opened nothing over the list", step.row)
		}
		state.closeModal()
		paint()
		if state.modal != modalSettingsManage {
			t.Fatalf("closing the row's dialog left modal %v, want the list", state.modal)
		}
		state.Click(hitSettingsManageDone)
		paint()
		if state.modal != modalNone {
			t.Fatalf("Done left modal %v", state.modal)
		}
		canvas = paint()
	}
}

// TestSettingsConnectionAndFilesAreInSections holds rows of Connection and
// Files to the section of the redesign they belong to.
func TestSettingsConnectionAndFilesAreInSections(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	m, tools := state.messages, state.messages.Tools
	check := func(category settingsCategory, sections map[string][]string) {
		t.Helper()
		var titles, rows []string
		for title, of := range sections {
			titles = append(titles, title)
			rows = append(rows, of...)
		}
		state.selectSettingsCategory(category)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 8000})
		at := map[string]float32{}
		for _, text := range canvas.Texts() {
			if _, ok := at[text.Value]; !ok {
				at[text.Value] = text.Bounds.Y
			}
		}
		for title, of := range sections {
			for _, row := range of {
				y, ok := at[row]
				if !ok {
					t.Errorf("%q is not painted", row)
					continue
				}
				best, bestY := "", float32(-1)
				for _, other := range titles {
					if ty, ok := at[other]; ok && ty < y && ty > bestY {
						best, bestY = other, ty
					}
				}
				if best != title {
					t.Errorf("%q is under %q, want %q", row, best, title)
				}
			}
		}
	}
	check(settingsConnection, map[string][]string{
		m.SettingsSecHostDefaults: {m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHPort},
		m.SettingsSecReliability:  {m.SettingsConnectionTimeout, m.SettingsConnectionReconnect, m.SettingsSSHDebugLog},
		m.SettingsSecLifecycle:    {m.SettingsCloseOnEnd, m.SettingsRestore, m.SettingsMonitorAutoOpen},
		m.SettingsSecProxy:        {m.SettingsNetworkProxy, tools.ProxyRow, m.ProxyProfiles.Group},
		m.SettingsSecSSH:          {m.SettingsSSHAgent, m.SettingsSSHBrowser, m.SSHSync.ToggleRow, m.SettingsShellIntegration, m.ShellProfiles.Group},
	})
	check(settingsFiles, map[string][]string{
		m.SettingsSecSFTPPanel: {tools.FilesPanelAutoOpen, tools.FilesFollow},
		m.SettingsSecDualPane:  {tools.FilesDirectoryTree, tools.FilesPinnedTab},
		m.SettingsSecFileList:  {tools.FilesPathStyle, tools.FilesColumns, tools.FilesDefaultSort, tools.FilesPreviewLimit},
		m.SettingsSecEditor:    {tools.FilesEditor},
		m.SettingsSecTransfer:  {tools.FilesTransferAutoOpen, tools.FilesParallel, tools.FilesKeepTimes},
		m.SettingsSecDownload:  {tools.FilesDownloadDirectory, tools.FilesSZOverwrite},
	})
}

// TestSettingsManageScrollsALongList opens the profiles' list with more of
// them than the dialog holds and turns the wheel over it: the add row at its
// foot comes into view.
func TestSettingsManageScrollsALongList(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	for index := range 12 {
		state.proxyProfiles = append(state.proxyProfiles, proxyProfile{ID: fmt.Sprintf("p%d", index), Name: fmt.Sprintf("proxy-%02d", index), Kind: sshconn.ProxyHTTPConnect, Address: "127.0.0.1:8080"})
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1280, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	// The row sits low on the page: bring it into view, then press Manage.
	for range 20 {
		if manage, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsProxyProfilesManage); ok && !manage.Offscreen {
			if err := view.Driver().Click(manage.Bounds.X+manage.Bounds.Width/2, manage.Bounds.Y+manage.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			break
		}
		if err := view.Driver().Scroll(gfx.ScrollEvent{X: 900, Y: 500, DeltaY: 300, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalSettingsManage {
		t.Fatalf("Manage opened modal %v", state.modal)
	}
	visible := func() bool {
		add, ok := hitByIDSnapshot(view.Snapshot().Hits, hitProxyProfileAdd)
		box := state.settingsManage.bounds
		return ok && !add.Offscreen && add.Bounds.Y >= box.Y && add.Bounds.Y+add.Bounds.Height <= box.Y+box.Height+0.5
	}
	if visible() {
		t.Fatal("the add row is in view at once; the test wants a list that scrolls")
	}
	box := state.settingsManage.bounds
	for range 20 {
		if err := view.Driver().Scroll(gfx.ScrollEvent{X: box.X + box.Width/2, Y: box.Y + box.Height/2, DeltaY: 400, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
		if visible() {
			break
		}
	}
	if !visible() {
		t.Fatal("the wheel did not bring the add row into view")
	}
	// A row's dialog over the list brings it back where it was left.
	clickSnapshotHit(t, view, hitProxyProfileEditList.At(11))
	if state.modal != modalProxyProfile {
		t.Fatalf("Edit opened modal %v", state.modal)
	}
	// The list keeps its place however long the dialog stays up.
	for range 10 {
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Settle(10*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Driver().Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalSettingsManage || !visible() {
		t.Fatalf("after Escape the list is back at modal %v, add row in view %v", state.modal, visible())
	}
}

func TestSettingsManageButtonsSayWhatTheyManage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 6000})
	names := map[string]bool{}
	for _, id := range []gfx.ID{hitSettingsProxyProfilesManage, hitSettingsShellProfilesManage, hitSettingsHostTagsManage} {
		hit, ok := hitByID(&canvas, id)
		if !ok {
			t.Fatalf("no %v button", id)
		}
		if hit.Label == state.messages.SettingsManage || names[hit.Label] {
			t.Fatalf("%v is named %q", id, hit.Label)
		}
		names[hit.Label] = true
		// The button itself still reads Manage.
		for _, text := range canvas.Texts() {
			if text.Value == hit.Label {
				t.Fatalf("the button shows its accessible name %q", hit.Label)
			}
		}
	}
}

// clickSnapshotHit presses the middle of a hit the view shows, then lets the
// view settle.
func clickSnapshotHit(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
	if !ok || hit.Offscreen {
		t.Fatalf("%v is not in view", id)
	}
	if err := view.Driver().Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
}
