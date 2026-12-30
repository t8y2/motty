//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/filecontent"
	"motty/internal/i18n"
)

func newSyntaxTestDocument(t *testing.T, name, source string) *fileDocument {
	t.Helper()
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	t.Cleanup(state.Close)
	return syntaxDocumentForState(t, state, name, source)
}

func syntaxDocumentForState(t *testing.T, state *State, name, source string) *fileDocument {
	t.Helper()
	d := &fileDocument{
		owner:     state,
		cacheKey:  "syntax:" + name,
		name:      name,
		location:  "/etc/motty/" + name,
		source:    state.messages.FileWindow.Local,
		previewMB: 10,
	}
	decoded, err := filecontent.Decode([]byte(source), "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	d.setText(decoded, nil)
	return d
}

type syntaxTestWindow struct {
	*headless.Session
	width, height int
}

func (w syntaxTestWindow) refresh(t *testing.T) {
	t.Helper()
	if err := w.Resize(w.width, w.height+1); err != nil {
		t.Fatal(err)
	}
	if err := w.Resize(w.width, w.height); err != nil {
		t.Fatal(err)
	}
	if err := w.Rest(); err != nil {
		t.Fatal(err)
	}
}

func openSyntaxTestWindow(t *testing.T, d *fileDocument, width, height int, scale float64) syntaxTestWindow {
	t.Helper()
	config := d.config()
	config.Width, config.Height = width, height
	view, err := headless.Open(config, nil, headless.Options{Scale: scale})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	window := syntaxTestWindow{Session: view, width: width, height: height}
	var field gfx.Rect
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitDocumentInput {
			field = hit.Bounds
			break
		}
	}
	if field.Width <= 0 {
		t.Fatal("missing document editor hit")
	}
	if err := view.Click(field.X+field.Width/2, field.Y+field.Height-8); err != nil {
		t.Fatal(err)
	}
	return window
}

func TestRussianEncodingFitsNarrowWebTab(t *testing.T) {
	d := newSyntaxTestDocument(t, "config.yaml", "key: value\n")
	d.owner.setLanguage(i18n.Russian)
	d.owner.options.OpenContentWindow = nil
	d.inMainTab = true
	const width = 220
	view := openSyntaxTestWindow(t, d, width, 640, 1)
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleCombobox && hit.Label == d.owner.messages.FileWindow.Encoding {
			if b := hit.Bounds; b.Width <= 0 || b.X < 0 || b.X+b.Width > width {
				t.Fatalf("encoding selector outside tab: %+v", b)
			}
			return
		}
	}
	t.Fatal("missing encoding selector")
}

func TestOpenDocumentFollowsLanguage(t *testing.T) {
	d := newSyntaxTestDocument(t, "config.yaml", "key: value\n")
	d.local = true
	d.owner.setLanguage(i18n.English)
	d.owner.fileWindows.documents = map[string]*fileDocument{d.cacheKey: d}
	view := openSyntaxTestWindow(t, d, 1000, 760, 1)
	d.pending = d.original
	d.apply(fileDocumentEvent{data: []byte(d.pending)})
	old := d.owner.messages.FileWindow.Saved
	d.owner.setLanguage(i18n.Russian)
	view.refresh(t)
	saved := false
	for _, line := range view.Snapshot().Texts {
		if line.Value == old {
			t.Fatalf("stale save notification: %q", old)
		}
		if line.Value == d.owner.messages.FileWindow.Saved {
			saved = true
		}
	}
	if !saved {
		t.Fatal("missing translated save notification")
	}
	if d.source != d.owner.messages.FileWindow.Local || strings.Contains(d.footerStatus(), "Ready") {
		t.Fatalf("stale document labels: %q, %q", d.source, d.footerStatus())
	}
	d.setText(filecontent.Text{}, filecontent.ErrChooseEncoding)
	d.owner.setLanguage(i18n.English)
	if got := d.footerStatus(); got != d.owner.messages.FileWindow.ChooseEncoding {
		t.Fatalf("encoding prompt after switch: %q", got)
	}
}

