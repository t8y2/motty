package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"
)

func TestTabIconsSettingReachesStandaloneDocuments(t *testing.T) {
	state := newTestState(t, testOptions(t))
	other := newTestState(t, testOptions(t))
	file := &fileDocument{owner: state, cacheKey: "file", name: "config.txt"}
	note := &fileDocument{owner: state, cacheKey: "note", name: "Runbook", note: &noteWindow{}}
	foreign := &fileDocument{owner: other, cacheKey: "foreign", name: "Other owner"}
	manager := &fileWindowManager{documents: map[string]*fileDocument{"file": file, "note": note, "foreign": foreign}, order: []string{"file", "note", "foreign"}, active: "file"}
	page := ui.NewPage(ui.PageConfig{Tree: Tree(), Root: "test-document-icons", Theme: &state.theme, View: func() { manager.declareTabsSection(1000) }})
	var invalidator app.Invalidator
	view, err := headless.Open(app.Config{Invalidator: &invalidator, Width: 1000, Height: 100, Tree: Tree(), Paint: page.Paint}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	positions := func() map[string]float32 {
		t.Helper()
		invalidator.Invalidate()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		result := map[string]float32{}
		for _, text := range view.Snapshot().Texts {
			result[text.Value] = text.Bounds.X
		}
		for _, name := range []string{"config.txt", "Runbook", "Other owner"} {
			if _, ok := result[name]; !ok {
				t.Fatalf("missing tab %q", name)
			}
		}
		return result
	}
	shown := positions()
	state.Click(hitSettings)
	// Change the same setting the main window exposes; the already-open document
	// window must read it on its next frame, without reopening its documents.
	state.clickSettings(hitSettingsTabIcons)
	hidden := positions()
	for _, name := range []string{"config.txt", "Runbook"} {
		if delta := shown[name] - hidden[name]; delta != 27 {
			t.Fatalf("%s shifted by %v, want badge and gap (27)", name, delta)
		}
	}
	if hidden["Other owner"] != shown["Other owner"] {
		t.Fatal("setting leaked to a different document owner")
	}
	// A transfer is progress, not a decorative icon: it retains the badge slot.
	file.busy, note.busy = true, true
	busy := positions()
	for _, name := range []string{"config.txt", "Runbook"} {
		if busy[name] != shown[name] {
			t.Fatalf("%s lost its progress slot", name)
		}
	}
	file.busy, note.busy = false, false
	state.clickSettings(hitSettingsTabIcons)
	restored := positions()
	for name, x := range shown {
		if restored[name] != x {
			t.Fatalf("%s did not restore its icon space", name)
		}
	}
}
