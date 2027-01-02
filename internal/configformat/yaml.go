package configformat

import (
	"errors"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var yamlLineErrPattern = regexp.MustCompile(`line (\d+):`)

func formatYAML(src string, indentWidth int) (string, error) {
	normalized := normalizeLineEndings(src)
	if strings.TrimSpace(normalized) == "" {
		return normalized, nil
	}

	// 先使用 yaml.v3 校验全部文档语法，保留空行与注释的工作交由下方的缩进规范化器完成。
	if err := validateYAMLSyntax(normalized); err != nil {
		return "", err
	}

	formatted := normalizeYAMLIndentation(normalized, indentWidth)
	// 二次安全校验：缩进规范化只能改变空白，绝不能改变解码后的值
	// （例如带显式缩进指示符的块标量 "|2"）；不一致就原样返回。
	if !sameYAMLValues(normalized, formatted) {
		return normalized, nil
	}
	return formatted, nil
}

// sameYAMLValues compares the parsed representation before resolving keys into
// a Go map, where a NaN key cannot be looked up again.
func sameYAMLValues(a, b string) bool {
	left := yaml.NewDecoder(strings.NewReader(a))
	right := yaml.NewDecoder(strings.NewReader(b))
	for {
		var before, after yaml.Node
		leftErr, rightErr := left.Decode(&before), right.Decode(&after)
		if errors.Is(leftErr, io.EOF) && errors.Is(rightErr, io.EOF) {
			return true
		}
		if leftErr != nil || rightErr != nil || !sameYAMLNode(&before, &after) {
			return false
		}
		// Keep the existing rejection of invalid decoded mappings, such as
		// duplicate keys, which decoding to a node alone does not catch.
		var valid any
		if err := before.Decode(&valid); err != nil {
			return false
		}
	}
}

func sameYAMLNode(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Value != b.Value ||
		a.Anchor != b.Anchor || len(a.Content) != len(b.Content) {
		return false
	}
	// Alias nodes name their anchors in Value. Compare the anchored nodes
	// through Content, without following aliases that may form cycles.
	for i, child := range a.Content {
		if !sameYAMLNode(child, b.Content[i]) {
			return false
		}
	}
	return true
}

func validateYAMLSyntax(src string) error {
	dec := yaml.NewDecoder(strings.NewReader(src))
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return yamlErrorToFormatError(err)
		}
	}
	return nil
}

type yamlIndentLevel struct {
	raw  int
	norm int
}

// normalizeYAMLIndentation 只规范每行的缩进宽度，完整保留所有空行、注释、键顺序与标量样式。
func normalizeYAMLIndentation(src string, indentWidth int) string {
	hadTrailingNewline := strings.HasSuffix(src, "\n")
	lines := strings.Split(src, "\n")
	if hadTrailingNewline && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	stack := []yamlIndentLevel{{raw: 0, norm: 0}}

	resolveIndent := func(rawIndent int) int {
		for len(stack) > 1 && rawIndent < stack[len(stack)-1].raw {
			stack = stack[:len(stack)-1]
		}
		top := stack[len(stack)-1]
		if rawIndent > top.raw {
			norm := top.norm + indentWidth
			stack = append(stack, yamlIndentLevel{raw: rawIndent, norm: norm})
			return norm
		}
		return top.norm
	}

	out := make([]string, len(lines))
	var (
		inBlock      bool
		blockBodyRaw int
		blockTarget  int
	)

	for i, line := range lines {
		rawIndent := countLeadingSpaces(line)
		trimmedLeft := strings.TrimLeft(line, " \t")
		trimmed := strings.TrimRight(trimmedLeft, " \t")

		if inBlock {
			// Only spaces indent a block scalar: a tab, and blanks past the
			// indentation, belong to its text and are kept as they are.
			spaces := countYAMLBlockSpaces(line)
			if trimmed == "" {
				out[i] = ""
				if len(line) > blockBodyRaw && spaces >= blockBodyRaw {
					out[i] = strings.Repeat(" ", blockTarget) + line[blockBodyRaw:]
				}
				continue
			}
			if spaces >= blockBodyRaw {
				out[i] = strings.Repeat(" ", blockTarget) + line[blockBodyRaw:]
				continue
			}
			inBlock = false
		}

		if trimmed == "" {
			out[i] = ""
			continue
		}
		if trimmed == "---" || trimmed == "..." {
			stack = stack[:1]
			out[i] = trimmed
			continue
		}

		var targetIndent int
		if strings.HasPrefix(trimmed, "#") {
			// 注释行按当前已知缩进栈映射，不改变缩进栈结构。
			targetIndent = mapCommentIndent(stack, rawIndent, indentWidth)
		} else {
			targetIndent = resolveIndent(rawIndent)
			// 序列项带同行内容（如 "- path: /upload"）时，同一项的后续键必须与 "-" 后的内容列对齐。
			seqPrefix := yamlSeqInlinePrefixLen(trimmed)
			if seqPrefix > 0 {
				stack = append(stack, yamlIndentLevel{
					raw:  rawIndent + seqPrefix,
					norm: targetIndent + seqPrefix,
				})
			}
			if keyOffset, explicit, ok := yamlBlockScalarHeader(trimmed); ok {
				inBlock = true
				blockHeaderRaw := rawIndent + keyOffset
				if explicit > 0 {
					blockBodyRaw = blockHeaderRaw + explicit
					blockTarget = targetIndent + keyOffset + explicit
				} else {
					blockBodyRaw = minYAMLBlockBodyIndent(lines, i+1, blockHeaderRaw)
					blockTarget = targetIndent + keyOffset + indentWidth
				}
			}
		}
		out[i] = strings.Repeat(" ", targetIndent) + trimmed
	}

	result := strings.Join(out, "\n")
	if hadTrailingNewline || result != "" {
		result += "\n"
	}
	return result
}

