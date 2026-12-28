package workbench

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/configstore"
)

func snippetIndexByName(state *State, name string) int {
	for index := range state.snippets.list {
		if state.snippets.list[index].Name == name {
			return index
		}
	}
	return -1
}

func seedSnippets(t *testing.T, options Options, entries ...snippet) {
	t.Helper()
	state := newTestState(t, options)
	state.snippets.list = append(state.snippets.list, entries...)
	state.refreshSnippets()
	if !state.saveResult() {
		t.Fatalf("seed save failed: %s", state.status)
	}
}

// A move in a window that read the store before another window saved must keep
// both windows' edits, including the derived group record the move removes.
func TestMoveSnippetAfterAnotherWindowSavedKeepsBothEdits(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options,
		snippet{Name: "deploy", Command: "echo deploy", Group: "Ops"},
		snippet{Name: "logs", Command: "tail -f app.log", Group: "Dev"},
	)
	first := newTestState(t, options)
	second := newTestState(t, options)
	first.snippets.setGroupColor("Ops", "#ef4444")
	first.snippets.list[snippetIndexByName(first, "logs")].Command = "tail -n 100 app.log"
	first.refreshSnippets()
	if !first.saveResult() {
		t.Fatalf("first save failed: %s", first.status)
	}

	index := snippetIndexByName(second, "deploy")
	if !second.moveSnippetToGroup(index, "Dev") {
		t.Fatalf("move failed: %s", second.status)
	}
	var movedNotice bool
	for _, notice := range second.fileNotices.items {
		if notice.kind == components.ToastError {
			t.Fatalf("move reported an error: %+v", notice)
		}
		if notice.kind == components.ToastInfo && notice.detail == fmt.Sprintf(second.messages.Tools.StatusSnippetMovedFmt, "deploy") {
			movedNotice = true
		}
	}
	if !movedNotice {
		t.Fatalf("move showed no success notice: %+v", second.fileNotices.items)
	}
	restarted := newTestState(t, options)
	if got := restarted.snippets.list[snippetIndexByName(restarted, "deploy")].Group; got != "Dev" {
		t.Fatalf("moved snippet group = %q, want Dev", got)
	}
	if got := restarted.snippets.list[snippetIndexByName(restarted, "logs")].Command; got != "tail -n 100 app.log" {
		t.Fatalf("other window's edit was lost: %q", got)
	}
}

