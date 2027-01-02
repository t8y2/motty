package configformat

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestDetectKind(t *testing.T) {
	cases := []struct {
		lang string
		want Kind
	}{
		{"json", KindJSON},
		{"JSON", KindJSON},
		{"yaml", KindYAML},
		{"yml", KindYAML},
		{"toml", KindTOML},
		{"go", KindNone},
		{"", KindNone},
	}
	for _, tc := range cases {
		if got := DetectKind(tc.lang); got != tc.want {
			t.Fatalf("DetectKind(%q) = %q, want %q", tc.lang, got, tc.want)
		}
	}
}

func TestFormatJSONPreservesKeyOrderAndReportsSyntaxError(t *testing.T) {
	input := `{"z":1,"a":{"d":true,"b":[1,2]}}`
	got, err := Format(KindJSON, input, 2)
	if err != nil {
		t.Fatalf("Format(JSON) error = %v", err)
	}
	want := "{\n  \"z\": 1,\n  \"a\": {\n    \"d\": true,\n    \"b\": [\n      1,\n      2\n    ]\n  }\n}\n"
	if got != want {
		t.Fatalf("Format(JSON) =\n%s\nwant\n%s", got, want)
	}
	// 幂等性
	again, err := Format(KindJSON, got, 2)
	if err != nil || again != got {
		t.Fatalf("Format(JSON) not idempotent: %q, err=%v", again, err)
	}

	_, err = Format(KindJSON, "{\n  \"ok\": 1,\n  \"bad\": \n}", 2)
	var ferr *FormatError
	if !errors.As(err, &ferr) || ferr.Line != 4 {
		t.Fatalf("Format(invalid JSON) = %#v, want FormatError at line 4", err)
	}
}

func TestFormatYAMLPreservesBlankLinesCommentsOrderAndReportsError(t *testing.T) {
	input := strings.Join([]string{
		"# top comment",
		"services:",
		"    web:",
		"        image: nginx",
		"",
		"        # ports section",
		"        ports:",
		"            - \"80:80\"",
		"",
		"    db:",
		"        image: postgres",
		"        script: |",
		"            echo hello",
		"              echo indented",
		"",
	}, "\n")
	got, err := Format(KindYAML, input, 2)
	if err != nil {
		t.Fatalf("Format(YAML) error = %v", err)
	}
	want := strings.Join([]string{
		"# top comment",
		"services:",
		"  web:",
		"    image: nginx",
		"",
		"    # ports section",
		"    ports:",
		"      - \"80:80\"",
		"",
		"  db:",
		"    image: postgres",
		"    script: |",
		"      echo hello",
		"        echo indented",
		"",
	}, "\n")
	if got != want {
		t.Fatalf("Format(YAML) =\n%q\nwant\n%q", got, want)
	}

	// 序列项内联映射（- path / methods:）必须与 path 对齐，不能误加一个 indentWidth 导致语法损坏
	seqInput := strings.Join([]string{
		"routes:",
		"    - path: /upload",
		"      methods:",
		"          - POST",
		"          - PUT",
		"    - path: /download",
		"      methods:",
		"          - GET",
		"",
	}, "\n")
	got4, err := Format(KindYAML, seqInput, 4)
	if err != nil {
		t.Fatalf("Format(YAML seq 4) error = %v", err)
	}
	if got4 != seqInput {
		t.Fatalf("Format(YAML seq 4) =\n%q\nwant\n%q", got4, seqInput)
	}
	got2, err := Format(KindYAML, seqInput, 2)
	if err != nil {
		t.Fatalf("Format(YAML seq 2) error = %v", err)
	}
	want2 := strings.Join([]string{
		"routes:",
		"  - path: /upload",
		"    methods:",
		"      - POST",
		"      - PUT",
		"  - path: /download",
		"    methods:",
		"      - GET",
		"",
	}, "\n")
	if got2 != want2 {
		t.Fatalf("Format(YAML seq 2) =\n%q\nwant\n%q", got2, want2)
	}

	// 块标量带显式缩进时重排会改变值，必须原样保留；引号内的 ": |" 不能误判为块标量
	blockEdge := strings.Join([]string{
		"msg: \"a: | b\"",
		"next: 1",
		"doc: |2",
		"      indented first",
		"    less indented second",
		"",
	}, "\n")
	gotEdge, err := Format(KindYAML, blockEdge, 2)
	if err != nil {
		t.Fatalf("Format(YAML blockEdge) error = %v", err)
	}
	wantEdge := blockEdge // re-indenting would change the scalar, so it stays as written
	if gotEdge != wantEdge {
		t.Fatalf("Format(YAML blockEdge) =\n%q\nwant\n%q", gotEdge, wantEdge)
	}

	_, err = Format(KindYAML, "a: 1\nb:\n  - x\n bad: [", 2)
	var ferr *FormatError
	if !errors.As(err, &ferr) || ferr.Line < 1 {
		t.Fatalf("Format(invalid YAML) = %#v, want FormatError", err)
	}
}

