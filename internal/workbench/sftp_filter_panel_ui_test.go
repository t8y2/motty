package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/sftpclient"
)

func panelTestEntries() []sftpclient.Entry {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	return []sftpclient.Entry{
		{Name: "报告.docx", Size: 2 << 20, Mode: 0o644, ModTime: now},
		{Name: "报告-small.docx", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "报告.log", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "报告.png", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "报告.tar.gz", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "报告.txt", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "其他.pdf", Size: 2 << 20, Mode: 0o644, ModTime: now},
	}
}

func setPanelTestFilter(state *State, view *sftpView, folder *sftpFolder, query string) {
	folder.setFilter(query)
	state.applySFTPFilter(view, folder, false)
}

func sizePresetIndex(op sftpSizeOp, bytes int64) int {
	for index, preset := range sftpFilterSizePresets {
		if preset.op == op && preset.bytes == bytes {
			return index
		}
	}
	return -1
}

func setExtDraft(folder *sftpFolder, draft string) {
	editor := text.NewEditor(draft)
	editor.Restrict(sftpFilterRune, sftpFilterMaxRunes)
	folder.filterExtEditor = *editor
}

func TestSFTPFilterPanelActionsRewriteQueryAndRows(t *testing.T) {
	state, view, folder := newFilterTestState(t, panelTestEntries(), true)
	setPanelTestFilter(state, view, folder, "报告 type:document")
	if len(folder.rows) != 4 {
		t.Fatalf("initial rows = %v", sftpRowLabels(folder.rows))
	}
	state.toggleSFTPFilterPanel(view, folder)
	if !folder.filterPanelOpen || folder.filterQuery.types&sftpCategoryDocument.bit() == 0 || folder.filterErr != nil {
		t.Fatalf("panel did not open on parsed query: open=%v q=%+v err=%v", folder.filterPanelOpen, folder.filterQuery, folder.filterErr)
	}
	ge1MB := hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeGE, 1<<20))
	if !state.clickSFTPFilter(view, ge1MB) {
		toggled := folder.filterQuery.toggleSizePreset(sftpSizeGE, 1<<20)
		rendered, fits := fitSFTPFilterQuery(toggled)
		t.Fatalf("size preset click not handled: toggled=%q fits=%v notice=%q", rendered, fits, folder.filterNotice)
	}
	if got := folder.filterInputEditor().String(); got != "报告 type:document size:>=1MB" || folder.filterNotice != "" {
		t.Fatalf("after size preset editor=%q notice=%q", got, folder.filterNotice)
	}
	if got := sftpRowLabels(folder.rows); len(got) != 1 || got[0] != "报告.docx" {
		t.Fatalf("rows after size preset = %v", got)
	}
	if !folder.filterQuery.sizePresetActive(sftpSizeGE, 1<<20) || !folder.filterPanelOpen {
		t.Fatal("size preset not active or panel closed")
	}
	state.clickSFTPFilter(view, ge1MB)
	if got := folder.filterInputEditor().String(); got != "报告 type:document" || len(folder.rows) != 4 {
		t.Fatalf("second click did not clear preset: editor=%q rows=%v", got, sftpRowLabels(folder.rows))
	}

	kindIndex := 0
	for i, bit := range sftpFilterKindPresets {
		if bit == sftpKindFile {
			kindIndex = i
		}
	}
	state.clickSFTPFilter(view, hitSFTPFilterKind.At(kindIndex))
	if got := folder.filterInputEditor().String(); !strings.Contains(got, "kind:file") || folder.filterQuery.kinds&sftpKindFile == 0 {
		t.Fatalf("kind toggle editor=%q", got)
	}
	typeIndex := 0
	for i, category := range sftpFilterTypePresets {
		if category == sftpCategoryDocument {
			typeIndex = i
		}
	}
	state.clickSFTPFilter(view, hitSFTPFilterType.At(typeIndex))
	if folder.filterQuery.types&sftpCategoryDocument.bit() != 0 {
		t.Fatalf("second type click did not clear: %q", folder.filterInputEditor().String())
	}
}

