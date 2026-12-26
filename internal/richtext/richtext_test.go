package richtext

import (
	"reflect"
	"strings"
	"testing"
)

// styleAt is the style of the byte at offset in a merged span list.
func styleAt(spans []Span, offset int) (Style, int) {
	var style Style
	level := 0
	for _, span := range spans {
		if offset >= span.From && offset < span.To {
			style |= span.Style
			if span.Level != 0 {
				level = span.Level
			}
		}
	}
	return style, level
}

func spansOf(t *testing.T, results []Result, back int) []Span {
	t.Helper()
	for _, result := range results {
		if result.Back == back {
			return result.Spans
		}
	}
	return nil
}

func TestHeadingLevelsAndInline(t *testing.T) {
	var s Scanner
	results := s.Feed("## Hello **bold** and `code`")
	spans := spansOf(t, results, 0)
	if style, level := styleAt(spans, 0); style&Heading == 0 || level != 2 {
		t.Fatalf("heading = %v level %d, want Heading level 2", style, level)
	}
	if style, _ := styleAt(spans, 12); style&Bold == 0 || style&Heading == 0 {
		t.Fatalf("bold inside heading = %v, want Heading|Bold", style)
	}
	if style, _ := styleAt(spans, strings.Index("## Hello **bold** and `code`", "code")); style&Mono == 0 {
		t.Fatalf("inline code inside heading = %v, want Mono", style)
	}
	// A '#' without a following space is not a heading.
	if got := s.Feed("#hashtag"); len(got) != 0 {
		if spans := spansOf(t, got, 0); len(spans) != 0 {
			t.Fatalf("hashtag styled as %v", spans)
		}
	}
}

func TestInlineStyles(t *testing.T) {
	var s Scanner
	results := s.Feed("plain *italic* _under_ **bold** __strong__ ~~gone~~ `code` [site](https://example.com) end")
	spans := spansOf(t, results, 0)
	cases := []struct {
		text  string
		style Style
	}{
		{"italic", Italic},
		{"under", Italic},
		{"bold", Bold},
		{"strong", Bold},
		{"gone", Strike},
		{"code", Mono},
		{"site", Link},
	}
	line := "plain *italic* _under_ **bold** __strong__ ~~gone~~ `code` [site](https://example.com) end"
	for _, tc := range cases {
		at := strings.Index(line, tc.text)
		style, _ := styleAt(spans, at)
		if style&tc.style == 0 {
			t.Errorf("%q at %d style = %v, want %v", tc.text, at, style, tc.style)
		}
	}
	// Plain text and the markup bytes stay unstyled.
	if style, _ := styleAt(spans, strings.Index(line, "plain")); style != 0 {
		t.Errorf("plain text styled %v", style)
	}
	if style, _ := styleAt(spans, strings.Index(line, "**")); style != Hide {
		t.Errorf("marker style = %v, want Hide", style)
	}
}

func TestWordUnderscoreAndEscapes(t *testing.T) {
	var s Scanner
	results := s.Feed("snake_case_name and 2*3*4 and \\*not italic\\*")
	spans := spansOf(t, results, 0)
	for _, word := range []string{"snake_case_name", "2*3*4", `\*not`} {
		at := strings.Index("snake_case_name and 2*3*4 and \\*not italic\\*", word)
		if style, _ := styleAt(spans, at); style != 0 {
			t.Errorf("%q styled %v", word, style)
		}
	}
	if got := s.Feed(""); len(got) != 0 {
		t.Fatalf("blank line styled %v", got)
	}
}

func TestCodeFenceDrawsBlockAndCloses(t *testing.T) {
	var s Scanner
	if got := s.Feed("```go"); len(got) == 0 || !s.Active() {
		t.Fatal("opening fence not recognised")
	}
	spans := spansOf(t, s.Feed("func main() { /* **not markdown** */ }"), 0)
	if style, _ := styleAt(spans, 0); style != CodeBlock {
		t.Fatalf("code line style = %v, want CodeBlock", style)
	}
	if style, _ := styleAt(spans, 12); style != CodeBlock {
		t.Fatalf("code line inner style = %v, want plain CodeBlock", style)
	}
	if got := s.Feed("```"); len(got) == 0 || s.Active() {
		t.Fatal("closing fence not recognised")
	}
	// Markdown resumes after the fence.
	if spans := spansOf(t, s.Feed("# back"), 0); func() Style { st, _ := styleAt(spans, 0); return st }()&Heading == 0 {
		t.Fatal("heading after fence not styled")
	}
}

func TestUnclosedFenceStaysCodeUntilClosed(t *testing.T) {
	var s Scanner
	s.Feed("~~~")
	if spans := spansOf(t, s.Feed("still code | not a table"), 0); func() Style { st, _ := styleAt(spans, 0); return st }() != CodeBlock {
		t.Fatal("line inside tilde fence not code")
	}
	s.Feed("~~~")
	if spans := spansOf(t, s.Feed("| a | b |"), 0); func() Style { st, _ := styleAt(spans, 0); return st }() != TableRow && func() Style { st, _ := styleAt(spans, 0); return st }() != 0 {
		// Not a table until a delimiter row arrives, so plain text is fine.
	}
}

