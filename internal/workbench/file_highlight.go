package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func (d *fileDocument) highlight(language, line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
	return d.ui.highlightSyntax(language, line, dst, &d.owner.syntaxColors, d.owner.markdownDivider)
}

func (d *fileDocument) highlightComparison(language, line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
	return d.comparison.ui.highlightSyntax(language, line, dst, &d.owner.comparisonColors, d.owner.pal.muted)
}

func (view *fileDocumentUI) highlightSyntax(language, line string, dst []components.CodeEditorRun, colors *[components.MarkdownCodeClasses]gfx.Color, divider gfx.Color) []components.CodeEditorRun {
	if language == "markdown" {
		return highlightMarkdownSource(line, dst, colors, divider)
	}
	view.marks = highlightCode(language, line, view.marks[:0])
	for _, run := range view.marks {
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

// Build the syntax palettes once per theme change, outside the per-line
// highlight callbacks. The editor paints a text entry over the workspace.
func (s *State) rebuildSyntaxColors() {
	bg := components.TextEntryRecipe(s.theme, gfx.State{}).Fill
	// Save comparisons keep the theme's syntax colors over the diff row tints.
	s.comparisonColors = s.baseSyntaxColors()
	s.syntaxColors = syntaxColorsOn(s.comparisonColors, bg)
	s.markdownDivider = syntaxInk(s.pal.muted, bg)
	s.previewColors = syntaxColorsOn(s.comparisonColors, components.MarkdownLookFor(s.theme).CodeFill)
	// Assistant replies and release notes paint code on the terminal fill.
	s.panelCodeColors = syntaxColorsOn(s.comparisonColors, s.pal.terminal)
}

func (s *State) baseSyntaxColors() [components.MarkdownCodeClasses]gfx.Color {
	ansi := func(index int) gfx.Color {
		c := s.pal.ansi[index]
		return gfx.RGB(c[0], c[1], c[2])
	}
	return [components.MarkdownCodeClasses]gfx.Color{
		components.CodeComment: s.pal.faint,
		components.CodeString:  ansi(2), components.CodeNumber: ansi(3),
		components.CodeKeyword: ansi(5), components.CodeFunction: ansi(4),
		components.CodeVariable: ansi(6), components.CodeFlag: ansi(6),
		components.CodeKey: ansi(4), components.CodeAdded: ansi(2), components.CodeRemoved: ansi(1),
	}
}

func syntaxColorsOn(colors [components.MarkdownCodeClasses]gfx.Color, background gfx.Color) [components.MarkdownCodeClasses]gfx.Color {
	for class := components.CodeComment; class < components.MarkdownCodeClasses; class++ {
		colors[class] = syntaxInk(colors[class], background)
	}
	return colors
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
