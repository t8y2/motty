// Package highlight finds the words in a line of terminal text that deserve a
// color: errors, warnings, addresses, and whatever the user asked for. It knows
// nothing of cells or palettes; it marks bytes of a line with a Color, which the
// terminal resolves through its scheme when the color is a named one, or draws
// as the explicit value the rule holds.
package highlight

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Color is the color a rule gives its text: one of the colors a terminal scheme
// names, or an explicit RGB value the user chose. The zero Color marks nothing.
type Color uint32

const (
	None Color = iota
	Red
	Green
	Yellow
	Blue
	Magenta
	Cyan
	namedColorCount
)

// customColor marks a Color as explicit RGB channels rather than a named one. A
// named color is below namedColorCount, so the bit tells them apart.
const customColor Color = 1 << 24

// RGB is the color of eight-bit red, green and blue channels.
func RGB(red, green, blue uint8) Color {
	return customColor | Color(red)<<16 | Color(green)<<8 | Color(blue)
}

// IsCustom reports whether the color is explicit RGB rather than one of the
// terminal scheme's named colors.
func (color Color) IsCustom() bool { return color&customColor != 0 }

// Channels is the eight-bit red, green and blue of an explicit color.
func (color Color) Channels() (red, green, blue uint8) {
	return uint8(color >> 16), uint8(color >> 8), uint8(color)
}

// valid reports whether the value names a color a rule can use: one of the
// named ones or an explicit RGB value. The zero value and bits beyond the RGB
// channels are refused.
func (color Color) valid() bool {
	if color == None {
		return false
	}
	if color.IsCustom() {
		return color&0xFF000000 == customColor
	}
	return color < namedColorCount
}

// ANSI is the index in the terminal's sixteen named colors that a named color
// uses: the bright variants, which every scheme keeps legible on its background.
// An explicit color, and None, have no index.
func (color Color) ANSI() int {
	if color == None || color >= namedColorCount {
		return -1
	}
	return 8 + int(color)
}

// Name is the color's word in a saved file: a named color's word, or its
// #rrggbb form when it is explicit.
func (color Color) Name() string {
	switch color {
	case Red:
		return "red"
	case Green:
		return "green"
	case Yellow:
		return "yellow"
	case Blue:
		return "blue"
	case Magenta:
		return "magenta"
	case Cyan:
		return "cyan"
	}
	if color.IsCustom() {
		red, green, blue := color.Channels()
		return fmt.Sprintf("#%02x%02x%02x", red, green, blue)
	}
	return ""
}

// ColorFromName reads a saved color, or None for one it does not know. A named
// color is its word in any case; an explicit one is #rgb or #rrggbb.
func ColorFromName(name string) Color {
	name = strings.ToLower(strings.TrimSpace(name))
	for color := Red; color < namedColorCount; color++ {
		if color.Name() == name {
			return color
		}
	}
	return colorFromHex(name)
}

// colorFromHex reads #rgb or #rrggbb, with the channels an eight-bit color has.
func colorFromHex(value string) Color {
	if len(value) == 0 || value[0] != '#' {
		return None
	}
	digits, short := value[1:], false
	switch len(digits) {
	case 3:
		short = true
	case 6:
	default:
		return None
	}
	var channels [3]uint8
	for index := range channels {
		var text string
		if short {
			text = strings.Repeat(digits[index:index+1], 2)
		} else {
			text = digits[index*2 : index*2+2]
		}
		channel, err := strconv.ParseUint(text, 16, 8)
		if err != nil {
			return None
		}
		channels[index] = uint8(channel)
	}
	return RGB(channels[0], channels[1], channels[2])
}

// Colors lists the named colors a rule may use, in the order a chooser shows
// them.
func Colors() []Color { return []Color{Red, Yellow, Green, Cyan, Blue, Magenta} }

// MaxRules bounds how many rules a set takes, and MaxPatternLength how long one
// pattern is. Go's expressions match in time linear in the line, so the bound is
// only a guard against a damaged state file compiling an absurd expression at
// startup; it is generous enough for the rules terminals export, which commonly
// run to a few hundred bytes.
const (
	MaxRules         = 64
	MaxPatternLength = 4096
)

// Rule is what the user wrote: text to find, and the color to give it.
type Rule struct {
	// Pattern is literal text, or a regular expression when Regex is set.
	Pattern       string
	Regex         bool
	CaseSensitive bool
	Color         Color

	// fast, when set by a preset, holds the matcher the package can run instead
	// of the expression. User rules never set it, so their behavior is always the
	// compiled expression.
	fast *fastMatcher
}

// fastMatcher matches a preset without regular expressions on ASCII lines:
// words are literal alternatives between word boundaries, and a shape is one of
// the hand-written scanners of shapes.go. Each reproduces its rule's expression
// byte for byte, which the tests check against the expressions.
type fastMatcher struct {
	words      []string
	levelCount int // number of leading words that also match as bracketed tags
	shape      shape
}