func TestSFTPFilterPanelTooLongAndReset(t *testing.T) {
	state, view, folder := newFilterTestState(t, panelTestEntries(), true)
	longName := strings.Repeat("报", 250)
	setPanelTestFilter(state, view, folder, longName)
	originalRows := len(folder.rows)
	state.toggleSFTPFilterPanel(view, folder)
	state.clickSFTPFilter(view, hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeGE, 1<<20)))
	if got := folder.filterInputEditor().String(); got != longName {
		t.Fatalf("overlong preset changed editor: %q", got)
	}
	if folder.filterNotice != state.messages.Tools.FilesFilterTooLong || len(folder.rows) != originalRows {
		t.Fatalf("overlong notice=%q rows=%d want notice len=%d original rows %d", folder.filterNotice, len(folder.rows), len(state.messages.Tools.FilesFilterTooLong), originalRows)
	}
	setPanelTestFilter(state, view, folder, "报告")
	if folder.filterNotice != "" {
		t.Fatalf("manual valid edit left notice %q", folder.filterNotice)
	}
	state.clickSFTPFilter(view, hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeGE, 1<<20)))
	if got := folder.filterInputEditor().String(); got != "报告 size:>=1MB" || folder.filterNotice != "" {
		t.Fatalf("after shortening editor=%q notice=%q", got, folder.filterNotice)
	}

	setPanelTestFilter(state, view, folder, "报告 size:>")
	if len(folder.rows) != 0 || folder.filterErr == nil {
		t.Fatal("invalid query did not produce error state")
	}
	state.clickSFTPFilter(view, hitSFTPFilterKind.At(0))
	if got := folder.filterInputEditor().String(); got != "报告 size:>" {
		t.Fatalf("preset edited an invalid query: %q", got)
	}
	state.clickSFTPFilter(view, hitSFTPFilterReset)
	if got := folder.filterInputEditor().String(); got != "报告" || folder.filterErr != nil || folder.filterNotice != "" {
		t.Fatalf("reset after error editor=%q err=%v notice=%q", got, folder.filterErr, folder.filterNotice)
	}
	if got := sftpRowLabels(folder.rows); len(got) != 6 {
		t.Fatalf("reset rows = %v, want all 报告 entries", got)
	}

	setPanelTestFilter(state, view, folder, "报告 type:document")
	state.clickSFTPFilter(view, hitSFTPFilterReset)
	if got := folder.filterInputEditor().String(); got != "报告" || len(folder.rows) != 6 {
		t.Fatalf("reset valid editor=%q rows=%v", got, sftpRowLabels(folder.rows))
	}
	if !folder.filterPanelOpen {
		t.Fatal("reset should leave panel open")
	}
	state.clickSFTPFilter(view, hitSFTPFilterClear)
	if folder.filterInputEditor().String() != "" || folder.filterPanelOpen || folder.filterNotice != "" || folder.filterErr != nil || len(folder.rows) != len(panelTestEntries()) {
		t.Fatalf("clear did not reset filter/panel: open=%v notice=%q err=%v rows=%d", folder.filterPanelOpen, folder.filterNotice, folder.filterErr, len(folder.rows))
	}
	state.toggleSFTPFilterPanel(view, folder)
	folder.filterPanelOpen = true
	folder.leaveFilter()
	if folder.filterPanelOpen || folder.filterNotice != "" {
		t.Fatal("leaveFilter did not close the panel")
	}
}