func TestConflictingMoveKeepsLegacyDuplicateSnippetsDistinct(t *testing.T) {
	_, options := newWorld(t)
	seed := newTestState(t, options)
	// Older stores key snippets by name and add a suffix to duplicate names.
	if _, err := seed.store().Commit(configstore.Change{Writer: "test", Put: []configstore.Entry{
		{Kind: "snippet", ID: "deploy", Payload: []byte(`{"o":1,"d":{"name":"deploy","command":"echo first","group":"Alpha"}}`)},
		{Kind: "snippet", ID: "deploy#2", Payload: []byte(`{"o":2,"d":{"name":"deploy","command":"echo second","group":"Beta","order":1}}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	first := newTestState(t, options)
	second := newTestState(t, options)
	if !first.moveSnippetToGroup(1, "Concurrent") || !second.moveSnippetToGroup(1, "Requested") {
		t.Fatalf("moves failed: %q, %q", first.status, second.status)
	}
	entries := newTestState(t, options).snippets.list
	if len(entries) != 2 || entries[0].Command != "echo first" || entries[0].Group != "Alpha" ||
		entries[1].Command != "echo second" || entries[1].Group != "Requested" {
		t.Fatalf("restarting after both moves loaded the wrong commands or groups: %+v", entries)
	}
}

func TestMoveSnippetDialogDoesNotMoveSameNamedReplacement(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options,
		snippet{Name: "deploy", Command: "echo first", Group: "Alpha"},
		snippet{Name: "deploy", Command: "echo second", Group: "Beta"},
	)
	first := newTestState(t, options)
	second := newTestState(t, options)
	second.openSnippetMoveGroup(0)
	second.snippets.moveModal.targetGroup = "Requested"
	first.snippets.list = first.snippets.list[1:]
	first.refreshSnippets()
	if !first.saveResult() {
		t.Fatalf("deleting the target failed: %q", first.status)
	}
	if err := second.refreshShared(); err != nil {
		t.Fatal(err)
	}
	second.clickSnippetMoveGroupDialog(hitSnippetMoveGroupConfirm)
	entries := newTestState(t, options).snippets.list
	if len(entries) != 1 || entries[0].Command != "echo second" || entries[0].Group != "Beta" {
		t.Fatalf("confirming an unavailable target changed another command: %+v", entries)
	}
	if !slices.ContainsFunc(second.fileNotices.items, func(notice fileNotice) bool { return notice.kind == components.ToastError }) {
		t.Fatal("the move did not report that the target was deleted")
	}
}

// A record in a format this build cannot read must not block every save that
// writes a record with the same key.
func TestMoveSnippetReplacesUnreadableGroupRecord(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options,
		snippet{Name: "deploy", Command: "echo deploy", Group: "Ops"},
		snippet{Name: "logs", Command: "tail -f app.log", Group: "Dev"},
	)
	state := newTestState(t, options)
	legacy := []byte(`{"ord":1,"data":{}}`)
	if _, err := state.store().Commit(configstore.Change{
		Writer: "test",
		Put:    []configstore.Entry{{Kind: "snippet-group", ID: "Dev", Payload: legacy}},
	}); err != nil {
		t.Fatal(err)
	}
	restarted := newTestState(t, options)
	index := snippetIndexByName(restarted, "deploy")
	if !restarted.moveSnippetToGroup(index, "Dev") {
		t.Fatalf("move failed: %s", restarted.status)
	}
	after := newTestState(t, options)
	if got := after.snippets.list[snippetIndexByName(after, "deploy")].Group; got != "Dev" {
		t.Fatalf("moved snippet group = %q, want Dev", got)
	}
	// The next save must keep working now that the record is readable again.
	after.hosts[0].Label = "Edited"
	if !after.saveResult() {
		t.Fatalf("save after replacing the record failed: %s", after.status)
	}
	if got := newTestState(t, options).hosts[0].Label; got != "Edited" {
		t.Fatalf("second save was lost: %q", got)
	}
}

// A record another window changed and this window deleted is a real conflict:
// the save must fail visibly instead of reporting success.
func TestRenameGroupConflictReportsFailure(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options,
		snippet{Name: "deploy", Command: "echo deploy", Group: "Ops"},
		snippet{Name: "logs", Command: "tail -f app.log", Group: "Dev"},
	)
	first := newTestState(t, options)
	second := newTestState(t, options)
	first.snippets.setGroupColor("Ops", "#ef4444")
	if !first.saveResult() {
		t.Fatalf("first save failed: %s", first.status)
	}
	if !second.renameSnippetGroup("Ops", "Other", "") {
		t.Fatalf("rename failed: %s", second.status)
	}
	var failed bool
	for _, notice := range second.fileNotices.items {
		if notice.kind == components.ToastError && notice.title == second.messages.Tools.SnippetsTitle {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("conflicting rename showed no failure notice: %+v status=%q", second.fileNotices.items, second.status)
	}
	if strings.Contains(second.status, "renamed") {
		t.Fatalf("conflicting rename still reported success: %q", second.status)
	}
}

func TestRebaseEntriesMergesDifferentFieldsAndRejectsSameField(t *testing.T) {
	stale := []byte(`{"o":1,"d":{"name":"deploy","command":"echo old","group":"Ops"}}`)
	other := []byte(`{"o":1,"d":{"name":"deploy","command":"echo new","group":"Ops"}}`)
	mine := []byte(`{"o":1,"d":{"name":"deploy","command":"echo old","group":"Dev"}}`)
	key := configstore.Key{Kind: "snippet", ID: "deploy"}
	base := newConfigBase()
	base.payloads[key] = stale
	desired := []configstore.Entry{{Kind: key.Kind, ID: key.ID, Payload: mine}}
	refreshed := []configstore.Entry{{Kind: key.Kind, ID: key.ID, Payload: other}}
	merged, err := rebaseEntries(refreshed, base, desired)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data struct {
			Command string `json:"command"`
			Group   string `json:"group"`
		} `json:"d"`
	}
	if err := json.Unmarshal(merged[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.Command != "echo new" || payload.Data.Group != "Dev" {
		t.Fatalf("merged record = %+v", payload.Data)
	}

	sameField := []byte(`{"o":1,"d":{"name":"deploy","command":"echo old","group":"Staging"}}`)
	desired[0].Payload = sameField
	refreshed[0].Payload = []byte(`{"o":1,"d":{"name":"deploy","command":"echo old","group":"Dev"}}`)
	if _, err := rebaseEntries(refreshed, base, desired); err == nil {
		t.Fatal("a same-field change was merged instead of rejected")
	}
}

func TestSnippetMoveGroupListScrollsWithWheel(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	for index := 0; index < 60; index++ {
		state.snippets.list = append(state.snippets.list, snippet{
			Name: fmt.Sprintf("cmd-%02d", index), Command: "echo hi", Group: fmt.Sprintf("grp-%02d", index),
		})
	}
	state.refreshSnippets()
	state.activeSection = sectionSnippets
	state.openSnippetMoveGroup(0)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	opened := false
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == state.messages.Tools.SnippetMoveGroupField && hit.Bounds.Height >= 30 {
			if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			opened = true
			break
		}
	}
	if !opened {
		t.Fatal("move dialog destination select was not found")
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	visibleOptions := func() []string {
		var labels []string
		for _, hit := range view.Snapshot().Hits {
			if strings.HasPrefix(hit.Label, "grp-") {
				labels = append(labels, hit.Label)
			}
		}
		return labels
	}
	before := visibleOptions()
	if len(before) == 0 {
		t.Fatal("the open select listed no groups")
	}
	var point gfx.Point
	found := false
	for _, hit := range view.Snapshot().Hits {
		if strings.HasPrefix(hit.Label, "grp-") {
			point = gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no group option bounds")
	}
	for step := 0; step < 8; step++ {
		if err := view.Scroll(gfx.ScrollEvent{X: point.X, Y: point.Y, DeltaY: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	after := visibleOptions()
	if slices.Equal(before, after) {
		t.Fatalf("wheel did not scroll the open group list: %v", before)
	}
}
