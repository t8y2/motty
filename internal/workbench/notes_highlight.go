package workbench

import (
	"regexp"

	"github.com/vivaui/viva/components"
)

// Match whole inline constructs first so their contents are not reinterpreted
// as Markdown punctuation. Offsets remain bytes, as required by CodeEditor.
var noteMarkdownTokens = regexp.MustCompile(
	`\\.|` +
		`^ {0,3}(?:\x60{3,}.*|~{3,}.*|(?:-[ 	]*){3,}$|(?:\*[ 	]*){3,}$|(?:_[ 	]*){3,}$)|` +
		`^ {0,3}(?:#{1,6}(?:[ 	]+|$)|>+[ 	]*|[-+*][ 	]+|[0-9]+[.)][ 	]+)|` +
		`\x60+[^\x60]*\x60+|!?\[[^]\n]*\]\([^\n)]*\)|` +
		`\*\*[^*]+\*\*|__[^_]+__|~~[^~]+~~|\*[^*]+\*|_[^_]+_|\[[ xX]\]|\|`)

func (s *State) highlightNoteMarkdown(_ string, line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
	for _, span := range noteMarkdownTokens.FindAllStringIndex(line, -1) {
		token := line[span[0]:span[1]]
		if token[0] == '\\' {
			continue
		}
		shade := s.syntaxColors[components.CodeKeyword]
		switch token[0] {
		case '`':
			shade = s.syntaxColors[components.CodeString]
		case '[', '!':
			shade = s.syntaxColors[components.CodeKey]
		case '|':
			shade = s.markdownDivider
		}
		dst = append(dst, components.CodeEditorRun{Start: span[0], End: span[1], Color: shade})
	}
	return dst
}
