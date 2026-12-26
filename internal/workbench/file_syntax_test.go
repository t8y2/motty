//go:build darwin || windows || linux

package workbench

import (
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

func TestDocumentSyntaxPHPHighlighting(t *testing.T) {
	runClasses := func(line string) map[string]components.MarkdownCodeClass {
		t.Helper()
		runs := highlightCode("php", line, nil)
		got := make(map[string]components.MarkdownCodeClass, len(runs))
		for _, r := range runs {
			got[line[r.Start:r.End]] = r.Class
		}
		return got
	}

	assertClass := func(line, token string, want components.MarkdownCodeClass) {
		t.Helper()
		got := runClasses(line)
		if class, ok := got[token]; !ok || class != want {
			t.Fatalf("highlightCode(php, %q): token %q got (%v, ok=%v), want %v; all=%v", line, token, class, ok, want, got)
		}
	}

	assertClass("<?php echo $name; ?>", "<?php", components.CodeKeyword)
	assertClass("<?php echo $name; ?>", "echo", components.CodeKeyword)
	assertClass("<?php echo $name; ?>", "$name", components.CodeVariable)
	assertClass("<?php echo $name; ?>", "?>", components.CodeKeyword)
	assertClass("<?PHP", "<?PHP", components.CodeKeyword)
	assertClass("<?= $user->greet('https://example.com') ?>", "<?=", components.CodeKeyword)
	assertClass("<?= $user->greet('https://example.com') ?>", "$user", components.CodeVariable)
	assertClass("<?= $user->greet('https://example.com') ?>", "greet", components.CodeFunction)
	assertClass("<?= $user->greet('https://example.com') ?>", "'https://example.com'", components.CodeString)
	assertClass("<? $flag = TRUE; $n = 42;", "<?", components.CodeKeyword)
	assertClass("<? $flag = TRUE; $n = 42;", "TRUE", components.CodeKeyword)
	assertClass("<? $flag = TRUE; $n = 42;", "42", components.CodeNumber)
	assertClass("  # hash comment", "# hash comment", components.CodeComment)
	assertClass("  // slash comment", "// slash comment", components.CodeComment)
	assertClass("  /* block */ $x = 1;", "/* block */", components.CodeComment)
	assertClass("  /* block */ $x = 1;", "$x", components.CodeVariable)
	assertClass("#[Route('/api')]", "Route", components.CodeFunction)
	assertClass("#[Route('/api')]", "'/api'", components.CodeString)
	if got := runClasses("#[Route('/api')]"); got["#[Route('/api')]"] == components.CodeComment {
		t.Fatalf("PHP 8 attribute was highlighted as a comment: %v", got)
	}
	if got := runClasses("<?xml version=\"1.0\"?>"); len(got) != 0 {
		t.Fatalf("XML declaration produced highlight runs: %v", got)
	}
	if got := runClasses("<?xml version=\"1.0\"?> <?php echo $x; ?>"); got["<?php"] != components.CodeKeyword || got["$x"] != components.CodeVariable || got["?>"] != components.CodeKeyword || len(got) != 4 {
		t.Fatalf("PHP after XML declaration got unexpected runs: %v", got)
	}
	if got := runClasses("$x = $y - 1;"); len(got) != 3 {
		t.Fatalf("unexpected PHP runs (flags/commands must not apply): %v", got)
	}

	d := newSyntaxTestDocument(t, "index.php", "<?php\n$greeting = 'hello';\necho $greeting;\n")
	if d.syntaxLanguage() != "php" {
		t.Fatalf("index.php syntaxLanguage = %q, want php", d.syntaxLanguage())
	}
	if runs := d.highlight(d.syntaxLanguage(), "echo $greeting;", nil); len(runs) == 0 {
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
		t.Fatal("documentSyntaxChoices missing PHP entry")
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
		for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
			for _, scale := range []float64{1, 1.5, 2} {
				for _, size := range []gfx.Size{{Width: fileWindowMinWidth, Height: fileWindowMinHeight}, {Width: 1000, Height: 760}} {
					d := newSyntaxTestDocument(t, tc.name, tc.src)
					d.owner.setLanguage(language)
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
	widths := []float32{640, 700, 760, 800, 850, 900, 950, 1000, 1040, 1060, 1080, 1100, 1300}
	const height = fileWindowMinHeight
	for _, state := range states {
		for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
			for _, scale := range []float64{1, 1.5, 2} {
				for _, width := range widths {
					d := newSyntaxTestDocument(t, state.file, state.src)
					d.owner.setLanguage(language)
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
						d.status = d.owner.messages.FileWindow.ChooseEncoding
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