func TestSFTPFilterPanelExtensionDraft(t *testing.T) {
	state, view, folder := newFilterTestState(t, panelTestEntries(), true)
	setPanelTestFilter(state, view, folder, "报告 ext:log,png")
	state.toggleSFTPFilterPanel(view, folder)
	if got := folder.filterExtEditor.String(); got != "log, png" {
		t.Fatalf("seeded extension draft = %q", got)
	}
	if len(folder.rows) != 2 {
		t.Fatalf("initial ext rows = %v", sftpRowLabels(folder.rows))
	}
	editor := &folder.filterExtEditor
	caret := editor.RuneCount()
	editor.SetSelection(text.Range{Start: caret, End: caret})
	editor.Insert(", tar.gz")
	if got := folder.filterInputEditor().String(); got != "报告 ext:log,png" || len(folder.rows) != 2 {
		t.Fatalf("uncommitted draft changed query=%q rows=%v", got, sftpRowLabels(folder.rows))
	}
	if !state.commitSFTPFilterExtDraft(view, folder) {
		t.Fatalf("valid draft did not commit: notice=%q", folder.filterNotice)
	}
	if got := folder.filterInputEditor().String(); got != "报告 ext:log,png,tar.gz" {
		t.Fatalf("committed query = %q", got)
	}
	if got := sftpRowLabels(folder.rows); len(got) != 3 {
		t.Fatalf("rows after ext commit = %v", got)
	}
	if got := folder.filterExtEditor.String(); got != "log, png, tar.gz" || folder.filterNotice != "" {
		t.Fatalf("normalized draft=%q notice=%q", got, folder.filterNotice)
	}

	setExtDraft(folder, "log, tar.")
	before := folder.filterInputEditor().String()
	if state.commitSFTPFilterExtDraft(view, folder) {
		t.Fatal("invalid draft committed")
	}
	if got := folder.filterInputEditor().String(); got != before || folder.filterNotice == "" || !strings.Contains(folder.filterNotice, "tar.") {
		t.Fatalf("invalid draft changed query=%q notice=%q", got, folder.filterNotice)
	}
	state.discardSFTPFilterExtDraft(folder)
	if got := folder.filterExtEditor.String(); got != "log, png, tar.gz" || folder.filterNotice != "" {
		t.Fatalf("discard did not restore draft=%q notice=%q", got, folder.filterNotice)
	}

	setExtDraft(folder, "log, png, tar.gz, txt")
	state.dismissSFTPFilterPanel(view, folder, false)
	if got := folder.filterInputEditor().String(); got != "报告 ext:log,png,tar.gz,txt" || folder.filterErr != nil {
		t.Fatalf("valid blur did not commit: %q err=%v", got, folder.filterErr)
	}
	state.toggleSFTPFilterPanel(view, folder)
	setExtDraft(folder, "log, png, tar.gz, txt, pdf")
	state.dismissSFTPFilterPanel(view, folder, true)
	if got := folder.filterInputEditor().String(); got != "报告 ext:log,png,tar.gz,txt" || folder.filterPanelOpen {
		t.Fatalf("Esc did not discard uncommitted valid draft: query=%q open=%v", got, folder.filterPanelOpen)
	}
	state.toggleSFTPFilterPanel(view, folder)
	setExtDraft(folder, "bad.")
	state.dismissSFTPFilterPanel(view, folder, false)
	if got := folder.filterExtEditor.String(); got != "log, png, tar.gz, txt" || folder.filterNotice != "" || folder.filterPanelOpen {
		t.Fatalf("invalid blur did not discard: draft=%q notice=%q open=%v", got, folder.filterNotice, folder.filterPanelOpen)
	}

	longName := strings.Repeat("a", 250)
	setPanelTestFilter(state, view, folder, longName)
	state.toggleSFTPFilterPanel(view, folder)
	setExtDraft(folder, "log")
	originalRows := len(folder.rows)
	if state.commitSFTPFilterExtDraft(view, folder) {
		t.Fatal("overlong extension query committed")
	}
	if folder.filterNotice != state.messages.Tools.FilesFilterTooLong || folder.filterExtEditor.String() != "log" || folder.filterInputEditor().String() != longName || len(folder.rows) != originalRows {
		t.Fatalf("overlong ext commit notice=%q draft=%q query=%q rows=%d", folder.filterNotice, folder.filterExtEditor.String(), folder.filterInputEditor().String(), len(folder.rows))
	}
}

func paintFilterTestCanvas(state *State, width, height float32) *gfx.Canvas {
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: width, Height: height})
	return &canvas
}