func TestFormatTOMLPreservesCommentsOrderAndReportsSemanticErrors(t *testing.T) {
	input := "# global\ntitle = \"motty\"\n[server]\nhost=\"127.0.0.1\"\nports = [\n8080,\n8443,\n]\n# tls comment\n[server.tls]\nenabled=true # keep\n"
	got, err := Format(KindTOML, input, 2)
	if err != nil {
		t.Fatalf("Format(TOML) error = %v", err)
	}
	want := "# global\ntitle = \"motty\"\n\n[server]\nhost = \"127.0.0.1\"\nports = [\n  8080,\n  8443,\n]\n# tls comment\n[server.tls]\nenabled = true # keep\n"
	if got != want {
		t.Fatalf("Format(TOML) =\n%q\nwant\n%q", got, want)
	}
	again, err := Format(KindTOML, got, 2)
	if err != nil || again != got {
		t.Fatalf("Format(TOML) not idempotent: %q, err=%v", again, err)
	}

	// 非法裸值 a = nope 与重复键 a = 1 / a = 2 必须报错
	for _, invalid := range []string{
		"a = nope\n",
		"a = 1\na = 2\n",
		"[server]\nhost = \"unterminated\n",
	} {
		if _, err := Format(KindTOML, invalid, 2); err == nil {
			t.Fatalf("Format(invalid TOML %q) unexpectedly succeeded", invalid)
		}
	}

	// 多行字符串与 ']' 在同一行闭合时（含 TOML 合法的 4 引号闭合 """"），后续表头不得被误缩进
	sameLineClose := "items = [\n'''\nhello\n''']\nquoted = [\n\"\"\"\nworld\"\"\"\"]\n[t]\na = 1\n"
	gotSameLine, err := Format(KindTOML, sameLineClose, 2)
	if err != nil {
		t.Fatalf("Format(sameLineClose) error = %v", err)
	}
	if !strings.Contains(gotSameLine, "\n[t]\n") {
		t.Fatalf("subsequent table header was wrongly indented:\n%q", gotSameLine)
	}
}

func TestFoldRangesJSON(t *testing.T) {
	src := "{\n  \"a\": {\n    \"x\": 1\n  },\n  \"b\": [\n    1,\n    2\n  ]\n}\n"
	got := FoldRanges(KindJSON, src)
	want := []FoldRange{
		{Header: 0, LastLine: 7},
		{Header: 1, LastLine: 2},
		{Header: 4, LastLine: 6},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FoldRanges(JSON) = %+v, want %+v", got, want)
	}
}

func TestFoldRangesYAML(t *testing.T) {
	src := "server:\n  host: localhost\n  tls:\n    cert: |\n      line1\n      line2\nlogging:\n  level: info\n"
	got := FoldRanges(KindYAML, src)
	want := []FoldRange{
		{Header: 0, LastLine: 5},
		{Header: 2, LastLine: 5},
		{Header: 3, LastLine: 5},
		{Header: 6, LastLine: 7},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FoldRanges(YAML) = %+v, want %+v", got, want)
	}
}

func TestFoldRangesYAMLStopAtDocumentSeparator(t *testing.T) {
	src := strings.Join([]string{
		"kind: Service",    // 0
		"spec:",            // 1
		"  ports:",         // 2
		"  - port: 80",     // 3
		"---",              // 4
		"kind: Deployment", // 5
		"items:",           // 6
		"- a",              // 7
		"-",                // 8
		"  b: 1",           // 9
		"--- # last",       // 10
		"end: true",        // 11
	}, "\n")
	want := []FoldRange{
		{Header: 1, LastLine: 3},
		{Header: 2, LastLine: 3},
		{Header: 6, LastLine: 9},
		{Header: 8, LastLine: 9},
	}
	if got := FoldRanges(KindYAML, src); !reflect.DeepEqual(got, want) {
		t.Fatalf("FoldRanges(YAML documents) = %+v, want %+v", got, want)
	}
	// A separator isn't a header either, whatever starts below it.
	for _, src := range []string{"---\n- a\n- b", "---\n  - a", "--- # first\n- a", "a: 1\n...\n---\n- item"} {
		if got := FoldRanges(KindYAML, src); len(got) != 0 {
			t.Errorf("FoldRanges(%q) = %+v, want none", src, got)
		}
	}
}