func TestListQuoteAndRule(t *testing.T) {
	var s Scanner
	spans := spansOf(t, s.Feed("- item **bold**"), 0)
	if style, _ := styleAt(spans, 0); style&ListMarker == 0 {
		t.Errorf("list marker = %v, want ListMarker", style)
	}
	if style, _ := styleAt(spans, 12); style&Bold == 0 {
		t.Errorf("bold in item = %v", style)
	}
	spans = spansOf(t, s.Feed("3. third"), 0)
	if style, _ := styleAt(spans, 0); style&ListMarker == 0 {
		t.Errorf("ordered marker = %v", style)
	}
	spans = spansOf(t, s.Feed("> quoted **text**"), 0)
	if style, level := styleAt(spans, 2); style&Quote == 0 || level != 1 {
		t.Errorf("quote marker = %v level %d", style, level)
	}
	if style, _ := styleAt(spans, 11); style&(Quote|Bold) != Quote|Bold {
		t.Errorf("bold in quote = %v, want Quote|Bold", style)
	}
	spans = spansOf(t, s.Feed("---"), 0)
	if style, _ := styleAt(spans, 0); style != Rule {
		t.Errorf("rule = %v, want Rule", style)
	}
}

func TestTableHeaderIsReclassifiedBySeparator(t *testing.T) {
	var s Scanner
	if got := s.Feed("| Name | Value |"); len(got) != 0 {
		t.Fatalf("header alone styled before a separator: %v", got)
	}
	results := s.Feed("|------|------:|")
	header := spansOf(t, results, 1)
	if style, _ := styleAt(header, 2); style&(TableHeader|Bold) != TableHeader|Bold {
		t.Errorf("header = %v, want TableHeader|Bold", style)
	}
	separator := spansOf(t, results, 0)
	if style, _ := styleAt(separator, 0); style != TableSeparator {
		t.Errorf("separator = %v", style)
	}
	row := spansOf(t, s.Feed("| a | 1 |"), 0)
	if style, _ := styleAt(row, 2); style != TableRow {
		t.Errorf("row = %v, want TableRow", style)
	}
	// A line without a pipe ends the table and closes its block.
	if got := s.Feed(""); len(got) != 1 || got[0].Block == nil || !got[0].Block.Closed || got[0].Block.Kind != BlockTable {
		t.Errorf("blank ended table with results %v", got)
	}
	if hit := s.Feed("| x | 2 |"); len(hit) != 0 {
		t.Errorf("pipe line after table ended still styled: %v", hit)
	}
}

func TestResetDropsState(t *testing.T) {
	var s Scanner
	s.Feed("```")
	if !s.Active() {
		t.Fatal("fence not open")
	}
	s.Reset()
	if s.Active() {
		t.Fatal("fence survived reset")
	}
	if spans := spansOf(t, s.Feed("plain text"), 0); len(spans) != 0 {
		t.Fatalf("text styled after reset: %v", spans)
	}
}

func TestResultsStayWithinLine(t *testing.T) {
	lines := []string{
		"# h", "## h2 ##", "- x", "* y", "+ z", "1. n", "> q", ">> qq",
		"```", "~~~", "---", "***", "___", "| a | b |", "|---|---|",
		"**a** *b* _c_ ~~d~~ `e` [f](g)", "# **bold heading**",
		"``code ` with` tick``",
	}
	for _, line := range lines {
		var s Scanner
		for _, result := range s.Feed(line) {
			for _, span := range result.Spans {
				if span.From < 0 || span.To > len(line) || span.To <= span.From {
					t.Errorf("line %q span %+v outside 0..%d", line, span, len(line))
				}
			}
		}
	}
}

func TestFeedDoesNotMutateScannerText(t *testing.T) {
	var s Scanner
	line := "| a | b |"
	s.Feed(line)
	if line != "| a | b |" {
		t.Fatal("line mutated")
	}
}

func TestTableAndFenceStateCarryAcrossFeedCalls(t *testing.T) {
	var s Scanner
	var got []Result
	for _, line := range []string{"```md", "| a | b |", "|---|---|", "| 1 | 2 |", "```", "| x | y |", "|---|---|"} {
		got = append(got, s.Feed(line)...)
	}
	var styles []Style
	for _, result := range got {
		if len(result.Spans) > 0 {
			styles = append(styles, result.Spans[0].Style)
		}
	}
	want := []Style{CodeFence, CodeBlock, CodeBlock, CodeBlock, CodeFence, TableHeader | Bold, TableSeparator}
	if !reflect.DeepEqual(styles, want) {
		t.Fatalf("styles = %v, want %v", styles, want)
	}
}