func TestSFTPFilterOptionsUI(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	folder := &view.sftpFolder
	state.Click(hitSFTPFilterToggle)
	if !folder.filterOpen {
		t.Fatal("filter row did not open")
	}
	canvas := paintFilterTestCanvas(state, 1400, 900)
	options, ok := hitByID(canvas, hitSFTPFilterOptions)
	if !ok || !strings.HasPrefix(options.Label, state.messages.Tools.FilesFilterOptions) || options.Disabled {
		t.Fatalf("sliders button missing: hit=%+v ok=%v", options, ok)
	}
	state.Click(hitSFTPFilterOptions)
	if !folder.filterPanelOpen {
		t.Fatal("sliders button did not open quick panel")
	}
	canvas = paintFilterTestCanvas(state, 1400, 900)
	panelBounds := state.chrome.sftpPanel.bounds
	m := state.messages.Tools
	checks := []struct {
		id    gfx.ID
		label string
	}{
		{hitSFTPFilterReset, m.FilesFilterReset},
		{hitSFTPFilterKind.At(0), m.FilesFilterKindFile},
		{hitSFTPFilterKind.At(1), m.FilesFilterKindFolder},
		{hitSFTPFilterKind.At(2), m.FilesFilterKindLink},
		{hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeGE, 1<<20)), m.FilesFilterSizeAtLeast1MB},
		{hitSFTPFilterAgePreset.At(1), m.FilesFilterAge7Days},
		{hitSFTPFilterTodayPreset, m.FilesFilterToday},
	}
	typeLabels := []string{m.FilesFilterTypeImage, m.FilesFilterTypeDocument, m.FilesFilterTypeSpreadsheet, m.FilesFilterTypePresentation, m.FilesFilterTypeArchive, m.FilesFilterTypeAudio, m.FilesFilterTypeVideo, m.FilesFilterTypeCode, m.FilesFilterTypeOther}
	for index, label := range typeLabels {
		checks = append(checks, struct {
			id    gfx.ID
			label string
		}{hitSFTPFilterType.At(index), label})
	}
	for _, check := range checks {
		hit, found := hitByID(canvas, check.id)
		if !found || hit.Label != check.label || hit.Disabled {
			t.Errorf("panel control %q: hit=%+v found=%v", check.label, hit, found)
			continue
		}
		if hit.Bounds.X < 0 || hit.Bounds.Y < 0 || hit.Bounds.X+hit.Bounds.Width > 1400 || hit.Bounds.Y+hit.Bounds.Height > 900 {
			t.Errorf("panel control %q outside window: %+v", check.label, hit.Bounds)
		}
		if panelBounds.Width > 0 && (hit.Bounds.X < panelBounds.X-1 || hit.Bounds.X+hit.Bounds.Width > panelBounds.X+panelBounds.Width+1) {
			t.Errorf("panel control %q outside docked file panel %+v: %+v", check.label, panelBounds, hit.Bounds)
		}
	}
	extHit, ok := hitByID(canvas, hitSFTPFilterExt)
	if !ok || extHit.Disabled {
		t.Fatalf("extension field missing: hit=%+v ok=%v", extHit, ok)
	}

	// The extension field receives real text input while the panel is open.
	input := state.SFTPInput(app.TextInputContext{ID: hitSFTPFilterExt})
	if input == nil || input.Editor != &folder.filterExtEditor {
		t.Fatalf("docked extension input = %+v, want editor bound to folder draft", input)
	}

	state.Click(hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeLT, 100<<10)))
	if got := folder.filterInputEditor().String(); got != "size:<100KB" {
		t.Fatalf("quick size click query = %q", got)
	}
	if got := sftpRowLabels(folder.rows); len(got) != 1 || got[0] != "notes.txt" {
		t.Fatalf("quick size rows = %v", got)
	}
	canvas = paintFilterTestCanvas(state, 1400, 900)
	activeOptions, _ := hitByID(canvas, hitSFTPFilterOptions)
	if !strings.HasPrefix(activeOptions.Label, m.FilesFilterOptions+" (1)") {
		t.Fatalf("active options hint = %q, want group count", activeOptions.Label)
	}

	setPanelTestFilter(state, view, folder, "size:>1.5GB")
	state.Click(hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeGE, 1<<20)))
	if got := folder.filterInputEditor().String(); got != "size:>=1MB" {
		t.Fatalf("preset did not replace custom size: %q", got)
	}

	setPanelTestFilter(state, view, folder, "size:>")
	canvas = paintFilterTestCanvas(state, 1400, 900)
	kindHit, ok := hitByID(canvas, hitSFTPFilterKind.At(0))
	if !ok || !kindHit.Disabled {
		t.Fatalf("invalid query did not disable preset: %+v ok=%v", kindHit, ok)
	}
	if resetHit, ok := hitByID(canvas, hitSFTPFilterReset); !ok || resetHit.Disabled {
		t.Fatalf("reset unavailable on invalid query: %+v ok=%v", resetHit, ok)
	}
	if containsCanvasText(canvas, state.sftpFilterErrorMessage(folder.filterErr)) == false {
		var texts []string
		for _, text := range canvas.Texts() {
			texts = append(texts, text.Value)
		}
		t.Fatalf("error message %q not painted; texts=%q", state.sftpFilterErrorMessage(folder.filterErr), texts)
	}
}

