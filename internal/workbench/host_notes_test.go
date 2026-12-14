//go:build darwin || windows || linux

package workbench

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
)

func TestHostFormNotesFieldSupportsMultilineInputAndPersistence(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitAddHost)

	canvas, _ := paintAt(state, gfx.Size{Width: 1100, Height: 900})
	notesHit, ok := hitByID(canvas, hitDialogNotes)
	if !ok || !notesHit.Multiline {
		t.Fatalf("notes hit = %+v, %v; want visible multiline textarea", notesHit, ok)
	}

	// Notes remains directly accessible across non-SSH protocols as well.
	for _, protocol := range []hostProtocol{protocolTelnet, protocolSerial, protocolVNC, protocolRDP} {
		state.editor.setProtocol(protocol)
		pCanvas, _ := paintAt(state, gfx.Size{Width: 1100, Height: 900})
		if h, ok := hitByID(pCanvas, hitDialogNotes); !ok || !h.Multiline {
			t.Fatalf("notes hit missing for protocol %s", protocolName(protocol))
		}
	}
	state.editor.setProtocol(protocolSSH)

	typeInto(state, hitDialogLabel, "Shared Bastion")
	typeInto(state, hitDialogAddress, "bastion.example.com")
	typeInto(state, hitDialogUser, "ops")
	rawNotes := "Owner: Alice\r\nDeployed: nginx, redis\nNote: use sudo -u app"
	typeInto(state, hitDialogNotes, rawNotes)

	// Enter inside the multiline Notes textarea must not submit the host dialog.
	if res := state.Key(gfx.KeyEvent{Target: hitDialogNotes, Key: gfx.KeyEnter}); res.Handled || state.modal != modalNewHost {
		t.Fatalf("Enter inside Notes submitted host dialog: res=%+v modal=%v", res, state.modal)
	}

	state.Click(hitDialogSubmit)
	if state.modal == modalNewHost {
		t.Fatalf("submit failed: %q", state.dialogError)
	}

	wantNotes := "Owner: Alice\nDeployed: nginx, redis\nNote: use sudo -u app"
	added := hostByLabel(t, state, "Shared Bastion")
	if added.Notes != wantNotes {
		t.Fatalf("saved Notes = %q, want %q", added.Notes, wantNotes)
	}

	// Verify persistence across reload, edit reload, and copy prefill.
	reloaded := newTestState(t, options)
	persisted := hostByLabel(t, reloaded, "Shared Bastion")
	if persisted.Notes != wantNotes {
		t.Fatalf("reloaded Notes = %q, want %q", persisted.Notes, wantNotes)
	}

	reloaded.openEditHostID(persisted.ID)
	if got := reloaded.editor.value(fieldNotes); got != wantNotes {
		t.Fatalf("edit dialog echoed Notes = %q, want %q", got, wantNotes)
	}
	reloaded.Click(hitDialogCancel)

	reloaded.openCopyHostID(persisted.ID)
	if got := reloaded.editor.value(fieldNotes); got != wantNotes {
		t.Fatalf("copy dialog echoed Notes = %q, want %q", got, wantNotes)
	}
	reloaded.Click(hitDialogSubmit)
	copied := hostByLabel(t, reloaded, "Shared Bastion Copy")
	if copied.Notes != wantNotes {
		t.Fatalf("copied host Notes = %q, want %q", copied.Notes, wantNotes)
	}
}

func TestHostNotesValidation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	typeInto(state, hitDialogLabel, "Staging")
	typeInto(state, hitDialogAddress, "staging.example.com")
	typeInto(state, hitDialogNotes, "bad\x03control")
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.ErrHostNotesInvalid {
		t.Fatalf("control-char notes error = %q, modal = %v", state.dialogError, state.modal)
	}

	state.editor.notes = text.Editor{}
	typeInto(state, hitDialogNotes, strings.Repeat("a", maxHostNotes+1))
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.ErrHostNotesInvalid {
		t.Fatalf("oversized notes error = %q, modal = %v", state.dialogError, state.modal)
	}

	if restoredHostNotes("bad\x03") != "" || restoredHostNotes(strings.Repeat("x", maxHostNotes+1)) != "" {
		t.Fatal("invalid saved notes should not be restored")
	}
	if got := restoredHostNotes("  line1\r\nline2  "); got != "line1\nline2" {
		t.Fatalf("restoredHostNotes = %q, want %q", got, "line1\nline2")
	}
}