func TestFoldRangesTOMLNestedDottedHeadersAndMultiline(t *testing.T) {
	src := strings.Join([]string{
		"[server]",         // 0
		"host = '0.0.0.0'", // 1
		"ports = [",        // 2
		"  80,",            // 3
		"  443",            // 4
		"]",                // 5
		"[server.tls]",     // 6
		"enabled = true",   // 7
		"[logging]",        // 8
		"banner = '''",     // 9
		"hello",            // 10
		"'''",              // 11
	}, "\n")
	got := FoldRanges(KindTOML, src)
	want := []FoldRange{
		{Header: 0, LastLine: 7},
		{Header: 2, LastLine: 4},
		{Header: 6, LastLine: 7},
		{Header: 8, LastLine: 11},
		{Header: 9, LastLine: 11},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FoldRanges(TOML) = %+v, want %+v", got, want)
	}
}

// A block scalar with an explicit indentation indicator reads its body relative
// to that indicator, so re-indenting it would change the value: the source
// must come back untouched.
func TestFormatYAMLNeverChangesTheDecodedValue(t *testing.T) {
	src := "a: |2\n      one\n    two\nb:\n    c: 1\n"
	got, err := Format(KindYAML, src, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !sameYAMLValues(src, got) {
		t.Fatalf("formatting changed the decoded value:\n%s", got)
	}
}

// Blanks at the end of the line that opens a multi-line string are part of the
// string, so they must survive while the rest of that line is formatted.
func TestFormatYAMLKeepsBlanksInsideBlockScalars(t *testing.T) {
	input := strings.Join([]string{
		"data:",
		"    Makefile: |",
		"        build:",
		"        \tgo build ./...",
		"            ",
		"        \t\tmore",
		"    run: |",
		"          first  ",
		"          \tsecond",
		"    limit: .nan",
		"",
	}, "\n")
	want := strings.Join([]string{
		"data:",
		"  Makefile: |",
		"    build:",
		"    \tgo build ./...",
		"        ",
		"    \t\tmore",
		"  run: |",
		"    first  ",
		"    \tsecond",
		"  limit: .nan",
		"",
	}, "\n")
	got, err := Format(KindYAML, input, 2)
	if err != nil {
		t.Fatalf("Format(YAML) error = %v", err)
	}
	if got != want {
		t.Fatalf("Format(YAML) =\n%q\nwant\n%q", got, want)
	}
	if again, err := Format(KindYAML, got, 2); err != nil || again != got {
		t.Fatalf("Format(YAML) not idempotent: %q, err=%v", again, err)
	}
	// Blank lines alone hold no text, so nothing is kept of them.
	for src, want := range map[string]string{
		"a: |\n        \nb: 1\n":     "a: |\n\nb: 1\n",
		"a: |+\n    \n  \n":          "a: |+\n\n\n",
		"a:\n  - |\n      \n  - b\n": "a:\n  - |\n\n  - b\n",
	} {
		if got, err := Format(KindYAML, src, 2); err != nil || got != want {
			t.Errorf("Format(%q) = %q, %v, want %q", src, got, err, want)
		}
	}
}

func TestFormatTOMLNeverChangesTheDecodedValue(t *testing.T) {
	src := strings.Join([]string{
		`text="""one  `,
		`two"""`,
		`blank='''  `,
		`one'''`,
		`list=[`,
		"'''one\t",
		`two''',`,
		`]`,
		`single='''one'''  `,
		`ratio=nan`, // nan != nan must not count as a change
		"",
	}, "\n")
	want := strings.Join([]string{
		`text = """one  `,
		`two"""`,
		`blank = '''  `,
		`one'''`,
		`list = [`,
		"  '''one\t",
		`two''',`,
		`]`,
		`single = '''one'''`,
		`ratio = nan`,
		"",
	}, "\n")
	got, err := Format(KindTOML, src, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format(TOML) =\n%q\nwant\n%q", got, want)
	}
	if !sameTOMLValues(src, got) {
		t.Fatalf("formatting changed the decoded value:\n%s", got)
	}
	if sameTOMLValues(src, strings.Replace(src, "one  \n", "one\n", 1)) {
		t.Fatal("a string without its trailing blanks counts as the same value")
	}
}

// A tag or an anchor can stand between the key and "|". Without them the body was
// taken for YAML, and a script with indented lines left the whole file as it was.
func TestFormatYAMLBlockScalarAfterTagOrAnchor(t *testing.T) {
	src := strings.Join([]string{
		"UserData: !Sub |",
		"      if true; then",
		"          echo ${AWS::Region}",
		"      fi",
		"",
		"      # not a comment",
		"scripts:",
		"    - &build |",
		"            make",
		"              indented",
		"    - run: !!str &test >-",
		"            make test",
		"      env: !Ref Env",
		"",
	}, "\n")
	want := strings.Join([]string{
		"UserData: !Sub |",
		"  if true; then",
		"      echo ${AWS::Region}",
		"  fi",
		"",
		"  # not a comment",
		"scripts:",
		"  - &build |",
		"    make",
		"      indented",
		"  - run: !!str &test >-",
		"      make test",
		"    env: !Ref Env",
		"",
	}, "\n")
	got, err := Format(KindYAML, src, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format(YAML) =\n%s\nwant\n%s", got, want)
	}
	if !sameYAMLValues(src, got) {
		t.Fatalf("formatting changed the decoded value:\n%s", got)
	}
}

// The body of "- run: |" has to be deeper than "run", not just deeper than the
// dash, and a key in the column of "run" ends the script.
func TestFormatYAMLBlockScalarOnFirstKeyOfListItem(t *testing.T) {
	src := strings.Join([]string{
		"steps:",
		"    - run: |",
		"          make",
		"            indented",
		"      env:",
		"            MODE: test",
		"    - run: >-",
		"          make test",
		"    - |",
		"        plain item",
		"",
	}, "\n")
	for width, want := range map[int]string{
		2: strings.Join([]string{
			"steps:",
			"  - run: |",
			"      make",
			"        indented",
			"    env:",
			"      MODE: test",
			"  - run: >-",
			"      make test",
			"  - |",
			"    plain item",
			"",
		}, "\n"),
		4: strings.Join([]string{
			"steps:",
			"    - run: |",
			"          make",
			"            indented",
			"      env:",
			"          MODE: test",
			"    - run: >-",
			"          make test",
			"    - |",
			"        plain item",
			"",
		}, "\n"),
	} {
		got, err := Format(KindYAML, src, width)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("Format(YAML, %d) =\n%s\nwant\n%s", width, got, want)
		}
	}
}

