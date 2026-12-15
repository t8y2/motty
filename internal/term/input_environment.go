package term

import (
	"strconv"
	"strings"
)

// InputEnvironment is a current-shell report, never an instruction to change it.
type InputEnvironment struct {
	Charset string // utf8, other, unknown
	Locale  string // an installed, verified UTF-8 candidate, or empty
}

func (t *Terminal) SetInputEnvironment(fn func(InputEnvironment)) { t.inputEnvironmentFn = fn }

func (t *Terminal) inputEnvironmentReport(text []byte) {
	if t.promptToken == "" || t.inputEnvironmentFn == nil || len(text) > 400 {
		return
	}
	parts := strings.Split(string(text), ";")
	if len(parts) != 4 || parts[0] != "motty-input" || parts[1] != t.promptToken {
		return
	}
	if parts[2] != "utf8" && parts[2] != "other" && parts[2] != "unknown" {
		return
	}
	if len(parts[3]) > 128 {
		return
	}
	for _, r := range parts[3] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.@-", r)) {
			return
		}
	}
	t.inputEnvironmentFn(InputEnvironment{Charset: parts[2], Locale: parts[3]})
}

// ShellSuggestionColor is the foreground color reported by the shell integration.
func (t *Terminal) ShellSuggestionColor() Color { return t.shellSuggestionColor }

// GreySuggestion reports whether cell is drawn the way shells draw an inline
// suggestion in their default style (fish, zsh-autosuggestions): dim, bright
// black or a plain grey.
func GreySuggestion(cell Cell) bool {
	if cell.Attr&Dim != 0 {
		return true
	}
	switch cell.FG.Kind() {
	case PaletteColor:
		index := cell.FG.Index()
		return index == 8 || index >= 232
	case TrueColor:
		red, green, blue := cell.FG.Components()
		return red == green && green == blue && red > 0x30 && red < 0xb0
	}
	return false
}

// IsSuggestionCell reports whether cell belongs to the shell's inline
// suggestion: the default grey style or the foreground color the owning shell
// reported for its suggestion.
func (t *Terminal) IsSuggestionCell(cell Cell) bool {
	if GreySuggestion(cell) {
		return true
	}
	return t.shellSuggestionColor != 0 && cell.FG == t.shellSuggestionColor
}

func (t *Terminal) shellSuggestionColorReport(text []byte) {
	const prefix = "motty-suggestion;"
	if t.promptToken == "" || !strings.HasPrefix(string(text), prefix) {
		return
	}
	token, color, ok := strings.Cut(string(text[len(prefix):]), ";")
	if !ok || token != t.promptToken {
		return
	}
	// A report with no color, or with a value this version cannot parse,
	// clears the previous color so a stale one is never kept.
	var reported Color
	switch {
	case len(color) == 7 && color[0] == '#':
		if rgb, err := strconv.ParseUint(color[1:], 16, 24); err == nil {
			reported = RGB(uint8(rgb>>16), uint8(rgb>>8), uint8(rgb))
		}
	case len(color) >= 1 && len(color) <= 3:
		if index, err := strconv.ParseUint(color, 10, 8); err == nil {
			reported = Indexed(uint8(index))
		}
	}
	t.shellSuggestionColor = reported
}
