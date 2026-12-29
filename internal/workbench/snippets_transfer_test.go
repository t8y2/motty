package workbench

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/snippetimport"
)

func TestImportSnippetsFromExchangeFile(t *testing.T) {
	_, options := newWorld(t)
	f8 := keymap.Chord{Key: gfx.KeyF8}
	seedSnippets(t, options, snippet{Name: "Existing", Command: "uptime", Run: true, Shortcut: f8})
	state := newTestState(t, options)
	path := filepath.Join(t.TempDir(), "snippets.json")
	data := `{
		"kind": "netcatty.snippets",
		"version": 3,
		"snippets": [
			{"label": "Duplicate", "command": "uptime"},
			{
				"label": "Tail logs",
				"command": "tail -f /var/log/syslog",
				"package": "Ops/Web",
				"noAutoRun": true,
				"multiLineRunMode": "lineDelay",
				"shortkey": "Ctrl + F1"
			},
			{"command": "echo hi\necho bye"},
			{"label": "Reboot", "command": "reboot", "shortkey": "F8"},
			{"label": "Script", "command": "console.log(1)", "kind": "script"}
		]
	}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state.importSnippets()

	if len(state.snippets.list) != 4 {
		t.Fatalf("snippets after import = %d, want 4", len(state.snippets.list))
	}
	tail := state.snippets.list[1]
	if tail.Name != "Tail logs" || tail.Command != "tail -f /var/log/syslog" || tail.Group != "Ops/Web" ||
		tail.Run || !tail.Lines {
		t.Fatalf("imported Tail logs = %+v", tail)
	}
	wantTailShortcut := keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyF1}
	if tail.Shortcut != wantTailShortcut {
		t.Fatalf("imported Tail logs shortcut = %+v, want %+v", tail.Shortcut, wantTailShortcut)
	}
	fallback := state.snippets.list[2]
	if fallback.Name != "echo hi" || fallback.Command != "echo hi\necho bye" || !fallback.Run || fallback.Lines {
		t.Fatalf("imported command without label = %+v", fallback)
	}
	// The chord F8 already belongs to Existing: the command still imports, unbound.
	reboot := state.snippets.list[3]
	if reboot.Name != "Reboot" || reboot.Command != "reboot" || reboot.Shortcut.Valid() {
		t.Fatalf("imported conflicting shortcut = %+v", reboot)
	}
	wantNotice := fmt.Sprintf(state.messages.Tools.SnippetImportResultFmt, 3, 2)
	foundNotice := false
	for _, notice := range state.fileNotices.items {
		if notice.kind == components.ToastWarning && notice.detail == wantNotice {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("import showed no result notice %q: %+v", wantNotice, state.fileNotices.items)
	}

	restarted := newTestState(t, options)
	if len(restarted.snippets.list) != 4 {
		t.Fatalf("snippets after restart = %d, want 4", len(restarted.snippets.list))
	}
	if got := restarted.snippets.list[snippetIndexByName(restarted, "Tail logs")].Group; got != "Ops/Web" {
		t.Fatalf("restarted group = %q, want Ops/Web", got)
	}
}

func TestImportSnippetsFromTextFile(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	path := filepath.Join(t.TempDir(), "commands.txt")
	data := "uptime\r\n\ntail -f /var/log/app.log\nuptime\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var requested app.OpenFileOptions
	state.options.OpenFiles = func(opts app.OpenFileOptions) ([]string, error) {
		requested = opts
		return []string{path}, nil
	}
	state.importSnippets()
	if len(requested.Filters) != 3 ||
		requested.Filters[0].Name != state.messages.Tools.SnippetJSONFilter || requested.Filters[0].Pattern != "*.json" ||
		requested.Filters[1].Name != state.messages.Tools.SnippetTextFilter || requested.Filters[1].Pattern != "*.txt" ||
		requested.Filters[2].Name != state.messages.Tools.SnippetXshellFilter || requested.Filters[2].Pattern != "*.qblx;*.qbl" {
		t.Fatalf("picker filters = %+v", requested.Filters)
	}
	if len(state.snippets.list) != 2 {
		t.Fatalf("snippets after text import = %d, want 2", len(state.snippets.list))
	}
	if first := state.snippets.list[0]; first.Name != "uptime" || first.Command != "uptime" || !first.Run {
		t.Fatalf("first text snippet = %+v", first)
	}
	if second := state.snippets.list[1]; second.Name != "tail -f /var/log/app.log" || second.Command != "tail -f /var/log/app.log" {
		t.Fatalf("second text snippet = %+v", second)
	}
	wantNotice := fmt.Sprintf(state.messages.Tools.SnippetImportResultFmt, 2, 1)
	foundNotice := false
	for _, notice := range state.fileNotices.items {
		if notice.detail == wantNotice {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("text import showed no notice %q: %+v", wantNotice, state.fileNotices.items)
	}
	// A JSON export saved with a .txt name is still read as an export.
	jsonPath := filepath.Join(t.TempDir(), "renamed.txt")
	if err := os.WriteFile(jsonPath, []byte(`{"format":"motty-snippets","version":1,"snippets":[{"name":"List","command":"ls"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{jsonPath}, nil }
	state.importSnippets()
	if got := snippetIndexByName(state, "List"); got < 0 || state.snippets.list[got].Command != "ls" {
		t.Fatalf("renamed JSON export was not imported: %+v", state.snippets.list)
	}
}

func TestImportSnippetsFromXshellArchive(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	qbl := "[Info]\r\nVersion=8.2\r\nCount=3\r\n[QuickButton]\r\n" +
		"Button_0_Name=List files\r\nButton_0_Type=1\r\nButton_0_Action=ls -l\\r\\n\r\n" +
		"Button_1_Name=Disk usage\r\nButton_1_Type=1\r\nButton_1_Action=df -h\r\n" +
		"Button_2_Name=Menu action\r\nButton_2_Type=0\r\nButton_2_Action=Copy\r\n"
	units := utf16.Encode([]rune(qbl))
	data := []byte{0xff, 0xfe}
	for _, unit := range units {
		data = append(data, byte(unit), byte(unit>>8))
	}
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create("/Ops/Web/commands.qbl")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "commands.qblx")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var requested app.OpenFileOptions
	state.options.OpenFiles = func(opts app.OpenFileOptions) ([]string, error) {
		requested = opts
		return []string{path}, nil
	}
	state.importSnippets()
	if len(requested.Filters) != 3 {
		t.Fatalf("picker filters = %+v", requested.Filters)
	}
	if len(state.snippets.list) != 2 {
		t.Fatalf("snippets after Xshell import = %+v, want 2", state.snippets.list)
	}
	listFiles := state.snippets.list[0]
	if listFiles.Name != "List files" || listFiles.Command != "ls -l" || listFiles.Group != "Ops/Web" || !listFiles.Run {
		t.Fatalf("imported List files = %+v", listFiles)
	}
	diskUsage := state.snippets.list[1]
	if diskUsage.Name != "Disk usage" || diskUsage.Command != "df -h" || diskUsage.Group != "Ops/Web" || diskUsage.Run {
		t.Fatalf("imported Disk usage = %+v", diskUsage)
	}
	wantNotice := fmt.Sprintf(state.messages.Tools.SnippetImportResultFmt, 2, 1)
	foundNotice := false
	for _, notice := range state.fileNotices.items {
		if notice.kind == components.ToastWarning && notice.detail == wantNotice {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("Xshell import showed no result notice %q: %+v", wantNotice, state.fileNotices.items)
	}
	restarted := newTestState(t, options)
	if got := restarted.snippets.list[snippetIndexByName(restarted, "List files")].Group; got != "Ops/Web" {
		t.Fatalf("restarted group = %q, want Ops/Web", got)
	}
}

func TestExportSnippetsRoundTrips(t *testing.T) {
	_, options := newWorld(t)
	chord := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'k'}
	seedSnippets(t, options,
		snippet{
			Name: "Tail logs", Command: "tail -f /var/log/syslog\nls", Group: "Ops/Web", BoundHost: "saved-host",
			Run: false, Lines: true, NoBarHint: true, Shortcut: chord, Icon: snippetIconServer,
		},
		snippet{Name: "Uptime", Command: "uptime", Run: true},
	)
	state := newTestState(t, options)
	path := filepath.Join(t.TempDir(), "motty-snippets.json")
	var saveOptions app.SaveFileOptions
	state.options.SaveFile = func(opts app.SaveFileOptions) (string, error) {
		saveOptions = opts
		return path, nil
	}
	state.exportSnippets()
	if saveOptions.SuggestedName != "motty-snippets.json" || saveOptions.DefaultExtension != "json" ||
		len(saveOptions.Filters) != 1 || saveOptions.Filters[0].Name != state.messages.Tools.SnippetJSONFilter {
		t.Fatalf("export picker = %+v", saveOptions)
	}
	exported, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), `"format": "motty-snippets"`) {
		t.Fatalf("export file missing format: %s", exported)
	}
	parsed, err := snippetimport.Parse(exported)
	if err != nil || len(parsed.Entries) != 2 {
		t.Fatalf("parse own export: %d entries, err = %v", len(parsed.Entries), err)
	}

	_, targetOptions := newWorld(t)
	target := newTestState(t, targetOptions)
	target.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	target.importSnippets()
	if len(target.snippets.list) != 2 {
		t.Fatalf("imported %d snippets, want 2", len(target.snippets.list))
	}
	if !slices.EqualFunc(target.snippets.list, state.snippets.list, snippetsSameContent) {
		t.Fatalf("round-trip snippets = %+v, want %+v", target.snippets.list, state.snippets.list)
	}
}