// Whatever follows a closing triple quote still counts: here it closes the
// array, without which no later table header is recognised.
func TestFoldRangesTOMLArrayClosedAfterMultilineString(t *testing.T) {
	for _, quote := range []string{`"""`, "'''"} {
		src := strings.Join([]string{
			"[build]",              // 0
			"steps = [" + quote,    // 1
			"make",                 // 2
			quote + ", " + quote,   // 3
			"make test",            // 4
			quote + "]",            // 5
			"[deploy]",             // 6
			"host = 'example.com'", // 7
		}, "\n")
		got := FoldRanges(KindTOML, src)
		want := []FoldRange{
			{Header: 0, LastLine: 5},
			{Header: 1, LastLine: 4},
			{Header: 3, LastLine: 5},
			{Header: 6, LastLine: 7},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("FoldRanges(TOML) with %s = %+v, want %+v", quote, got, want)
		}
	}
}

func TestFormatYAMLKeepsExplicitBlockIndentation(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{
			name: "scalar under NaN key",
			src:  "parent:\n      .nan: |1\n       abc\n      sibling: 1\n",
			want: "parent:\n  .nan: |1\n   abc\n  sibling: 1\n",
		},
		{
			name: "first mapping key in sequence item",
			src:  "jobs:\n    - run: |+3\n         build:\n         \tmake\n      name: build\n",
			want: "jobs:\n  - run: |+3\n       build:\n       \tmake\n    name: build\n",
		},
		{
			name: "plain sequence item",
			src:  "jobs:\n    - >1-\n     first\n     second\n",
			want: "jobs:\n  - >1-\n   first\n   second\n",
		},
		{
			name: "non-breaking space is scalar content",
			src:  "parent:\n    script: |\n      \u00a0\n        extra indent\n",
			want: "parent:\n  script: |\n    \u00a0\n      extra indent\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Format(KindYAML, tc.src, 2)
			if err != nil || got != tc.want {
				t.Fatalf("Format() = %q, %v, want %q", got, err, tc.want)
			}
			again, err := Format(KindYAML, got, 2)
			if err != nil || again != got {
				t.Fatalf("second Format() = %q, %v, want %q", again, err, got)
			}
		})
	}
}

func TestSameYAMLValuesPreservesNaNMappingValues(t *testing.T) {
	original := "parent:\n      .nan: |1\n       abc\n      sibling: .nan\n"
	same := "parent:\n  .nan: |1\n   abc\n  sibling: .nan\n"
	changed := "parent:\n  .nan: |1\n    abc\n  sibling: .nan\n"
	if !sameYAMLValues(original, same) {
		t.Fatal("indentation-only changes should preserve NaN keys and values")
	}
	if sameYAMLValues(original, changed) {
		t.Fatal("changed scalar under a NaN key passed the equivalence check")
	}
}