func TestSFTPFilterDetachedWindowPanel(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	w := newTestSFTPWindowStub(state, *session, view)
	state.sftpWorkspace = w
	state.sftpWorkspaceInitialized = true
	localView := w.testLocalView()
	if localView == nil {
		t.Fatal("stub has no local view")
	}
	local := &localView.lfolder
	local.allRows = prepareSFTPRows(nil, []sftpclient.Entry{
		{Name: "local.txt", Size: 10, Mode: 0o644, ModTime: time.Now()},
		{Name: "local.zip", Size: 2 << 20, Mode: 0o644, ModTime: time.Now()},
	})
	local.rows = append([]sftpRow(nil), local.allRows...)
	local.deep = false
	(&view.sftpFolder).allRows = prepareSFTPRows(nil, []sftpclient.Entry{
		{Name: "remote.txt", Size: 10, Mode: 0o644, ModTime: time.Now()},
		{Name: "remote.zip", Size: 2 << 20, Mode: 0o644, ModTime: time.Now()},
	})
	view.sftpFolder.rows = append([]sftpRow(nil), view.sftpFolder.allRows...)
	view.local = false
	localView.local = true
	local.filterOpen = true
	view.sftpFolder.filterOpen = true

	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		w.paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		return &canvas
	}
	canvas := paint()
	for side := 0; side < 2; side++ {
		hit, ok := hitByID(canvas, sftpWindowFilterOptions[side])
		if !ok || !strings.HasPrefix(hit.Label, state.messages.Tools.FilesFilterOptions) {
			t.Fatalf("side %d options button missing: %+v ok=%v", side, hit, ok)
		}
		w.click(sftpWindowFilterOptions[side])
	}
	if !local.filterPanelOpen || !view.sftpFolder.filterPanelOpen {
		t.Fatalf("detached panels not open: local=%v remote=%v", local.filterPanelOpen, view.sftpFolder.filterPanelOpen)
	}
	canvas = paint()
	// The active side's popover is painted; switch sides to verify each owner.
	w.activeSide = 0
	w.setActiveSide(0)
	canvas = paint()
	if _, ok := hitByID(canvas, sftpWindowFilterKind[0].At(0)); !ok {
		t.Fatal("local quick panel controls missing")
	}
	w.click(sftpWindowFilterKind[0].At(0))
	if got := local.filterInputEditor().String(); got != "kind:file" || len(local.rows) != 2 {
		t.Fatalf("local kind filter query=%q rows=%v", got, sftpRowLabels(local.rows))
	}
	if got := view.sftpFolder.filterInputEditor().String(); got != "" {
		t.Fatalf("local quick panel changed remote query: %q", got)
	}
	w.setActiveSide(1)
	canvas = paint()
	for index := range sftpFilterSizePresets {
		if hit, ok := hitByID(canvas, sftpWindowFilterSize[1].At(index)); !ok || hit.Label != state.messages.Tools.FilesFilterSizeAtLeast1MB && index == 2 {
			t.Fatalf("remote size preset %d missing: %+v ok=%v", index, hit, ok)
		}
	}
	w.click(sftpWindowFilterSize[1].At(sizePresetIndex(sftpSizeGE, 1<<20)))
	if got := view.sftpFolder.filterInputEditor().String(); got != "size:>=1MB" {
		t.Fatalf("remote size preset query = %q", got)
	}
	if got := sftpRowLabels(view.sftpFolder.rows); len(got) != 1 || got[0] != "remote.zip" {
		t.Fatalf("remote rows = %v", got)
	}
	if got := local.filterInputEditor().String(); got != "kind:file" {
		t.Fatalf("remote quick panel changed local query: %q", got)
	}
	if input := w.textInput(app.TextInputContext{ID: sftpWindowFilterExt[1]}); input == nil || input.Editor != &view.sftpFolder.filterExtEditor {
		t.Fatalf("remote extension input = %+v", input)
	}
	if input := w.textInput(app.TextInputContext{ID: sftpWindowFilterExt[0]}); input == nil || input.Editor != &local.filterExtEditor {
		t.Fatalf("local extension input = %+v", input)
	}
}