func TestImportSnippetsRejectsUnknownFileWithoutChanges(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options, snippet{Name: "Existing", Command: "uptime", Run: true})
	state := newTestState(t, options)
	path := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(path, []byte(`{"hosts": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state.importSnippets()
	if len(state.snippets.list) != 1 || state.snippets.list[0].Command != "uptime" {
		t.Fatalf("snippets changed after rejected file: %+v", state.snippets.list)
	}
	sawInvalid := false
	for _, notice := range state.fileNotices.items {
		if notice.detail == state.messages.Tools.SnippetImportInvalid {
			sawInvalid = true
		}
	}
	if !sawInvalid {
		t.Fatalf("rejected file showed no invalid notice: %+v", state.fileNotices.items)
	}
}

func TestSnippetTransferMenuOffersImportAndExport(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options, snippet{Name: "Existing", Command: "uptime", Run: true})
	state := newTestState(t, options)
	state.activeSection = sectionSnippets
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1400, Height: 900, Tree: Tree(),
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
	var transfer gfx.Hit
	found := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitSnippetTransfer {
			transfer, found = hit, true
			break
		}
	}
	if !found {
		t.Fatal("the snippets transfer button is not on screen")
	}
	if err := view.Click(transfer.Bounds.X+transfer.Bounds.Width/2, transfer.Bounds.Y+transfer.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	texts := strings.Join(view.Texts(), "\n")
	for _, label := range []string{state.messages.Tools.SnippetImportMenu, state.messages.Tools.SnippetExportMenu} {
		if !strings.Contains(texts, label) {
			t.Fatalf("menu label %q missing from texts:\n%s", label, texts)
		}
	}
}

func TestSnippetNoteExchangeAndRestart(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	parsed, err := snippetimport.Parse([]byte(`{"format":"motty-snippets","version":1,"snippets":[
		{"name":"Clock","command":"date","note":"用途\n来源 {{docs}}"},
		{"name":"Legacy","command":"uptime"},
		{"name":"Duplicate","command":"date","note":"different note"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if added, skipped := state.applySnippetImport(parsed); added != 2 || skipped != 1 {
		t.Fatalf("imported %d, skipped %d", added, skipped)
	}
	reopened := newTestState(t, options)
	path := filepath.Join(t.TempDir(), "motty-snippets.json")
	reopened.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	reopened.exportSnippets()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte(`"note"`)) != 1 || !bytes.Contains(data, []byte(`"note": "用途\n来源 {{docs}}"`)) {
		t.Fatalf("lost note or added one to a legacy entry: %s", data)
	}
}