func TestHostNotesTooltipShowsInListAndGridViewsAndRespectsPrivacyMode(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Notes = "Shared by Platform Team\nRuns: api-gateway, worker"
	targetHost := state.hosts[0]

	var canvas gfx.Canvas
	view, err := headless.Open(app.Config{
		Title: "Host Notes Tooltip", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, TextInput: state.TerminalInput,
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize,
	}, &canvas, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	tooltipContains := func(want string) bool {
		for _, item := range canvas.Texts() {
			if item.Layer == tooltipLayer && strings.Contains(item.Value, want) {
				return true
			}
		}
		return false
	}

	// List view hover tooltip.
	rowIndex := state.hostListRowIndex(targetHost.ID)
	if rowIndex < 0 {
		t.Fatal("host row not found in host list tree")
	}
	rowID := state.hostList.tree.RowID(rowIndex)
	rowHit, ok := hitByIDSnapshot(view.Snapshot().Hits, rowID)
	if !ok || rowHit.Hint != targetHost.Notes {
		t.Fatalf("list row hit = %+v, %v; want hint %q", rowHit, ok, targetHost.Notes)
	}
	if err := view.Move(rowHit.Bounds.X+120, rowHit.Bounds.Y+rowHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.tooltip.Showing() != rowID || !tooltipContains("Shared by Platform Team") || !tooltipContains("Runs: api-gateway, worker") {
		t.Fatalf("list view hover did not render host notes tooltip (showing=%v)", state.tooltip.Showing())
	}

	// Grid/card view hover tooltip.
	state.hostView = hostViewGrid
	if err := view.Move(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	cardID := hitHostList.At(int(targetHost.ID))
	cardHit, ok := hitByIDSnapshot(view.Snapshot().Hits, cardID)
	if !ok || cardHit.Hint != targetHost.Notes {
		t.Fatalf("grid card hit = %+v, %v; want hint %q", cardHit, ok, targetHost.Notes)
	}
	if err := view.Move(cardHit.Bounds.X+cardHit.Bounds.Width/2, cardHit.Bounds.Y+cardHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.tooltip.Showing() != cardID || !tooltipContains("Shared by Platform Team") || !tooltipContains("Runs: api-gateway, worker") {
		t.Fatalf("grid view hover did not render host notes tooltip (showing=%v)", state.tooltip.Showing())
	}

	// Privacy mode hides notes tooltips in both views.
	state.hostPrivacy.enabled = true
	for _, mode := range []hostViewMode{hostViewList, hostViewGrid} {
		state.hostView = mode
		var privacyCanvas gfx.Canvas
		state.Paint(&privacyCanvas, gfx.Size{Width: 1200, Height: 800})
		for _, h := range privacyCanvas.Hits() {
			if strings.Contains(h.Hint, "Platform Team") || strings.Contains(h.Hint, "api-gateway") {
				t.Fatalf("privacy mode leaked host notes in view %v hit hint: %+v", mode, h)
			}
		}
	}
}

func TestHostsPanelHoverShowsTagsAndNotes(t *testing.T) {
	for _, test := range []struct {
		name, tags, notes string
		privacy, reorder  bool
	}{
		{name: "both", tags: "prod, api", notes: "Owner: ops\nPrimary"},
		{name: "tags", tags: "prod, api"},
		{name: "notes", notes: "Primary"},
		{name: "empty"},
		{name: "private", tags: "prod", notes: "Primary", privacy: true},
		{name: "reorder", tags: "prod", notes: "Primary", reorder: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := hostsPanelFixture(t)
			host := &state.hosts[0]
			host.Tags, host.Notes = test.tags, test.notes
			host.finish()
			state.hostPrivacy.enabled, state.hostSort.enabled = test.privacy, test.reorder
			view := hostSearchHeadlessView(t, state, panelWide)
			row, ok := hostsPanelRowOf(state, host.Label)
			if !ok {
				t.Fatal("missing host row")
			}
			id := state.hostsPanel.tree.RowID(row)
			hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
			if !ok {
				t.Fatal("missing host hit")
			}
			if err := view.Move(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, text := range view.Snapshot().Texts {
				if text.Layer == tooltipLayer {
					lines = append(lines, text.Value)
				}
			}
			rendered := strings.Join(lines, "\n")
			if test.privacy || test.reorder || test.tags == "" && test.notes == "" {
				if hit.Hint != "" || rendered != "" {
					t.Fatalf("unexpected hint %q or tooltip %q", hit.Hint, rendered)
				}
				return
			}
			if !strings.Contains(rendered, test.tags) || !strings.Contains(rendered, test.notes) {
				t.Fatalf("hover shows %q, want tags %q and notes %q", rendered, test.tags, test.notes)
			}
		})
	}
}

func TestHostNotesCatalogExportImportDuplicateAndSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Notes = "Owner: Bob\nService: prometheus-node"
	state.syncVisible()

	// Search finds host by words inside Notes.
	state.search.Insert("prometheus")
	state.syncVisible()
	if len(state.visible) != 1 || state.hosts[state.visible[0]].ID != state.hosts[0].ID {
		t.Fatalf("search by notes matched %+v, want [%d]", state.visible, 0)
	}
	state.search = text.Editor{}
	state.syncVisible()

	// Clipboard duplicate preserves Notes.
	if count := state.copyHostsToClipboard([]uint32{state.hosts[0].ID}); count != 1 {
		t.Fatalf("copied %d hosts, want 1", count)
	}
	if !state.pasteHostsInto(state.hosts[0].Group) {
		t.Fatal("pasteHostsInto returned false")
	}
	pasted := state.hosts[len(state.hosts)-1]
	if pasted.Notes != state.hosts[0].Notes {
		t.Fatalf("pasted host Notes = %q, want %q", pasted.Notes, state.hosts[0].Notes)
	}

	// Export and import round-trip preserves Notes.
	doc, err := state.buildHostCatalogDocument([]Host{state.hosts[0]}, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var decoded hostCatalogDocument
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	target := newTestState(t, testOptions(t))
	target.hosts = nil
	if _, _, err := target.applyCatalogDocument(decoded, false); err != nil {
		t.Fatal(err)
	}
	if len(target.hosts) != 1 || target.hosts[0].Notes != state.hosts[0].Notes {
		t.Fatalf("imported hosts = %+v, want Notes %q", target.hosts, state.hosts[0].Notes)
	}
	if _, ok := target.hostFromCatalogEntry(savedHost{
		Label: "Bad", Address: "bad.example.com", Notes: "bad\x01notes",
	}); ok {
		t.Fatal("hostFromCatalogEntry accepted control characters in Notes")
	}
}

func TestHostNotesFieldInFormTabRingAndTooltipTruncation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)

	var viewInput app.TextInput
	view, err := headless.Open(app.Config{
		Width: 900, Height: 600, Tree: Tree(), Paint: state.Paint, OnKey: state.Key,
		OnPointer: state.Pointer, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(c app.TextInputContext) *app.TextInput {
			e := state.EditorFor(c.ID)
			if e == nil {
				return nil
			}
			viewInput = app.TextInput{Editor: e}
			return &viewInput
		},
	}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	seen := map[gfx.ID]bool{}
	for i := 0; i < state.editor.form.count+2; i++ {
		seen[view.Snapshot().Focused] = true
		if err := view.Keys("Tab"); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []gfx.ID{hitDialogLabel, hitDialogNotes, hitDialogCancel, hitDialogSubmit} {
		if !seen[want] {
			t.Fatalf("form Tab ring skipped %v", want)
		}
	}

	var manyLines strings.Builder
	for i := 0; i < maxHostNotesTooltipLines+5; i++ {
		if i > 0 {
			manyLines.WriteByte('\n')
		}
		manyLines.WriteString("line")
	}
	state.hosts[0].Notes = manyLines.String()
	tip := state.hostNotesTooltip(state.hosts[0])
	if !strings.HasSuffix(tip, "…") || strings.Count(tip, "\n") >= maxHostNotesTooltipLines {
		t.Fatalf("truncated line tooltip = %q", tip)
	}

	state.hosts[0].Notes = strings.Repeat("x", maxHostNotesTooltipRunes+50)
	if tip := state.hostNotesTooltip(state.hosts[0]); !strings.HasSuffix(tip, "…") || len([]rune(tip)) > maxHostNotesTooltipRunes+1 {
		t.Fatalf("truncated rune tooltip len = %d, text = %q", len([]rune(tip)), tip)
	}
}

func TestHostNotesSteadyPaintIsAllocationFreeWithLongNotes(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var longNotes strings.Builder
	for i := 0; i < maxHostNotesTooltipLines+5; i++ {
		if i > 0 {
			longNotes.WriteByte('\n')
		}
		longNotes.WriteString("owner=alice app=worker")
	}
	state.hosts[0].Notes = longNotes.String()
	state.hosts[0].finish()

	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	if allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}); allocations != 0 {
		t.Fatalf("steady host list paint with long Notes allocated %v times", allocations)
	}
}

func TestHostNotesColumnShowsFirstLineBeforeTheStatusAndHidesUnderPrivacyMode(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Notes = "Owner: Alice\nRuns: api-gateway"
	state.hosts[0].Tags = "prod"
	state.hosts[1].Notes = "staging box"
	state.syncVisible()

	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	var note, address gfx.Text
	for _, painted := range canvas.Texts() {
		switch painted.Value {
		case "Owner: Alice":
			note = painted
		case "prod.example.com":
			address = painted
		}
	}
	if note.Value == "" {
		t.Fatalf("the list did not paint the host notes column: %v", canvas.Texts())
	}
	if strings.Contains(note.Value, "Runs:") {
		t.Fatalf("the notes column painted more than the first line: %q", note.Value)
	}
	var status gfx.Text
	for _, painted := range canvas.Texts() {
		if painted.Value == state.messages.HostStateIdle && painted.Bounds.Y == note.Bounds.Y {
			status = painted
			break
		}
	}
	if address.Value == "" || note.Bounds.X <= address.Bounds.X {
		t.Fatalf("notes at %+v do not follow the address at %+v", note.Bounds, address.Bounds)
	}
	if status.Value == "" || note.Bounds.X+note.Bounds.Width > status.Bounds.X {
		t.Fatalf("notes %+v run into the status %+v", note.Bounds, status.Bounds)
	}
	if note.Bounds.Y != address.Bounds.Y || note.Bounds.Y != status.Bounds.Y {
		t.Fatalf("notes at y=%v, address at %v, status at %v: the row's columns are not on one line",
			note.Bounds.Y, address.Bounds.Y, status.Bounds.Y)
	}

	state.hostPrivacy.enabled = true
	_, texts := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	for _, text := range texts {
		if text == "Owner: Alice" || text == "staging box" {
			t.Fatalf("privacy mode painted host notes %q", text)
		}
	}

	state.hostPrivacy.enabled = false
	_, texts = paintAt(state, gfx.Size{Width: 800, Height: 700})
	for _, text := range texts {
		if text == "Owner: Alice" {
			t.Fatal("a narrow window painted the notes column instead of keeping the other columns their room")
		}
	}
}
