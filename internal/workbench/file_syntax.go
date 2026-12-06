package workbench

import (
	"github.com/vivaui/viva/ui"
	"motty/internal/configformat"
)

type documentSyntax struct {
	language string
	label    string
}

// Offer the languages supported by the file editor's line highlighter, with one
// entry for each common language instead of one per filename extension.
var documentSyntaxChoices = []documentSyntax{
	{}, {"text", ""},
	{"c", "C"}, {"cs", "C#"}, {"cpp", "C++"}, {"diff", "Diff"},
	{"go", "Go"}, {"xml", "HTML / XML"}, {"ini", "INI"},
	{"java", "Java"}, {"js", "JavaScript"}, {"jsx", "JavaScript (JSX)"},
	{"json", "JSON"}, {"kotlin", "Kotlin"}, {"py", "Python"}, {"rs", "Rust"},
	{"sh", "Shell"}, {"sql", "SQL"}, {"swift", "Swift"}, {"toml", "TOML"},
	{"ts", "TypeScript"}, {"tsx", "TypeScript (TSX)"}, {"yaml", "YAML"},
}

func (d *fileDocument) syntaxLanguage() string {
	if d.edit.syntax.language != "" {
		return d.edit.syntax.language
	}
	return documentLanguage(d.name)
}

func (d *fileDocument) applyDocumentLanguage(value string) {
	language := d.edit.syntax.language
	if language == "" {
		language = editingLanguage(d.name)
	} else if language == "kotlin" {
		// The highlighter uses the full name, while the editing rules use .kt.
		language = "kt"
	}
	d.edit.options = codeOptionsForLanguage(language, value)
	d.editor.SetCode(d.edit.options)
	d.edit.folds.reset(configformat.DetectKind(language))
}

func (d *fileDocument) declareDocumentLanguage(c ui.C) {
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
	if ui.Select(c, &d.edit.syntax, documentSyntaxChoices, label).
		Label(code.SyntaxLanguage).Width(154).Height(28).Shrink(0).ListMaxHeight(300).Disabled(d.busy).Changed() {
		c.After(func() {
			d.applyDocumentLanguage(d.editor.String())
			d.invalidateWindows()
		})
	}
}