// ErrEmptyPattern and ErrNoColor say what is missing from a rule.
var (
	ErrEmptyPattern = errors.New("highlight: the rule has no text")
	ErrNoColor      = errors.New("highlight: the rule has no color")
	ErrTooLong      = errors.New("highlight: the pattern is too long")
)

func (rule Rule) expression() (*regexp.Regexp, error) {
	switch {
	case rule.Pattern == "":
		return nil, ErrEmptyPattern
	case len(rule.Pattern) > MaxPatternLength:
		return nil, ErrTooLong
	case !rule.Color.valid():
		return nil, ErrNoColor
	}
	pattern := rule.Pattern
	if !rule.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !rule.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	expression, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	if expression.MatchString("") {
		return nil, ErrEmptyPattern // it would match everywhere and color nothing useful
	}
	return expression, nil
}

// Validate reports why a rule cannot be used. Go's regular expressions run in
// time linear in the line, so a valid one is always safe.
func Validate(rule Rule) error {
	_, err := rule.expression()
	return err
}

type compiled struct {
	// expression is the fallback, and the only matcher of a user rule.
	expression *regexp.Regexp
	// words and shape are the fast matcher of a preset.
	words []wordMatch
	shape shape
	color Color
}

// Set is a compiled list of rules. A nil Set marks nothing.
type Set struct {
	rules            []compiled
	paddingSensitive bool
}

// Compile builds a set from rules in priority order: where two rules match the
// same text, the earlier one colors it. A rule that cannot be compiled is
// skipped, and at most MaxRules are used.
func Compile(rules []Rule) *Set {
	set := &Set{}
	for _, rule := range rules {
		if len(set.rules) == MaxRules {
			break
		}
		expression, err := rule.expression()
		if err != nil {
			continue
		}
		if rule.fast != nil && (len(rule.fast.words) > 0 || rule.fast.shape != shapeNone) {
			var words []wordMatch
			if len(rule.fast.words) > 0 {
				words = make([]wordMatch, len(rule.fast.words))
				for index, word := range rule.fast.words {
					words[index] = wordMatch{text: []byte(word), level: index < rule.fast.levelCount}
				}
			}
			set.rules = append(set.rules, compiled{expression: expression, words: words, shape: rule.fast.shape, color: rule.Color})
			continue
		}
		set.rules = append(set.rules, compiled{expression: expression, color: rule.Color})
		set.paddingSensitive = true
	}
	return set
}

// Empty reports whether the set can mark anything.
func (set *Set) Empty() bool { return set == nil || len(set.rules) == 0 }

// PaddingSensitive reports whether changing trailing spaces can change a
// match. Builtin whole-word and address rules are independent of padding;
// user rules may count spaces or anchor a match at the end of the row.
func (set *Set) PaddingSensitive() bool { return set != nil && set.paddingSensitive }

// Mark colors the bytes of line that a rule matches: marks[i] is the color of
// line[i]. It reports whether it marked anything. Bytes another rule already
// marked keep their color. marks must be as long as line and zeroed.
func (set *Set) Mark(line []byte, marks []Color) bool {
	if set.Empty() || len(line) == 0 {
		return false
	}
	// The fast matcher is exact only on ASCII text: the expressions fold case
	// with (?i), whose Unicode folding a byte-wise lowercase would not copy. A
	// line with any other byte takes the expressions, so the result is the same
	// either way.
	var lower [fastLineLimit]byte
	fast := len(line) <= len(lower)
	if fast {
		for index, value := range line {
			if value >= 0x80 {
				fast = false
				break
			}
			lower[index] = lowerASCII(value)
		}
	}
	any := false
	for _, rule := range set.rules {
		switch {
		case fast && rule.shape != shapeNone:
			any = markShape(rule.shape, line, marks, rule.color) || any
		case fast && rule.words != nil:
			any = markWords(lower[:len(line)], marks, rule.words, rule.color) || any
		default:
			any = markExpression(rule.expression, line, marks, rule.color) || any
		}
	}
	return any
}

// fastLineLimit bounds the line a fast matcher copies to lower case on its
// stack. A longer line falls back to the expressions; terminal rows are far
// shorter, so the fallback stays cold.
const fastLineLimit = 512

func lowerASCII(value byte) byte {
	if value >= 'A' && value <= 'Z' {
		return value + 'a' - 'A'
	}
	return value
}

// isWord is the ASCII word character \b counts: letters, digits and underscore.
func isWord(value byte) bool {
	return value == '_' || value >= '0' && value <= '9' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z'
}