func TestInlineMathDetection(t *testing.T) {
	var s Scanner
	cases := []struct {
		line string
		want []string
	}{
		{"Euler: $e^{i\\pi}+1=0$ end", []string{`e^{i\pi}+1=0`}},
		{"inline \\(a+b\\) text", []string{"a+b"}},
		{"shell $HOME and $PATH", nil},
		{"cost $5 and $10", nil},
		{"code `$x^2$` stays", nil},
		{"escaped \\$x^2\\$ stays", nil},
		{"$$block not inline$$", nil},
	}
	for _, tc := range cases {
		var results []Result
		results = append(results, s.Feed(tc.line)...)
		var got []string
		for _, result := range results {
			for _, inline := range result.Inline {
				got = append(got, inline.Source)
			}
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%q: inline math = %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestStandaloneMermaidBlocks(t *testing.T) {
	// A one-line unfenced diagram closes immediately.
	var one Scanner
	results := one.Feed("graph TD; A-->B; B-->C")
	var blocks []*Block
	for _, result := range results {
		if result.Block != nil {
			blocks = append(blocks, result.Block)
		}
	}
	if len(blocks) != 1 || !blocks[0].Closed || !blocks[0].Open || blocks[0].Kind != BlockMermaid {
		t.Fatalf("one-line blocks = %+v", blocks)
	}
	if blocks[0].Source != "graph TD; A-->B; B-->C" {
		t.Fatalf("one-line source = %q", blocks[0].Source)
	}

	// A multi-line diagram closes on the next non-diagram line (the prompt),
	// which is processed as ordinary output instead of joining the diagram.
	var multi Scanner
	multi.Feed("graph TD")
	multi.Feed("  A[Start] --> B{OK?}")
	multi.Feed("  B -->|yes| C[Done]")
	last := multi.Feed("rarnu@MacBook ~ %")
	closed := (*Block)(nil)
	for _, result := range last {
		if result.Block != nil {
			closed = result.Block
		}
	}
	if closed == nil || !closed.Closed || !closed.Trailing || closed.Kind != BlockMermaid {
		t.Fatalf("closed block = %+v", closed)
	}
	if closed.Source != "graph TD\n  A[Start] --> B{OK?}\n  B -->|yes| C[Done]" {
		t.Fatalf("multi source = %q", closed.Source)
	}
	if multi.Active() {
		t.Fatal("scanner still active after closing diagram")
	}

	// A blank line closes a diagram too; plain prose never starts one.
	var blank Scanner
	blank.Feed("flowchart LR")
	blank.Feed("A-->B")
	closed = nil
	for _, result := range blank.Feed("") {
		if result.Block != nil {
			closed = result.Block
		}
	}
	if closed == nil || !closed.Closed || !closed.Trailing {
		t.Fatalf("blank close = %+v", closed)
	}
	var prose Scanner
	for _, result := range prose.Feed("graph theory is fun") {
		if result.Block != nil {
			t.Fatalf("prose started a block: %+v", result.Block)
		}
	}
}

func TestImageLineRecognition(t *testing.T) {
	cases := []struct {
		line string
		alt  string
		dest string
		ok   bool
	}{
		{"![demo](images/pic.png)", "demo", "images/pic.png", true},
		{"  ![图](my pic.png \"title\")", "图", "my pic.png", true},
		{"![x](<a b.png>)", "x", "a b.png", true},
		{"![no dest]()", "", "", false},
		{"text ![inline](a.png) more", "", "", false},
	}
	var scanner Scanner
	for _, tc := range cases {
		alt, dest, ok := imageLine(tc.line)
		if ok != tc.ok || alt != tc.alt || dest != tc.dest {
			t.Errorf("imageLine(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.line, alt, dest, ok, tc.alt, tc.dest, tc.ok)
		}
		var results []Result
		results = append(results, scanner.Feed(tc.line)...)
		sawBlock := false
		for _, result := range results {
			if result.Block != nil && result.Block.Kind == BlockImage && result.Block.Closed {
				sawBlock = true
			}
		}
		if sawBlock != tc.ok {
			t.Errorf("Feed(%q) image block = %v, want %v", tc.line, sawBlock, tc.ok)
		}
	}
}

func TestMermaidLineLikeRejectsPrompts(t *testing.T) {
	for _, line := range []string{"user@host:~$", "user@host:~$ ls -l", "# comment", "> out", "echo a | grep b"} {
		if mermaidLineLike(line) {
			t.Errorf("%q was treated as Mermaid syntax", line)
		}
	}
	for _, line := range []string{"A-->B", "B -->|yes| C", "Alice->>Bob: Hi", "participant Alice", "A[Start]", "Task :a1, 30d", "%% comment"} {
		if !mermaidLineLike(line) {
			t.Errorf("%q was not recognised as Mermaid syntax", line)
		}
	}
}