// minYAMLBlockBodyIndent 预扫描块标量所有非空内容行的最小原始缩进，确保相对缩进不失真。
func minYAMLBlockBodyIndent(lines []string, start, headerRaw int) int {
	minIndent := -1
	for j := start; j < len(lines); j++ {
		if countYAMLBlockSpaces(lines[j]) == len(lines[j]) {
			continue
		}
		ind := countYAMLBlockSpaces(lines[j])
		if ind <= headerRaw {
			break
		}
		if minIndent < 0 || ind < minIndent {
			minIndent = ind
		}
	}
	if minIndent < 0 {
		// Only blank lines: none of their spaces are text.
		return math.MaxInt
	}
	return minIndent
}

// countYAMLBlockSpaces counts the spaces that indent a line of a block scalar.
func countYAMLBlockSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// yamlSeqInlinePrefixLen 返回 "- <content>" 序列项前缀长度（含 '-' 与其后的空白），
// 若不是带同行内容的序列项则返回 0。
func yamlSeqInlinePrefixLen(trimmed string) int {
	if len(trimmed) < 2 || trimmed[0] != '-' || (trimmed[1] != ' ' && trimmed[1] != '\t') {
		return 0
	}
	i := 1
	for i < len(trimmed) && (trimmed[i] == ' ' || trimmed[i] == '\t') {
		i++
	}
	if i >= len(trimmed) || trimmed[i] == '#' {
		return 0
	}
	return i
}

func mapCommentIndent(stack []yamlIndentLevel, rawIndent, indentWidth int) int {
	if rawIndent == 0 {
		return 0
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if rawIndent == stack[i].raw {
			return stack[i].norm
		}
		if rawIndent > stack[i].raw {
			return stack[i].norm + indentWidth
		}
	}
	return 0
}

func countLeadingSpaces(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			n++
		case '\t':
			n += 2
		default:
			return n
		}
	}
	return n
}

func yamlErrorToFormatError(err error) error {
	msg := err.Error()
	if m := yamlLineErrPattern.FindStringSubmatch(msg); len(m) == 2 {
		if line, convErr := strconv.Atoi(m[1]); convErr == nil && line > 0 {
			return &FormatError{Line: line, Column: 1, Message: msg}
		}
	}
	return &FormatError{Line: 1, Column: 1, Message: msg}
}

