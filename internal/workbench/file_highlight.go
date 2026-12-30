package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func (d *fileDocument) highlight(language, line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
	if language == "markdown" {
		return d.owner.highlightNoteMarkdown(language, line, dst)
	}
	d.ui.marks = highlightCode(language, line, d.ui.marks[:0])
	colors := d.owner.codeColors()
	for _, run := range d.ui.marks {
		if int(run.Class) < len(colors) {
			dst = append(dst, components.CodeEditorRun{Start: run.Start, End: run.End, Color: colors[run.Class]})
		}
	}
	return dst
}

func highlightXML(line string, dst []components.MarkdownCodeRun) []components.MarkdownCodeRun {
	inside := false
	for i := 0; i < len(line); {
		if strings.HasPrefix(line[i:], "<!--") {
			end := len(line)
			if n := strings.Index(line[i+4:], "-->"); n >= 0 {
				end = i + 4 + n + 3
			}
			dst = append(dst, components.MarkdownCodeRun{Start: i, End: end, Class: components.CodeComment})
			i = end
			continue
		}
		if line[i] == '<' {
			start := i
			i++
			for i < len(line) && (line[i] == '/' || line[i] == '?' || line[i] == '!') {
				i++
			}
			for i < len(line) && line[i] != ' ' && line[i] != '\t' && line[i] != '>' {
				i++
			}
			dst = append(dst, components.MarkdownCodeRun{Start: start, End: i, Class: components.CodeKeyword})
			inside = true
			continue
		}
		if inside && (line[i] == '\'' || line[i] == '"') {
			end := stringEnd(line, i)
			dst = append(dst, components.MarkdownCodeRun{Start: i, End: end, Class: components.CodeString})
			i = end
			continue
		}
		if line[i] == '>' {
			inside = false
			i++
			continue
		}
		if inside && (isCodeLetter(line[i]) || line[i] == '_') {
			start := i
			for i < len(line) && isCodeWord(line[i], "-:") {
				i++
			}
			if strings.HasPrefix(strings.TrimLeft(line[i:], " \t"), "=") {
				dst = append(dst, components.MarkdownCodeRun{Start: start, End: i, Class: components.CodeKey})
			}
			continue
		}
		i++
	}
	return dst
}

func (s *State) codeColors() [components.MarkdownCodeClasses]gfx.Color {
	return s.syntaxColors
}

// Build the editor palette once per theme change, outside the per-line
// highlight callback. The editor paints a text entry over the workspace.
func (s *State) rebuildSyntaxColors() {
	bg := components.TextEntryRecipe(s.theme, gfx.State{}).Fill
	s.syntaxColors = s.buildSyntaxColors(bg)
	s.markdownDivider = syntaxInk(s.pal.muted, bg)
	s.previewColors = s.buildSyntaxColors(components.MarkdownLookFor(s.theme).CodeFill)
	// Assistant replies and release notes paint code on the terminal fill.
	s.panelCodeColors = s.buildSyntaxColors(s.pal.terminal)
}

func (s *State) buildSyntaxColors(bg gfx.Color) [components.MarkdownCodeClasses]gfx.Color {
	ansi := func(index int) gfx.Color {
		c := s.pal.ansi[index]
		return syntaxInk(gfx.RGB(c[0], c[1], c[2]), bg)
	}
	return [components.MarkdownCodeClasses]gfx.Color{
		components.CodeComment: syntaxInk(s.pal.faint, bg),
		components.CodeString:  ansi(2), components.CodeNumber: ansi(3),
		components.CodeKeyword: ansi(5), components.CodeFunction: ansi(4),
		components.CodeVariable: ansi(6), components.CodeFlag: ansi(6),
		components.CodeKey: ansi(4), components.CodeAdded: ansi(2), components.CodeRemoved: ansi(1),
	}
}

// Leave readable colors alone. Otherwise mix in just enough white or
// black to reach normal text contrast on the editor background.
func syntaxInk(ink, bg gfx.Color) gfx.Color {
	const minimum = 4.5
	if inkContrast(ink, bg) >= minimum {
		return ink
	}
	end := gfx.RGB(255, 255, 255)
	if inkContrast(end, bg) < minimum {
		end = gfx.RGB(0, 0, 0)
	}
	lo, hi := float32(0), float32(1)
	for range 8 {
		mid := (lo + hi) / 2
		if inkContrast(mixColor(ink, end, mid), bg) >= minimum {
			hi = mid
		} else {
			lo = mid
		}
	}
	return mixColor(ink, end, hi)
}