func TestEndpointWarningFollowsLanguage(t *testing.T) {
	d := newSyntaxTestDocument(t, "remote.yaml", "key: value\n")
	d.source = "server"
	d.owner.setLanguage(i18n.English)
	d.owner.fileWindows.documents = map[string]*fileDocument{d.cacheKey: d}
	view := openSyntaxTestWindow(t, d, 1000, 760, 1)
	d.markEndpointStale()
	view.refresh(t)
	for _, lang := range []i18n.Language{i18n.Russian, i18n.English} {
		old := d.owner.messages.FileWindow.EndpointStale
		d.owner.setLanguage(lang)
		view.refresh(t)
		want := d.owner.messages.FileWindow.EndpointStale
		var lines []string
		for _, line := range view.Snapshot().Texts {
			lines = append(lines, line.Value)
		}
		painted := strings.Join(lines, " ")
		if !strings.Contains(painted, want) || strings.Contains(painted, old) || !strings.Contains(d.footerStatus(), want) {
			t.Fatalf("%v: warning and footer must follow the catalog: %q, %q", lang, painted, d.footerStatus())
		}
	}
}

func TestDocumentSyntaxSelectionPreservesBufferUndoAndLivesInFooter(t *testing.T) {
	d := newSyntaxTestDocument(t, "config", "{\n  \"name\": \"motty\"\n}\n")
	d.location = "/etc/motty/config"

	view := openSyntaxTestWindow(t, d, 1000, 760, 1)
	d.editor.MoveTo(d.editor.RuneCount(), false)
	d.editor.Insert("\n")
	d.editor.SetSelection(text.Range{Start: 4, End: 10})
	beforeText := d.editor.String()
	beforeSel := d.editor.Selection()
	view.refresh(t)
	if d.syntaxLanguage() != "" {
		t.Fatalf("extensionless file syntax = %q, want empty", d.syntaxLanguage())
	}
	if d.canFormatConfig() {
		t.Fatal("extensionless file should not enable config formatting before selecting JSON")
	}

	var syntaxHit, pathHit, wrapHit gfx.Rect
	for _, hit := range view.Snapshot().Hits {
		switch {
		case hit.Role == gfx.RoleCombobox && hit.Label == d.owner.messages.CodeEditor.SyntaxLanguage:
			syntaxHit = hit.Bounds
		case hit.ID == hitDocumentPath:
			pathHit = hit.Bounds
		case hit.Label == d.owner.messages.CodeEditor.WrapOn:
			wrapHit = hit.Bounds
		}
	}
	if syntaxHit.Width <= 0 {
		t.Fatal("missing syntax selector in footer")
	}
	if pathHit.Width <= 0 || wrapHit.Width <= 0 {
		t.Fatalf("missing path (%+v) or wrap (%+v) hit", pathHit, wrapHit)
	}
	// Syntax selector belongs in the bottom status bar beside wrap, not the top path row.
	if syntaxHit.Y <= pathHit.Y+pathHit.Height {
		t.Fatalf("syntax selector (%+v) appeared in top path row (%+v)", syntaxHit, pathHit)
	}
	if diff := syntaxHit.Y + syntaxHit.Height/2 - (wrapHit.Y + wrapHit.Height/2); diff < -4 || diff > 4 {
		t.Fatalf("syntax selector (%+v) is not aligned on the status bar with wrap (%+v)", syntaxHit, wrapHit)
	}

	// Open the dropdown, scroll until JSON is visible, and click it.
	if err := view.Click(syntaxHit.X+syntaxHit.Width/2, syntaxHit.Y+syntaxHit.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if err := view.ClickLabel("JSON"); err == nil {
			break
		}
		if i == 11 {
			t.Fatal("could not reach JSON in syntax dropdown")
		}
		if err := view.ClickLabel("Scroll down"); err != nil {
			t.Fatalf("could not scroll syntax dropdown: %v", err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if d.syntaxLanguage() != "json" {
		t.Fatalf("syntax language = %q, want json", d.syntaxLanguage())
	}
	if !d.canFormatConfig() {
		t.Fatal("selecting JSON did not enable config formatting")
	}
	if runs := d.highlight(d.syntaxLanguage(), `  "name": "motty"`, nil); len(runs) == 0 {
		t.Fatal("selecting JSON did not enable JSON highlighting")
	}
	if d.editor.String() != beforeText || d.editor.Selection() != beforeSel || !d.editor.CanUndo() {
		t.Fatalf("switching syntax disturbed buffer/selection/undo: text=%q sel=%+v undo=%v", d.editor.String(), d.editor.Selection(), d.editor.CanUndo())
	}

	// Switch to Plain text and verify highlighting and auto-close turn off.
	d.edit.syntax = documentSyntax{language: "text"}
	d.applyDocumentLanguage(d.editor.String())
	if d.syntaxLanguage() != "text" {
		t.Fatalf("syntax language = %q, want text", d.syntaxLanguage())
	}
	if runs := d.highlight(d.syntaxLanguage(), `  "name": "motty"`, nil); len(runs) != 0 {
		t.Fatalf("plain text produced highlight runs: %+v", runs)
	}
	if d.edit.options.AutoClose || d.canFormatConfig() {
		t.Fatalf("plain text kept code options %+v or formatting", d.edit.options)
	}
}

func TestDocumentSyntaxSwitchPreservesFolds(t *testing.T) {
	yamlSrc := "server:\n  host: localhost\n  port: 8080\n"
	d := newSyntaxTestDocument(t, "config.yaml", yamlSrc)
	d.toggleFold(0)
	if !d.edit.folds.state.IsCollapsed(0) {
		t.Fatal("expected line 0 to collapse")
	}

	// Explicit YAML shares the same fold kind as Automatic for .yaml, keeping collapsed blocks.
	d.edit.syntax = documentSyntax{language: "yaml", label: "YAML"}
	d.applyDocumentLanguage(d.editor.String())
	if !d.edit.folds.state.IsCollapsed(0) {
		t.Fatal("switching Automatic -> YAML reset collapsed block")
	}

	// Switching back to Automatic also preserves collapsed blocks.
	d.edit.syntax = documentSyntax{}
	d.applyDocumentLanguage(d.editor.String())
	if !d.edit.folds.state.IsCollapsed(0) {
		t.Fatal("switching YAML -> Automatic reset collapsed block")
	}

	// Switching between two foldable config languages keeps matching folded headers.
	jsonSrc := "{\n  \"server\": {\n    \"host\": \"localhost\"\n  }\n}\n"
	jd := newSyntaxTestDocument(t, "config.json", jsonSrc)
	jd.toggleFold(1)
	if !jd.edit.folds.state.IsCollapsed(1) {
		t.Fatal("expected JSON line 1 to collapse")
	}
	jd.edit.syntax = documentSyntax{language: "yaml", label: "YAML"}
	jd.applyDocumentLanguage(jd.editor.String())
	if !jd.edit.folds.state.IsCollapsed(1) {
		t.Fatal("switching JSON -> YAML dropped compatible collapsed block on line 1")
	}

	// Switching to Plain text clears folds so lines cannot stay hidden without fold markers.
	jd.edit.syntax = documentSyntax{language: "text"}
	jd.applyDocumentLanguage(jd.editor.String())
	if jd.edit.folds.state.HasRanges() || jd.edit.folds.state.IsCollapsed(1) {
		t.Fatal("switching to Plain text left stale folds active")
	}
}

func TestDocumentSyntaxKotlinNamesUnified(t *testing.T) {
	for _, lang := range []string{"kt", "kts", "kotlin"} {
		rules := codeRulesFor(lang)
		if rules.comment != "//" || !rules.code {
			t.Fatalf("codeRulesFor(%q) = %+v, want // comment and code=true", lang, rules)
		}
		if runs := highlightCode(lang, "class App { fun run() = 1 } // ok", nil); len(runs) == 0 {
			t.Fatalf("highlightCode(%q) produced no runs", lang)
		}
	}
	d := newSyntaxTestDocument(t, "Main.kt", "class App {}\n")
	if d.syntaxLanguage() != "kt" {
		t.Fatalf("Main.kt syntaxLanguage = %q, want kt", d.syntaxLanguage())
	}
	if runs := d.highlight(d.syntaxLanguage(), "class App {}", nil); len(runs) == 0 {
		t.Fatal("Main.kt produced no highlight runs")
	}
}

func TestDocumentSyntaxHighlightsPHP(t *testing.T) {
	d := newSyntaxTestDocument(t, "index.php", "<?php\n$name = 'motty';\n")
	if d.syntaxLanguage() != "php" || d.editingLanguage() != "php" {
		t.Fatalf("index.php languages = %q / %q, want php", d.syntaxLanguage(), d.editingLanguage())
	}
	if runs := d.highlight("php", "$name = 'motty'; // greet", nil); len(runs) == 0 {
		t.Fatal("index.php produced no highlight runs")
	}
	foundChoice := false
	for _, choice := range documentSyntaxChoices {
		if choice.language == "php" && choice.label == "PHP" {
			foundChoice = true
			break
		}
	}
	if !foundChoice {
		t.Fatal("PHP is missing from the editor's syntax choices")
	}
	lines := []struct {
		line   string
		expect map[string]components.MarkdownCodeClass
	}{
		{"<?php", map[string]components.MarkdownCodeClass{"<?php": components.CodeKeyword}},
		{"$name = 'motty'; // greet", map[string]components.MarkdownCodeClass{
			"$name": components.CodeVariable, "'motty'": components.CodeString, "// greet": components.CodeComment,
		}},
		{"function hello($who) { return $who; }", map[string]components.MarkdownCodeClass{
			"function": components.CodeKeyword, "hello": components.CodeFunction, "return": components.CodeKeyword, "$who": components.CodeVariable,
		}},
		{"ECHO $name; # done", map[string]components.MarkdownCodeClass{
			"ECHO": components.CodeKeyword, "$name": components.CodeVariable, "# done": components.CodeComment,
		}},
		{"/* block */ $a = 1;", map[string]components.MarkdownCodeClass{
			"/* block */": components.CodeComment, "$a": components.CodeVariable, "1": components.CodeNumber,
		}},
		{"echo greet($name); ?>", map[string]components.MarkdownCodeClass{
			"echo": components.CodeKeyword, "greet": components.CodeFunction, "?>": components.CodeKeyword,
		}},
	}
	for _, tc := range lines {
		got := map[string]components.MarkdownCodeClass{}
		for _, run := range highlightCode("php", tc.line, nil) {
			got[tc.line[run.Start:run.End]] = run.Class
		}
		for token, class := range tc.expect {
			if got[token] != class {
				t.Errorf("highlight %q: %q class = %v, want %v (runs=%v)", tc.line, token, got[token], class, got)
			}
		}
	}
	for _, run := range highlightCode("php", "#[Attr]", nil) {
		if run.Class == components.CodeComment {
			t.Fatalf("PHP attribute %q was treated as a comment", "#[Attr]")
		}
	}
}

func TestDocumentSyntaxFooterFitsAtMinimumWidth(t *testing.T) {
	cases := []struct {
		name  string
		local bool
		src   string
		mdSrc bool
	}{
		{"config.yaml", false, "server:\n  host: localhost\n", false},
		{"README.md", false, "# Title\n\nBody\n", true},
		{"config.yaml", true, "server:\n  host: localhost\n", false},
	}
	for _, tc := range cases {
		for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
			owner := newTestState(t, freshOptions(t))
			owner.options.Invalidate = func() {}
			owner.setLanguage(language)
			for _, scale := range []float64{1, 1.5, 2} {
				for _, size := range []gfx.Size{{Width: fileWindowMinWidth, Height: fileWindowMinHeight}, {Width: 1000, Height: 760}} {
					d := syntaxDocumentForState(t, owner, tc.name, tc.src)
					d.local = tc.local
					d.location = "/etc/motty/" + tc.name
					if tc.mdSrc {
						d.markdown.mode = fileMarkdownSource
					}
					config := d.config()
					config.Width, config.Height = int(size.Width), int(size.Height)
					view, err := headless.Open(config, nil, headless.Options{Scale: scale})
					if err != nil {
						t.Fatal(err)
					}
					if err := view.Resize(int(size.Width), int(size.Height)); err != nil {
						t.Fatal(err)
					}
					if err := view.Rest(); err != nil {
						t.Fatal(err)
					}
					checkInside := func(label string, b gfx.Rect) {
						t.Helper()
						if b.X < 0 || b.Y < 0 || b.Width <= 0 || b.Height <= 0 || b.X+b.Width > size.Width+.01 || b.Y+b.Height > size.Height+.01 {
							t.Fatalf("%s local=%v lang=%v scale=%.1f size=%+v: %s escaped viewport: %+v", tc.name, tc.local, language, scale, size, label, b)
						}
					}
					var syntaxBounds gfx.Rect
					foundEncoding, foundWrap, foundReload, foundSave := false, false, false, false
					for _, hit := range view.Snapshot().Hits {
						switch {
						case hit.Role == gfx.RoleCombobox && hit.Label == d.owner.messages.CodeEditor.SyntaxLanguage:
							syntaxBounds = hit.Bounds
							checkInside("syntax", hit.Bounds)
						case hit.Role == gfx.RoleCombobox && hit.Label == d.owner.messages.FileWindow.Encoding:
							foundEncoding = true
							checkInside("encoding", hit.Bounds)
						case hit.Label == d.owner.messages.CodeEditor.WrapOn:
							foundWrap = true
							checkInside("wrap", hit.Bounds)
						case hit.Label == d.owner.messages.FileWindow.Reload:
							foundReload = true
							checkInside("reload", hit.Bounds)
						case hit.Label == d.owner.messages.FileWindow.Save:
							foundSave = true
							checkInside("save", hit.Bounds)
						}
					}
					if syntaxBounds.Width <= 0 || !foundEncoding || !foundWrap || !foundReload || !foundSave {
						t.Fatalf("%s local=%v lang=%v size=%+v: missing footer controls syntax=%v encoding=%v wrap=%v reload=%v save=%v",
							tc.name, tc.local, language, size, syntaxBounds.Width > 0, foundEncoding, foundWrap, foundReload, foundSave)
					}
					view.Close()
				}
			}
		}
	}
}

func TestDocumentFooterFitsAcrossWidthsAndStates(t *testing.T) {
	type footerState struct {
		name      string
		file      string
		src       string
		mode      fileMarkdownMode
		local     bool
		undecoded bool
	}
	states := []footerState{
		{name: "config", file: "config.yaml", src: "server:\n  host: localhost\n"},
		{name: "config-local", file: "config.yaml", src: "server:\n  host: localhost\n", local: true},
		{name: "markdown-source", file: "README.md", src: "# Title\n\nBody\n", mode: fileMarkdownSource},
		{name: "markdown-preview", file: "README.md", src: "# Title\n\nBody\n", mode: fileMarkdownPreview},
		{name: "undecoded", file: "config.yaml", src: "server:\n  host: localhost\n", undecoded: true},
	}
	widths := []float32{640, 700, 760, 800, 850, 900, 944, 950, 1000, 1040, 1060, 1080, 1100, 1300, 1464}
	const height = fileWindowMinHeight
	for _, state := range states {
		for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
			owner := newTestState(t, freshOptions(t))
			owner.options.Invalidate = func() {}
			owner.setLanguage(language)
			for _, scale := range []float64{1, 1.5, 2} {
				for _, width := range widths {
					d := syntaxDocumentForState(t, owner, state.file, state.src)
					d.local = state.local
					d.location = "/etc/motty/" + state.file
					if state.mode != 0 {
						d.markdown.mode = state.mode
					}
					if state.undecoded {
						d.ready = false
						d.format = filecontent.Format{}
						d.sourceFormat = filecontent.Format{}
						d.editor = text.Editor{}
						d.ui.code = components.CodeEditor{}
						d.status = &d.owner.messages.FileWindow.ChooseEncoding
					}
					config := d.config()
					config.Width, config.Height = int(width), height
					view, err := headless.Open(config, nil, headless.Options{Scale: scale})
					if err != nil {
						t.Fatal(err)
					}
					if err := view.Resize(int(width), height); err != nil {
						view.Close()
						t.Fatal(err)
					}
					if err := view.Rest(); err != nil {
						view.Close()
						t.Fatal(err)
					}
					found := map[string]bool{}
					seen := map[string]bool{}
					for _, hit := range view.Snapshot().Hits {
						if hit.Role == gfx.RoleCombobox {
							seen[hit.Label] = true
						}
						// Anything placed in the footer band must stay inside the
						// window: a clipped hit is a control the user cannot reach.
						if hit.Bounds.Y+hit.Bounds.Height < float32(height)-160 {
							continue
						}
						found[hit.Label] = true
						b := hit.Bounds
						if b.X < 0 || b.Y < 0 || b.Width <= 0 || b.Height <= 0 || b.X+b.Width > width+.01 || b.Y+b.Height > float32(height)+.01 {
							t.Errorf("%s lang=%v scale=%.1f width=%.0f: %s escaped viewport: %+v", state.name, language, scale, width, hit.Label, b)
						}
					}
					messages := d.owner.messages.FileWindow
					for _, label := range []string{messages.Encoding, messages.LineEnding, messages.Indentation} {
						if !seen[label] {
							t.Errorf("%s lang=%v scale=%.1f width=%.0f: footer missing %s select", state.name, language, scale, width, label)
						}
					}
					view.Close()
				}
			}
		}
	}
}

func TestDocumentFormatXMLShortcutAndUndo(t *testing.T) {
	const source = "<config><host>dev</host></config>"
	d := newSyntaxTestDocument(t, "settings.XML", source)
	d.foldOrFormatShortcut(gfx.KeyEvent{Target: hitDocumentInput, Text: "f", Modifiers: gfx.ModifierShift | gfx.ModifierAlt})
	if got := d.editor.String(); got != "<config>\n  <host>dev</host>\n</config>\n" {
		t.Fatalf("formatted XML = %q", got)
	}
	if !d.editor.Undo() || d.editor.String() != source {
		t.Fatal("one undo did not restore the original XML")
	}
	for _, name := range []string{"page.html", "icon.svg"} {
		if newSyntaxTestDocument(t, name, source).canFormatConfig() {
			t.Fatalf("shared syntax highlighting enabled XML formatting for %s", name)
		}
	}
}

func TestFileComparisonKeepsSyntaxColors(t *testing.T) {
	for _, tc := range []struct {
		name, left, right string
		comparisonColor   func(*State) gfx.Color
	}{
		{"config.yml", "# server comment", "# draft comment", func(state *State) gfx.Color {
			return state.pal.faint
		}},
		{"draft.md", "# server heading", "# draft heading", func(state *State) gfx.Color {
			rgb := state.pal.ansi[5]
			return gfx.RGB(rgb[0], rgb[1], rgb[2])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newSyntaxTestDocument(t, tc.name, tc.right)
			d.owner.setAppearance(appearanceLight)
			d.comparison.active = true
			d.comparison.result = components.DiffCodeLines(tc.left, tc.right)
			var canvas gfx.Canvas
			d.paintComparison(&canvas, gfx.Size{Width: 1120, Height: 720})
			want := tc.comparisonColor(d.owner)
			for _, line := range []string{tc.left, tc.right} {
				found := false
				for _, text := range canvas.Texts() {
					if text.Value != line {
						continue
					}
					runs := canvas.TextRuns(text)
					found = len(runs) != 0
					if found && runs[0].Color != want {
						t.Errorf("comparison %q uses %v, want original ink %v", line, runs[0].Color, want)
					}
					break
				}
				if !found {
					t.Errorf("comparison row %q has no syntax ink", line)
				}
			}
			bg := components.TextEntryRecipe(d.owner.theme, gfx.State{}).Fill
			runs := d.highlight(d.syntaxLanguage(), tc.right, nil)
			if len(runs) == 0 || inkContrast(runs[0].Color, bg) < 4.5 {
				t.Errorf("editor syntax %q is missing or lacks contrast: %+v", tc.right, runs)
			}
		})
	}
}