// markExpression is the regular expression path, which serves every user rule
// and the builtin rules on text the fast matcher does not take.
func markExpression(expression *regexp.Regexp, line []byte, marks []Color, color Color) bool {
	any := false
	for _, span := range expression.FindAllIndex(line, -1) {
		for index := span[0]; index < span[1]; index++ {
			if marks[index] == None {
				marks[index] = color
				any = true
			}
		}
	}
	return any
}

type wordMatch struct {
	text  []byte
	level bool // also match the enclosing brackets of a log level
}

// markWords marks every whole-word occurrence of words in the already lower
// cased line. It reproduces \b at both ends of each alternative, including the
// non-word final character of "active (running)".
func markWords(line []byte, marks []Color, words []wordMatch, color Color) bool {
	any := false
	for _, match := range words {
		word := match.text
		if len(word) == 0 {
			continue
		}
		for from := 0; from+len(word) <= len(line); {
			at := bytes.Index(line[from:], word)
			if at < 0 {
				break
			}
			start, end := from+at, from+at+len(word)
			from = start + 1
			if start > 0 && isWord(line[start-1]) == isWord(line[start]) {
				continue
			}
			if isWord(line[end-1]) == (end < len(line) && isWord(line[end])) {
				continue
			}
			if match.level && start > 0 && end < len(line) && line[start-1] == '[' && line[end] == ']' {
				start--
				end++
			}
			for index := start; index < end; index++ {
				if marks[index] == None {
					marks[index] = color
					any = true
				}
			}
		}
	}
	return any
}

// Preset is a rule Motty ships: ID names it in a saved file, where the user's
// choices for it (its color, whether it is on, an edited pattern) are kept, so a
// later version can improve the rule the user left alone.
type Preset struct {
	ID   string
	Rule Rule
}

// Presets are the shipped rules in their default order: shell prompts and
// addresses first, so a word in a prompt or URL keeps its color, then log
// levels and status words, then the other shapes of text logs are full of.
// Colors come from the terminal's scheme.
func Presets() []Preset {
	return []Preset{
		{"prompt", Rule{Color: Green, Regex: true, Pattern: promptPattern, fast: &fastMatcher{shape: shapePrompt}}},
		{"url", Rule{Color: Cyan, Regex: true, Pattern: urlPattern, fast: &fastMatcher{shape: shapeURL}}},
		{"error", wordRule(Red, []string{"error", "err", "fatal", "panic", "critical"}, "errors", "fail", "fails", "failed", "failure", "denied", "refused", "exception", "traceback", "segfault", "segmentation fault")},
		{"warning", wordRule(Yellow, []string{"warn", "warning"}, "warnings", "deprecated", "timeout", "timed out", "retrying")},
		{"success", wordRule(Green, []string{"success"}, "ok", "successful", "successfully", "passed", "done", "connected", "active (running)")},
		{"info", wordRule(Green, []string{"info"})},
		{"debug", wordRule(Blue, []string{"debug"})},
		{"trace", wordRule(Magenta, []string{"trace"})},
		{"ipv4", Rule{Color: Cyan, Regex: true, Pattern: quadPattern, fast: &fastMatcher{shape: shapeQuad}}},
		{"mac", Rule{Color: Cyan, Regex: true, Pattern: macPattern, fast: &fastMatcher{shape: shapeMAC}}},
		{"uuid", Rule{Color: Magenta, Regex: true, Pattern: uuidPattern, fast: &fastMatcher{shape: shapeUUID}}},
		{"datetime", Rule{Color: Blue, Regex: true, Pattern: dateTimePattern, fast: &fastMatcher{shape: shapeDateTime}}},
	}
}

// PresetByID is the shipped rule an ID names.
func PresetByID(id string) (Preset, bool) {
	for _, preset := range Presets() {
		if preset.ID == id {
			return preset, true
		}
	}
	return Preset{}, false
}

// Builtin returns the rules of every preset, in their default order.
func Builtin() []Rule {
	presets := Presets()
	rules := make([]Rule, len(presets))
	for index, preset := range presets {
		rules[index] = preset.Rule
	}
	return rules
}

// wordRule matches bare words and complete [LEVEL] tags. Give both brackets
// the level's color so a font can shape the tag in one run. Other status
// words keep their word boundaries even when surrounded by punctuation.
func wordRule(color Color, levels []string, others ...string) Rule {
	words := append(levels, others...)
	quoted := make([]string, len(words))
	for index, word := range words {
		quoted[index] = regexp.QuoteMeta(word)
	}
	pattern := `\b(` + strings.Join(quoted, "|") + `)\b`
	if len(levels) != 0 {
		pattern = `\[(` + strings.Join(quoted[:len(levels)], "|") + `)\]|` + pattern
	}
	return Rule{
		Color: color, Regex: true, Pattern: pattern,
		fast: &fastMatcher{words: words, levelCount: len(levels)},
	}
}
