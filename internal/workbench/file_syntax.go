package workbench

import (
	"github.com/vivaui/viva/ui"
	"motty/internal/configformat"
	"motty/internal/i18n"
)

// fileFooterSingleRowMinWidth is the least width of the footer's content for
// one row to hold the encoding, line ending, indentation, language, wrap and
// view controls beside the save actions, in the longer of the catalogs. A
// narrower footer splits into two rows whatever state the document is in.
const fileFooterSingleRowMinWidth = float32(1040)

type documentSyntax struct {
	language string
	label    string
}

// Offer the languages supported by the file editor's highlighter, with one
// entry for each common language instead of one per filename extension.
var documentSyntaxChoices = []documentSyntax{
	{}, {"text", ""},
	{"c", "C"}, {"cs", "C#"}, {"cpp", "C++"}, {"diff", "Diff"},
	{"go", "Go"}, {"xml", "HTML / XML"}, {"ini", "INI"},
	{"java", "Java"}, {"js", "JavaScript"}, {"jsx", "JavaScript (JSX)"},
	{"json", "JSON"}, {"kt", "Kotlin"}, {"markdown", "Markdown"},
	{"php", "PHP"}, {"py", "Python"}, {"rs", "Rust"}, {"sh", "Shell"}, {"sql", "SQL"},
	{"swift", "Swift"}, {"toml", "TOML"}, {"ts", "TypeScript"},
	{"tsx", "TypeScript (TSX)"}, {"yaml", "YAML"},
}

func (d *fileDocument) syntaxLanguage() string {
	if d.edit.syntax.language != "" {
		return d.edit.syntax.language
	}
	return documentLanguage(d.name)
}

func (d *fileDocument) editingLanguage() string {
	if d.edit.syntax.language != "" {
		return d.edit.syntax.language
	}
	return editingLanguage(d.name)
}

func (d *fileDocument) applyDocumentLanguage(value string) {
	language := d.editingLanguage()
	d.edit.options = codeOptionsForLanguage(language, value)
	d.editor.SetCode(d.edit.options)
	d.edit.folds.setKind(configformat.DetectKind(language), value)
}

func (d *fileDocument) declareDocumentLanguage() {
	code := d.owner.messages.CodeEditor
	label := func(item documentSyntax) string {
		switch item.language {
		case "":
			return code.SyntaxAuto
		case "text":
			return code.SyntaxPlain
		}
		return item.label
	}
	width := float32(132)
	if d.owner.language == i18n.Russian {
		width = 168
	}
	ui.Key("syntax")
	if ui.Select(&d.edit.syntax, documentSyntaxChoices, label).
		Small().Label(code.SyntaxLanguage).Width(width).Shrink(0).ListMaxHeight(300).
		Disabled(d.busy || d.comparison.active).Changed() {
		ui.After(func() {
			d.applyDocumentLanguage(d.editor.String())
			d.invalidateWindows()
		})
	}
}