func TestSFTPFilterPopoverOverlongDraftKeepsPanelAndAbortsAction(t *testing.T) {
	for _, action := range []string{"blur", "size", "kind", "type", "age", "today"} {
		state, view, folder := newFilterTestState(t, panelTestEntries(), true)
		base := strings.Repeat("a", 230) + " size:>=1MB"
		setPanelTestFilter(state, view, folder, base)
		state.toggleSFTPFilterPanel(view, folder)
		if got := folder.filterInputEditor().String(); got != base {
			t.Fatalf("%s: fixture query = %q", action, got)
		}
		setExtDraft(folder, "abcdefghijklmnop")
		beforeRows := sftpRowLabels(folder.rows)
		switch action {
		case "blur":
			state.dismissSFTPFilterPanel(view, folder, false)
		case "size":
			state.clickSFTPFilter(view, hitSFTPFilterSizePreset.At(sizePresetIndex(sftpSizeGE, 1<<20)))
		case "kind":
			state.clickSFTPFilter(view, hitSFTPFilterKind.At(0))
		case "type":
			state.clickSFTPFilter(view, hitSFTPFilterType.At(0))
		case "age":
			state.clickSFTPFilter(view, hitSFTPFilterAgePreset.At(0))
		case "today":
			state.clickSFTPFilter(view, hitSFTPFilterTodayPreset)
		}
		if !folder.filterPanelOpen || folder.filterNotice != state.messages.Tools.FilesFilterTooLong {
			t.Fatalf("%s: overlong draft was not kept open with notice: open=%v notice=%q", action, folder.filterPanelOpen, folder.filterNotice)
		}
		if got := folder.filterExtEditor.String(); got != "abcdefghijklmnop" {
			t.Fatalf("%s: overlong draft changed to %q", action, got)
		}
		if got := folder.filterInputEditor().String(); got != base {
			t.Fatalf("%s: overlong draft action changed query to %q", action, got)
		}
		if got := sftpRowLabels(folder.rows); strings.Join(got, "|") != strings.Join(beforeRows, "|") {
			t.Fatalf("%s: overlong draft action changed rows from %v to %v", action, beforeRows, got)
		}
	}
}

func TestSFTPFilterPopoverWidthShrinksWithPane(t *testing.T) {
	for _, test := range []struct{ bounds, wantMax float32 }{{1400, 360}, {420, 360}, {240, 228}, {200, 188}, {160, 148}} {
		got := sftpFilterPanelWidth(test.bounds)
		if got <= 0 || got > test.bounds || got > test.wantMax || got > 360 {
			t.Errorf("sftpFilterPanelWidth(%v) = %v, want positive, <= bounds and <= %v", test.bounds, got, test.wantMax)
		}
	}
}

func TestSFTPFilterPopoverEscapeDockedOnly(t *testing.T) {
	for _, target := range []string{"ext", "kind"} {
		t.Run(target, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			view := session.files
			folder := &view.sftpFolder
			state.Click(hitSFTPFilterToggle)
			state.Click(hitSFTPFilterOptions)
			if !folder.filterPanelOpen || !folder.filterOpen {
				t.Fatal("fixture did not open filter and popover")
			}
			setExtDraft(folder, "log")
			eventTarget := hitSFTPFilterExt
			if target == "kind" {
				eventTarget = hitSFTPFilterKind.At(0)
			}
			result, handled := state.sftpKey(gfx.KeyEvent{Target: eventTarget, Key: gfx.KeyEscape})
			if !handled || !result.Handled || !result.Repaint {
				t.Fatalf("Escape was not handled by the popover: result=%+v handled=%v", result, handled)
			}
			if folder.filterPanelOpen {
				t.Fatal("Escape left the quick popover open")
			}
			if !folder.filterOpen || session.files != view {
				t.Fatalf("Escape also closed the files filter/panel: filterOpen=%v viewAlive=%v", folder.filterOpen, session.files == view)
			}
			if got := folder.filterExtEditor.String(); got != "" {
				t.Fatalf("Escape did not discard the extension draft: %q", got)
			}
			if got := folder.filterInputEditor().String(); got != "" {
				t.Fatalf("Escape changed the effective query: %q", got)
			}
		})
	}
}

func newDetachedFilterTest(t *testing.T) (*State, *sftpWindow, *sftpView) {
	t.Helper()
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	w := newTestSFTPWindowStub(state, *session, view)
	state.sftpWorkspace = w
	state.sftpWorkspaceInitialized = true
	localView := w.testLocalView()
	if localView == nil {
		t.Fatal("stub has no local view")
	}
	localView.local = true
	localView.lfolder.allRows = prepareSFTPRows(nil, []sftpclient.Entry{
		{Name: "local.txt", Size: 10, Mode: 0o644, ModTime: time.Now()},
		{Name: "local.zip", Size: 2 << 20, Mode: 0o644, ModTime: time.Now()},
	})
	localView.lfolder.rows = append([]sftpRow(nil), localView.lfolder.allRows...)
	view.local = false
	view.sftpFolder.allRows = prepareSFTPRows(nil, []sftpclient.Entry{
		{Name: "remote.txt", Size: 10, Mode: 0o644, ModTime: time.Now()},
		{Name: "remote.zip", Size: 2 << 20, Mode: 0o644, ModTime: time.Now()},
	})
	view.sftpFolder.rows = append([]sftpRow(nil), view.sftpFolder.allRows...)
	view.sftpFolder.filterOpen = true
	w.activeSide = 1
	return state, w, view
}