func foldYAML(src string) []FoldRange {
	src = normalizeLineEndings(src)
	lines := strings.Split(src, "\n")
	if len(lines) < 2 {
		return nil
	}

	type lineInfo struct {
		indent  int
		blank   bool
		comment bool
		block   bool
		item    bool
		// "---" or "...": the lines below it aren't part of it.
		separator bool
	}

	infos := make([]lineInfo, len(lines))
	for i, line := range lines {
		indent := countYAMLIndent(line)
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			infos[i] = lineInfo{indent: indent, blank: true}
		case strings.HasPrefix(trimmed, "#"):
			infos[i] = lineInfo{indent: indent, comment: true}
		default:
			infos[i] = lineInfo{
				indent: indent,
				block:  isYAMLBlockScalarHeader(trimmed),
				// "---" separates documents and "-1" is a scalar: neither is a list item.
				item:      trimmed == "-" || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "-\t"),
				separator: isYAMLDocumentSeparator(line),
			}
		}
	}

	var ranges []FoldRange
	for i := 0; i < len(lines); i++ {
		if infos[i].blank || infos[i].comment || infos[i].separator {
			continue
		}
		baseIndent := infos[i].indent
		lastContent := -1
		for j := i + 1; j < len(lines); j++ {
			if infos[j].blank || infos[j].comment {
				continue
			}
			// 列表项允许与父 key 同缩进（如 key:\n- item）。
			if infos[j].indent > baseIndent || (!infos[i].block && infos[j].indent == baseIndent && infos[j].item && !infos[i].item) {
				lastContent = j
				continue
			}
			break
		}
		if lastContent > i {
			ranges = append(ranges, FoldRange{Header: i, LastLine: lastContent})
		}
	}
	return ranges
}

func countYAMLIndent(line string) int {
	return countLeadingSpaces(line)
}

func isYAMLBlockScalarHeader(trimmed string) bool {
	_, _, ok := yamlBlockScalarHeader(trimmed)
	return ok
}

// yamlBlockScalarHeader finds the indentation base and any explicit indentation
// indicator. A mapping key after a sequence dash starts at the key's column.
func yamlBlockScalarHeader(trimmed string) (keyOffset, explicit int, ok bool) {
	s := stripYAMLInlineComment(trimmed)
	prefix := yamlSeqInlinePrefixLen(s)
	if prefix > 0 {
		if explicit, ok := yamlBlockIndent(strings.TrimSpace(s[prefix:])); ok {
			return 0, explicit, true
		}
	}
	colon := findYAMLKeyColon(s)
	if colon < 0 {
		return 0, 0, false
	}
	explicit, ok = yamlBlockIndent(strings.TrimSpace(s[colon+1:]))
	return prefix, explicit, ok
}

func yamlBlockIndent(s string) (explicit int, ok bool) {
	for s != "" && (s[0] == '!' || s[0] == '&') {
		end := strings.IndexAny(s, " \t")
		if end < 0 {
			return 0, false
		}
		s = strings.TrimLeft(s[end:], " \t")
	}
	if s == "" || (s[0] != '|' && s[0] != '>') {
		return 0, false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '+' || c == '-':
		case c >= '1' && c <= '9':
			explicit = int(c - '0')
		default:
			return 0, false
		}
	}
	return explicit, true
}

func stripYAMLInlineComment(s string) string {
	inSQ, inDQ, esc := false, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDQ {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				inDQ = false
			}
			continue
		}
		if inSQ {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSQ = false
			}
			continue
		}
		switch c {
		case '"':
			inDQ = true
		case '\'':
			inSQ = true
		case '#':
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return strings.TrimSpace(s[:i])
			}
		}
	}
	return strings.TrimSpace(s)
}

func findYAMLKeyColon(s string) int {
	inSQ, inDQ, esc := false, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDQ {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				inDQ = false
			}
			continue
		}
		if inSQ {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSQ = false
			}
			continue
		}
		switch c {
		case '"':
			inDQ = true
		case '\'':
			inSQ = true
		case ':':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return i
			}
		}
	}
	return -1
}

// isYAMLDocumentSeparator reports whether line only starts or ends a document. "--- |" and the
// like hold a value too.
func isYAMLDocumentSeparator(line string) bool {
	rest := stripYAMLInlineComment(strings.TrimRight(line, " \t\r"))
	rest = strings.TrimSpace(rest)
	return countYAMLIndent(line) == 0 && (rest == "---" || rest == "...")
}
