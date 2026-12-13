package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/highlight"
)

func TestHighlightRulesExportAndImportKeepNamesPatternsAndOptions(t *testing.T) {
	_, options := newWorld(t)
	path := filepath.Join(t.TempDir(), "rules.JSON")
	options.SaveFile = func(picker app.SaveFileOptions) (string, error) {
		if picker.DefaultExtension != "json" || !strings.HasSuffix(picker.SuggestedName, ".json") {
			t.Fatalf("export picker = %+v, want JSON", picker)
		}
		return path, nil
	}
	state := newTestState(t, options)
	want := []highlightRule{
		{Name: "错误 | Errors", Pattern: `ERROR|FAIL\d+`, Regex: true, CaseSensitive: true, Color: highlight.RGB(0x12, 0xab, 0xef)},
		{Name: `引号 " 和反斜杠 \`, Pattern: " # comment-like | pattern\nwith a new line\t ", Color: highlight.Cyan, Off: true},
		{Pattern: "unnamed", Color: highlight.Green},
	}
	for _, rule := range want {
		state.addCustomHighlight(rule)
	}
	before := slices.Clone(state.highlighting.rules)
	state.Click(hitSettingsHighlightManage)
	state.Click(hitRuleManagerExport)
	if !reflect.DeepEqual(state.highlighting.rules, before) || state.modal != modalRuleManager {
		t.Fatal("export changed rules or closed their list")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entries []highlightFileRule
	if err := json.Unmarshal(data, &entries); err != nil || len(entries) != len(want) {
		t.Fatalf("export = %s, error = %v; want only the three custom rules", data, err)
	}
	if state.status != fmt.Sprintf(state.messages.Tools.HighlightExportResultFmt, len(want)) {
		t.Fatalf("export status = %q", state.status)
	}
	_, importedOptions := newWorld(t)
	importedOptions.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	imported := newTestState(t, importedOptions)
	importFromRuleList(imported)
	if got := customHighlights(imported); !reflect.DeepEqual(got, want) {
		t.Fatalf("imported rules = %+v, want %+v", got, want)
	}
	if len(imported.highlighting.rules) != len(defaultHighlightRules())+len(want) {
		t.Fatal("exported presets became custom duplicates")
	}
	restarted := newTestState(t, importedOptions)
	if got := customHighlights(restarted); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules after restart = %+v, want %+v", got, want)
	}
}

func TestNamedHighlightImportCleansNamesAndSkipsUnusableEntries(t *testing.T) {
	data := `[
		{"name":"  运维\n错误\t  ","pattern":"ERROR|FAIL","color":"#abc","regex":true,"case_sensitive":true,"off":true},
		{"name":"` + strings.Repeat("长", maxHighlightName) + `","pattern":"WARN","color":"yellow"},
		{"pattern":"[","color":"red","regex":true},
		{"pattern":"bad color","color":"purple"},
		{"pattern":"bad option","color":"red","off":"true"},
		{"color":"green"}, null, "not a rule"
	]`
	rules, skipped, err := parseHighlightRulesFile([]byte("\ufeff"+data), true)
	if err != nil || skipped != 6 || len(rules) != 2 {
		t.Fatalf("rules = %+v, skipped = %d, error = %v", rules, skipped, err)
	}
	if got := rules[0]; got.Name != "运维 错误" || got.Pattern != "ERROR|FAIL" || got.Color != highlight.RGB(0xaa, 0xbb, 0xcc) || !got.Regex || !got.CaseSensitive || !got.Off {
		t.Fatalf("first named rule = %+v", got)
	}
	if got := rules[1].Name; got != cleanHighlightName(strings.Repeat("长", maxHighlightName)) {
		t.Fatalf("long name = %q", got)
	}
	// A legacy regular expression may start with '[' and contain pipes. Its
	// meaning must not depend on whether it happens to resemble JSON.
	legacy, skipped, err := parseHighlightRulesFile([]byte("[ab]|c | red | regex case\n"), false)
	if err != nil || skipped != 0 || len(legacy) != 1 || legacy[0].Pattern != "[ab]|c" || !legacy[0].Regex || !legacy[0].CaseSensitive {
		t.Fatalf("legacy rules = %+v, skipped = %d, error = %v", legacy, skipped, err)
	}
}

func TestNamedHighlightImportSkipsDuplicatesBeforeCapacity(t *testing.T) {
	_, options := newWorld(t)
	path := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(path, []byte(`[
		{"name":"new name","pattern":"EXISTING","color":"blue"},
		{"name":"新增","pattern":"NEW","color":"green","off":true},
		{"name":"duplicate","pattern":"NEW","color":"red"}
	]`), 0o600); err != nil {
		t.Fatal(err)
	}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.addCustomHighlight(highlightRule{Name: "original", Pattern: "EXISTING", Color: highlight.Red})
	seedCustomHighlights(state, maxCustomHighlightRules-1)
	importFromRuleList(state)
	custom := customHighlights(state)
	if len(custom) != maxCustomHighlightRules || custom[0].Name != "original" || custom[0].Color != highlight.Red {
		t.Fatal("duplicate changed an existing rule or consumed capacity")
	}
	if got := custom[len(custom)-1]; got.Name != "新增" || got.Pattern != "NEW" || !got.Off {
		t.Fatalf("last available slot = %+v", got)
	}
	if want := fmt.Sprintf(state.messages.Tools.HighlightImportResultFmt, 1, 2); state.status != want {
		t.Fatalf("import result = %q, want %q", state.status, want)
	}
}

func TestMalformedHighlightJSONDoesNotImportPartialRules(t *testing.T) {
	for _, data := range []string{`[{"pattern":"ERROR","color":"red"},`, `{"pattern":"ERROR","color":"red"}`, `null`} {
		t.Run(data, func(t *testing.T) {
			_, options := newWorld(t)
			path := filepath.Join(t.TempDir(), "rules.json")
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
			state := newTestState(t, options)
			before := slices.Clone(state.highlighting.rules)
			importFromRuleList(state)
			if !reflect.DeepEqual(state.highlighting.rules, before) || !strings.Contains(state.status, state.messages.Tools.HighlightImportInvalidJSON) {
				t.Fatalf("malformed import changed rules or did not explain format: %q", state.status)
			}
		})
	}
}

func TestLargestHighlightExportFitsTheImportLimit(t *testing.T) {
	_, options := newWorld(t)
	path := filepath.Join(t.TempDir(), "rules.json")
	options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state := newTestState(t, options)
	for index := range maxCustomHighlightRules {
		// Each '<' is written as six bytes by encoding/json. Every pattern is
		// distinct, valid and at the maximum length accepted by the editor.
		pattern := fmt.Sprintf("%04d", index) + strings.Repeat("<", highlight.MaxPatternLength-4)
		state.addCustomHighlight(highlightRule{Name: strings.Repeat("<", maxHighlightName), Pattern: pattern, Color: highlight.Red})
	}
	state.exportHighlightRules()
	data, tooLarge, err := readHighlightRules(path)
	if err != nil || tooLarge {
		t.Fatalf("own export cannot be read: too large = %v, error = %v", tooLarge, err)
	}
	rules, skipped, err := parseHighlightRulesFile(data, true)
	if err != nil || skipped != 0 || len(rules) != maxCustomHighlightRules {
		t.Fatalf("own export lost rules: count = %d, skipped = %d, error = %v", len(rules), skipped, err)
	}
}

func TestHighlightExportCancellationAndFailuresDoNotChangeRules(t *testing.T) {
	for _, kind := range []string{"cancel", "empty", "picker failure", "write failure", "presets only"} {
		t.Run(kind, func(t *testing.T) {
			_, options := newWorld(t)
			calls := 0
			options.SaveFile = func(app.SaveFileOptions) (string, error) {
				calls++
				switch kind {
				case "cancel":
					return "", app.ErrCanceled
				case "empty":
					return "", nil
				case "picker failure":
					return "", errors.New("picker unavailable")
				case "write failure":
					return t.TempDir(), nil // an existing directory cannot become a file
				default:
					t.Fatal("presets alone opened the export picker")
					return "", nil
				}
			}
			state := newTestState(t, options)
			if kind != "presets only" {
				state.addCustomHighlight(highlightRule{Name: "Errors", Pattern: "ERROR", Color: highlight.Red})
			}
			before := slices.Clone(state.highlighting.rules)
			state.Click(hitSettingsHighlightManage)
			state.Click(hitRuleManagerExport)
			if !reflect.DeepEqual(state.highlighting.rules, before) || state.modal != modalRuleManager {
				t.Fatal("export changed rules or closed their list")
			}
			switch kind {
			case "cancel", "empty":
				if len(state.fileNotices.items) != 0 || calls != 1 {
					t.Fatal("cancelled export was not silent")
				}
			case "picker failure", "write failure":
				if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastError {
					t.Fatal("failed export did not show its error")
				}
			case "presets only":
				if calls != 0 || state.status != state.messages.Tools.HighlightExportNothing {
					t.Fatal("empty export did not explain that it only shares custom rules")
				}
			}
		})
	}
}