func TestSFTPFilterPopoverEscapeWindowOnly(t *testing.T) {
	_, w, view := newDetachedFilterTest(t)
	folder := &view.sftpFolder
	w.click(sftpWindowFilterOptions[1])
	if !folder.filterPanelOpen {
		t.Fatal("fixture did not open detached popover")
	}
	setExtDraft(folder, "log")
	result := w.key(gfx.KeyEvent{Target: sftpWindowFilterExt[1], Key: gfx.KeyEscape})
	if !result.Handled || !result.Repaint {
		t.Fatalf("Escape was not handled by detached popover: %+v", result)
	}
	if folder.filterPanelOpen {
		t.Fatal("Escape left detached popover open")
	}
	if !folder.filterOpen {
		t.Fatal("Escape closed the detached filter row")
	}
	if got := folder.filterExtEditor.String(); got != "" {
		t.Fatalf("Escape did not discard detached draft: %q", got)
	}
	if got := folder.filterInputEditor().String(); got != "" {
		t.Fatalf("Escape changed detached query: %q", got)
	}
}

func TestSFTPFilterPopoverNarrowDetachedPaint(t *testing.T) {
	_, w, view := newDetachedFilterTest(t)
	w.click(sftpWindowFilterOptions[1])
	if !view.sftpFolder.filterPanelOpen {
		t.Fatal("fixture did not open detached popover")
	}
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 460, Height: 900})
	for index := range sftpFilterTypePresets {
		hit, ok := hitByID(&canvas, sftpWindowFilterType[1].At(index))
		if !ok {
			t.Fatalf("narrow popover missing type %d", index)
		}
		b := hit.Bounds
		if b.X < 0 || b.Y < 0 || b.X+b.Width > 460 || b.Y+b.Height > 900 {
			t.Fatalf("narrow popover type %d outside window: %+v", index, b)
		}
		// The right pane starts at the split; controls of its popover must not
		// intrude into the left pane.
		paneLeft := float32(230)
		if b.X < paneLeft-3 {
			t.Fatalf("right pane popover type %d crosses into left pane: %+v", index, b)
		}
	}
}

func openDockedExtFilterForReviewTest(t *testing.T) (*State, *sftpView, *sftpFolder) {
	t.Helper()
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	folder := &view.sftpFolder
	state.Click(hitSFTPFilterToggle)
	state.Click(hitSFTPFilterOptions)
	if !folder.filterOpen || !folder.filterPanelOpen {
		t.Fatal("fixture did not open docked filter popover")
	}
	return state, view, folder
}

func beginExtComposition(t *testing.T, folder *sftpFolder) {
	t.Helper()
	editor := &folder.filterExtEditor
	event := app.TextEvent{Kind: app.TextSetMarked, Text: "ni", CompositionPhase: text.CompositionUpdate}
	if !event.Apply(editor) {
		t.Fatal("could not apply marked text to extension editor")
	}
	if _, composing := editor.Composition(); !composing {
		t.Fatal("extension editor is not composing")
	}
}

func TestSFTPFilterDockedExtensionFieldIsATextTarget(t *testing.T) {
	state, view, folder := openDockedExtFilterForReviewTest(t)
	editor := state.sftpEditor(hitSFTPFilterExt)
	if editor != &folder.filterExtEditor {
		t.Fatal("EditorFor/sftpEditor does not resolve the extension draft editor")
	}
	result, handled := state.sftpHistoryKey(gfx.KeyEvent{Target: hitSFTPFilterExt, Key: gfx.KeyLeft, Modifiers: gfx.ModifierAlt})
	if handled || result.Handled {
		t.Fatalf("Alt+Left over extension field was handled as folder history: %+v", result)
	}
	if !folder.filterPanelOpen || !folder.filterOpen || sessionView(sessionOfState(state)) != view {
		t.Fatal("Alt+Left over extension field closed or cleared the filter")
	}

	result, handled = state.sftpFilterShortcut(hitSFTPFilterExt)
	if !handled || !result.Handled || result.Focus != hitSFTPFilter {
		t.Fatalf("Find shortcut over extension field = %+v handled=%v, want handled focus on primary filter", result, handled)
	}
	result, handled = state.sftpPathShortcut(hitSFTPFilterExt)
	if !handled || !result.Handled || result.Focus != hitSFTPPath || !folder.pathEditing {
		t.Fatalf("directory shortcut over extension field = %+v handled=%v editing=%v", result, handled, folder.pathEditing)
	}
}

func sessionOfState(state *State) *Session {
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return session
}

func sessionView(session *Session) *sftpView {
	if session == nil {
		return nil
	}
	return session.files
}

func TestSFTPFilterDetachedExtensionCommitSyncsScrollOffset(t *testing.T) {
	state, w, view := newDetachedFilterTest(t)
	folder := &view.sftpFolder
	w.click(sftpWindowFilterOptions[1])
	if !folder.filterPanelOpen {
		t.Fatal("fixture did not open detached popover")
	}
	tab := w.visibleTabOn(1)
	folder.first = 5
	tab.offset = 5 * sftpRowHeight
	w.ui.offset[1] = tab.offset
	setExtDraft(folder, "txt")
	if !w.commitFilterExtDraft(tab.view, folder, 1) {
		t.Fatalf("extension commit failed: notice=%q", folder.filterNotice)
	}
	if got := folder.filterInputEditor().String(); got != "ext:txt" {
		t.Fatalf("query = %q", got)
	}
	if folder.first != 0 || tab.offset != 0 || w.ui.offset[1] != 0 {
		t.Fatalf("detached scroll offset not synced after extension commit: first=%d tab.offset=%v ui.offset=%v", folder.first, tab.offset, w.ui.offset[1])
	}
	w.syncFilterOffset(1)
	_ = state
}

func TestSFTPFilterDetachedTargetSideIncludesPopoverControls(t *testing.T) {
	_, w, _ := newDetachedFilterTest(t)
	for side := 0; side < 2; side++ {
		ids := []gfx.ID{
			sftpWindowFilterOptions[side], sftpWindowFilterReset[side], sftpWindowFilterExt[side], sftpWindowFilterToday[side],
			sftpWindowFilterKind[side].At(0), sftpWindowFilterType[side].At(0), sftpWindowFilterSize[side].At(0), sftpWindowFilterAge[side].At(0),
		}
		for _, id := range ids {
			got, ok := w.targetSide(id)
			if !ok || got != side {
				t.Errorf("targetSide(%v) = %d,%v want %d,true", id, got, ok, side)
			}
		}
	}
}

func TestSFTPFilterEscapeDuringIMECompositionKeepsDraft(t *testing.T) {
	t.Run("docked", func(t *testing.T) {
		state, _, folder := openDockedExtFilterForReviewTest(t)
		beginExtComposition(t, folder)
		result, handled := state.sftpKey(gfx.KeyEvent{Target: hitSFTPFilterExt, Key: gfx.KeyEscape})
		if !handled || !result.Handled {
			t.Fatalf("composing Escape not handled: %+v handled=%v", result, handled)
		}
		if !folder.filterPanelOpen || !folder.filterOpen {
			t.Fatal("Escape during IME composition closed the docked popover or filter")
		}
		if got := folder.filterExtEditor.String(); got != "ni" {
			t.Fatalf("Escape during composition discarded the preedit: %q", got)
		}
		if _, composing := folder.filterExtEditor.Composition(); !composing {
			t.Fatal("Escape during composition ended the IME composition")
		}
	})
	t.Run("detached", func(t *testing.T) {
		_, w, view := newDetachedFilterTest(t)
		folder := &view.sftpFolder
		w.click(sftpWindowFilterOptions[1])
		beginExtComposition(t, folder)
		result := w.key(gfx.KeyEvent{Target: sftpWindowFilterExt[1], Key: gfx.KeyEscape})
		if !result.Handled {
			t.Fatalf("detached composing Escape not handled: %+v", result)
		}
		if !folder.filterPanelOpen || !folder.filterOpen {
			t.Fatal("Escape during IME composition closed the detached popover or filter")
		}
		if got := folder.filterExtEditor.String(); got != "ni" {
			t.Fatalf("detached Escape during composition discarded preedit: %q", got)
		}
		if _, composing := folder.filterExtEditor.Composition(); !composing {
			t.Fatal("detached Escape during composition ended IME composition")
		}
	})
}
