package highlight

import (
	"math/rand"
	"strings"
	"testing"
)

// markText is a mark as one letter: the color's initial for a named color, C
// for an explicit one, and a dot for none.
func markText(color Color) string {
	if color == None {
		return "."
	}
	if color.IsCustom() {
		return "C"
	}
	return string("0RGYBMC"[color])
}

func marked(set *Set, line string) string {
	marks := make([]Color, len(line))
	set.Mark([]byte(line), marks)
	var out strings.Builder
	for index := range marks {
		if marks[index] == None {
			out.WriteByte('.')
		} else {
			out.WriteString(markText(marks[index]))
		}
	}
	return out.String()
}

func TestLiteralRulesIgnoreCaseAndTreatTextAsText(t *testing.T) {
	set := Compile([]Rule{{Pattern: "a.b", Color: Red}})
	if got := marked(set, "xA.Bx axb"); got != ".RRR....." {
		t.Fatalf("got %q", got)
	}
	exact := Compile([]Rule{{Pattern: "Abc", Color: Green, CaseSensitive: true}})
	if got := marked(exact, "abc Abc"); got != "....GGG" {
		t.Fatalf("got %q", got)
	}
}

func TestRegexRulesAndPriority(t *testing.T) {
	set := Compile([]Rule{
		{Pattern: `\d+`, Regex: true, Color: Cyan},
		{Pattern: `ab12`, Color: Red},
	})
	// The earlier rule keeps the bytes both match; the later one takes the rest.
	if got := marked(set, "ab12 7"); got != "RRCC.C" {
		t.Fatalf("got %q", got)
	}
}

func TestInvalidRulesAreRefusedAndSkipped(t *testing.T) {
	for name, rule := range map[string]Rule{
		"empty":       {Color: Red},
		"no color":    {Pattern: "x"},
		"bad regex":   {Pattern: "(", Regex: true, Color: Red},
		"matches all": {Pattern: "x*", Regex: true, Color: Red},
		"too long":    {Pattern: strings.Repeat("a", MaxPatternLength+1), Color: Red},
	} {
		if Validate(rule) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	set := Compile([]Rule{{Pattern: "(", Regex: true, Color: Red}, {Pattern: "ok", Color: Green}})
	if got := marked(set, "ok"); got != "GG" {
		t.Fatalf("got %q", got)
	}
}

// The success rule a terminal exports for Xshell runs past the old 200-byte
// cap; it is a normal user rule and has to be accepted whole.
func TestATerminalExportRuleLongerThanTheOldCapIsAccepted(t *testing.T) {
	const pattern = `成功|正确|开启|\b=?(true|yes|ok)\b|\b((accept|allow|enable|connect|success|start)(ed)?)\b|\b(successfully|successful|succeeded|up|run|running|enabled|active)\b|[\[=<"':.,;\(\{] *(true|yes|ok) *[\]=>"':.,;\)}]`
	if len(pattern) <= 200 {
		t.Fatalf("the rule is %d bytes; it no longer exercises the old cap", len(pattern))
	}
	rule := Rule{Pattern: pattern, Regex: true, Color: Green}
	if err := Validate(rule); err != nil {
		t.Fatalf("the exported rule was refused: %v", err)
	}
	set := Compile([]Rule{rule})
	if got := marked(set, "connected successfully yes"); got != "GGGGGGGGG.GGGGGGGGGGGG.GGG" {
		t.Fatalf("marked %q", got)
	}
}

func TestANoRuleSetMarksNothing(t *testing.T) {
	var set *Set
	if set.Mark([]byte("error"), make([]Color, 5)) || !set.Empty() {
		t.Fatal("a nil set marked something")
	}
}

func TestBuiltinRulesFindFailuresWarningsSuccessesAndAddresses(t *testing.T) {
	set := Compile(Builtin())
	for line, want := range map[string]string{
		"Permission denied":         "...........RRRRRR",
		"WARNING: disk almost full": "YYYYYYY..................",
		"build OK on 10.0.0.12":     "......GG....CCCCCCCCC",
		"terror and errorless":      "....................",
		"2 failed, 3 passed":        "..RRRRRR....GGGGGG",
	} {
		if got := marked(set, line); got != want {
			t.Errorf("%q: got %s want %s", line, got, want)
		}
	}
}

func TestBuiltinRulesColorWholeLogLevels(t *testing.T) {
	set := Compile(Builtin())
	for line, want := range map[string]string{
		"[debug] [INFO] [TrAcE]": "BBBBBBB.GGGGGG.MMMMMMM",
		"[WARN][ERROR][FATAL]":   "YYYYYYRRRRRRRRRRRRRR",
		"日志 [INFO]":              ".......GGGGGG",
		"[INFO INFO] [INFO: ok]": ".GGGG.GGGG...GGGG..GG.",
		"[failed] [timeout]":     ".RRRRRR...YYYYYYY.",
		"日志 DEBUG info trace":    ".......BBBBB.GGGG.MMMMM",
		"TRACE traceback":        "MMMMM.RRRRRRRRR",
		"WARN ERROR":             "YYYY.RRRRR",
	} {
		if got := marked(set, line); got != want {
			t.Errorf("%q: got %s want %s", line, got, want)
		}
	}
	const identifiers = "debugger information traced debug_mode info2 trace_id"
	if got := marked(set, identifiers); got != strings.Repeat(".", len(identifiers)) {
		t.Errorf("colored part of %q: %s", identifiers, got)
	}
}

func BenchmarkMarkABuiltinLine(b *testing.B) {
	set := Compile(Builtin())
	line := []byte("2026-10-17T10:11:12 host sshd[123]: Failed password for root from 192.168.1.20 port 22 ssh2")
	marks := make([]Color, len(line))
	b.ReportAllocs()
	for b.Loop() {
		clear(marks)
		set.Mark(line, marks)
	}
}

// regexOnly strips the fast matcher from rules, so the same rules compile to
// the expressions the fast path has to reproduce byte for byte.
func regexOnly(rules []Rule) []Rule {
	rules = append([]Rule(nil), rules...)
	for index := range rules {
		rules[index].fast = nil
	}
	return rules
}

func TestBuiltinFastPathMatchesTheExpressions(t *testing.T) {
	fast, expressions := Compile(Builtin()), Compile(regexOnly(Builtin()))
	lines := []string{
		"",
		"Failed password",
		"ERROR: failed, fatal, panic, denied, refused",
		"errorless terror errors failure",
		"ok ok ok done connected passed",
		"active (running) ",
		"active (running)x",
		"timed out retrying deprecated",
		"0.0.0.0 999.999.999.999 1.2.3.4",
		"1.2.3.4.5 a1.2.3.4 1.2.3.4b 1.2.3",
		"10.0.0.12:22 2026-10-17T10:11:12",
		"中文 error 10.0.0.12",
		"ＡＢＣ ok",
		"segmentation fault: WARNING",
		"DEBUG Info trace",
		"prefix[INFO][Debug][TRACE]suffix [WARN] [warning] [ERROR] [err] [fatal]",
		"[success] [critical] [panic] [failed] [timeout] [INFO: detail] INFO] [INFO",
		"日志 [debug] INFO TRACE traceback",
		"ubuntu@prod-01:~$ ls -la",
		"[root@web-01 /var/log]# tail -f messages",
		"(venv) alice@MacBook-Pro ~/src % git status",
		"[server01]: PS C:\\Users\\Admin> Get-Process",
		"PS /home/user> ls",
		"C:\\Program Files\\App> dir > out.txt",
		"ps aux > out.txt",
		"alice@example.com > out.txt",
		"user@host:~$HOME",
		"中文@host:~$ echo ok",
	}
	for _, line := range lines {
		if got, want := markedBy(fast, line), markedBy(expressions, line); got != want {
			t.Errorf("%q: fast %s, expressions %s", line, got, want)
		}
	}
	// A generated corpus mixes alternatives, boundaries, punctuation, dots and
	// digits in orders a hand-written table does not think of.
	vocabulary := []string{
		"error", "errors", "err", "fail", "fails", "failed", "failure", "fatal", "panic", "denied", "refused",
		"critical", "exception", "traceback", "segfault", "segmentation fault", "warn", "warning", "warnings",
		"deprecated", "timeout", "timed out", "retrying", "ok", "success", "successful", "successfully",
		"passed", "done", "connected", "active (running)", "errorless", "terror", "token", "look",
		"10.0.0.12", "1.2.3.4", "999.1.2.3", "1.2.3", "1.2.3.4.5", "a1.2.3.4", "1.2.3.4b",
		"2026-10-17", "x", "é", "中文", "\t", ":", ".", "_",
		"debug", "DEBUG", "info", "Info", "trace", "TRACE", "debugger", "information", "traced", "trace_id",
		"http://", "HTTPS://", "ws://", "ftp://h", "https://a.b/c?d=1", "xhttp://", ")", "]", ",", "?", "\"", "<", "'",
		"52:54:00:12:34:56", "52-54-00-12-34-56", "aa:bb", "AA-", "-", "fF",
		"123e4567-e89b-12d3-a456-426614174000", "deadbeef", "12d3",
		"2026/10/17", "T", "t", "Z", "z", "+08:00", "-0700", "+08", "10:11", "10:11:12", ".345", ",5", "/", "00",
		"(venv)", "[", "]", "root@host", "PS", "C:\\", "~", "$", "#", "%", ">",
	}
	random := rand.New(rand.NewSource(7))
	for trial := 0; trial < 2000; trial++ {
		var builder strings.Builder
		for part := 0; part < 1+random.Intn(10); part++ {
			builder.WriteString(vocabulary[random.Intn(len(vocabulary))])
			if random.Intn(2) == 1 {
				builder.WriteByte(' ')
			}
		}
		line := builder.String()
		if got, want := markedBy(fast, line), markedBy(expressions, line); got != want {
			t.Fatalf("%q: fast %s, expressions %s", line, got, want)
		}
	}
}

func markedBy(set *Set, line string) string {
	marks := make([]Color, len(line))
	set.Mark([]byte(line), marks)
	var out strings.Builder
	for _, slot := range marks {
		if slot == None {
			out.WriteByte('.')
		} else {
			out.WriteString(markText(slot))
		}
	}
	return out.String()
}

// A plain ASCII line must take the fast path: the expressions allocate a match
// slice, the literal matcher does not.
func TestBuiltinMarkDoesNotAllocateOnASCIILines(t *testing.T) {
	set := Compile(Builtin())
	for _, line := range [][]byte{
		[]byte("2026-10-17T10:11:12 [DEBUG] [info] trace: Failed password for root from 192.168.1.20 port 22 https://example.com/x 52:54:00:12:34:56 123e4567-e89b-12d3-a456-426614174000"),
		[]byte("(venv) ubuntu@prod-01:~/motty$ go test ./internal/highlight"),
	} {
		marks := make([]Color, len(line))
		if allocs := testing.AllocsPerRun(100, func() {
			clear(marks)
			set.Mark(line, marks)
		}); allocs != 0 {
			t.Fatalf("marking %q allocates %v times", line, allocs)
		}
	}
}

func BenchmarkMarkABuiltinPlainLine(b *testing.B) {
	set := Compile(Builtin())
	line := []byte("2026-10-17T10:11:12 host app[42]: GET /api/v1/users 200 12ms")
	marks := make([]Color, len(line))
	b.ReportAllocs()
	for b.Loop() {
		clear(marks)
		set.Mark(line, marks)
	}
}

// Every preset is a rule the user could have written, with a scanner that the
// fast path runs, and its ID names it alone: a saved file finds it by the ID.
func TestPresetsAreValidRulesWithTheirOwnIDs(t *testing.T) {
	seen := map[string]bool{}
	for _, preset := range Presets() {
		if preset.ID == "" || seen[preset.ID] {
			t.Errorf("preset ID %q is empty or repeated", preset.ID)
		}
		seen[preset.ID] = true
		if err := Validate(preset.Rule); err != nil {
			t.Errorf("%s does not validate: %v", preset.ID, err)
		}
		if preset.Rule.fast == nil {
			t.Errorf("%s has no fast matcher", preset.ID)
		}
		if found, ok := PresetByID(preset.ID); !ok || found.Rule.Pattern != preset.Rule.Pattern {
			t.Errorf("PresetByID(%q) = %+v, %v", preset.ID, found, ok)
		}
	}
	if len(Presets()) >= MaxRules {
		t.Fatalf("%d presets leave no room for the user's rules", len(Presets()))
	}
}

// The shapes find what logs print, and leave alone the text that only looks
// like it in part.
func TestPresetShapesFindAddressesIdentifiersAndTimes(t *testing.T) {
	set := Compile(Builtin())
	for line, want := range map[string]string{
		"see https://example.com/a?b=1.":           "....CCCCCCCCCCCCCCCCCCCCCCCCC.",
		"(http://example.com/x)":                   ".CCCCCCCCCCCCCCCCCCCC.",
		"https://":                                 "........",
		"link: wss://h:8080/s, ok":                 "......CCCCCCCCCCCCCC..GG",
		"ether 52:54:00:12:34:56 txq":              "......CCCCCCCCCCCCCCCCC....",
		"52-54-00-12-34-56":                        "CCCCCCCCCCCCCCCCC",
		"52:54-00:12:34:56":                        "......BBBBBBBB...", // no MAC mixes separators
		"id 123e4567-e89b-12d3-a456-426614174000":  "...MMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMM",
		"2026-11-29T10:11:12.345Z start":           "BBBBBBBBBBBBBBBBBBBBBBBB......",
		"2026/11/29 10:11 x":                       "BBBBBBBBBBBBBBBB..",
		"2026-11-29 10:11:12+08:00 x":              "BBBBBBBBBBBBBBBBBBBBBBBBB..",
		"Nov 29 10:11:12 host":                     ".......BBBBBBBB.....",
		"took 10:11:123":                           "..............",
		"build 20261129 v1.2.3":                    ".....................",
		"http://10.0.0.1/error and 10.0.0.1 error": "CCCCCCCCCCCCCCCCCCCCC.....CCCCCCCC.RRRRR",
	} {
		if got := marked(set, line); got != want {
			t.Errorf("%q:\n got %s\nwant %s", line, got, want)
		}
	}
}

func TestPromptPresetFindsCommonShellPromptsWithoutFalsePositives(t *testing.T) {
	set := Compile(Builtin())
	for line, want := range map[string]string{
		`ubuntu@prod-01:~$ ls`:                        "GGGGGGGGGGGGGGGGG...",
		`[root@web-01 /var/log]# cat a`:               "GGGGGGGGGGGGGGGGGGGGGGG......",
		`(venv) alice@mbp ~ % git status`:             "GGGGGGGGGGGGGGGGGGGG...........",
		`Administrator@WIN-SRV C:\Users\Admin> dir`:   "GGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGG....",
		`PS C:\Users\M> echo hi > out.txt`:            "GGGGGGGGGGGGGG..................",
		`[web01]: PS /root> ls`:                       "GGGGGGGGGGGGGGGGGG...",
		`PS> `:                                        "GGG.",
		`C:\Program Files\App> dir`:                   "GGGGGGGGGGGGGGGGGGGGG....",
		`ubuntu@error-host:~/fail$ grep error a.log`:  "GGGGGGGGGGGGGGGGGGGGGGGGG......RRRRR......",
		`[root@10.0.0.1 ~]# curl https://example.com`: "GGGGGGGGGGGGGGGGGG......CCCCCCCCCCCCCCCCCCC",
		`ps aux > out.txt`:                            "................",
		`ps /bin/sh > out.txt`:                        "....................",
		`alice@example.com`:                           ".................",
		`alice@example.com > out.txt`:                 "...........................",
		`alice@example.com # note`:                    "........................",
		`git@github.com:org/repo.git`:                 "...........................",
		`user@host:~$HOME`:                            "................",
		`C:\app.exe > out.txt`:                        "....................",
		`C:\app.exe>out.txt`:                          "..................",
	} {
		if got := marked(set, line); got != want {
			t.Errorf("%q:\n got %s\nwant %s", line, got, want)
		}
	}
}

func TestLogLevelTagsRespectEarlierRules(t *testing.T) {
	set := Compile(append([]Rule{{Pattern: "INFO", Color: Blue}}, Builtin()...))
	if got := marked(set, "[INFO]"); got != "GBBBBG" {
		t.Fatalf("custom color inside a log level tag: %s", got)
	}
}

func TestBuiltinFastPathKeepsUserRulePriority(t *testing.T) {
	fast := Compile(append([]Rule{{Pattern: `failed`, Color: Blue}}, Builtin()...))
	expressions := Compile(append([]Rule{{Pattern: `failed`, Color: Blue}}, regexOnly(Builtin())...))
	for _, line := range []string{"failed error", "10.0.0.12 failed", "failed failed failed"} {
		if got, want := markedBy(fast, line), markedBy(expressions, line); got != want {
			t.Errorf("%q: fast %s, expressions %s", line, got, want)
		}
	}
}

func TestBuiltinFastPathHandlesLongLines(t *testing.T) {
	line := strings.Repeat("plain text ", 100) + "error 10.0.0.12 " + strings.Repeat("tail ", 20)
	if len(line) <= fastLineLimit {
		t.Fatalf("test line is only %d bytes", len(line))
	}
	fast, expressions := Compile(Builtin()), Compile(regexOnly(Builtin()))
	if got, want := markedBy(fast, line), markedBy(expressions, line); got != want {
		t.Errorf("long line: fast %s, expressions %s", got, want)
	}
}

func TestBuiltinFastPathMatchesTheQuadExpression(t *testing.T) {
	fast, expressions := Compile(Builtin()), Compile(regexOnly(Builtin()))
	random := rand.New(rand.NewSource(11))
	alphabet := []byte("0123456789.a_ ")
	line := make([]byte, 64)
	for trial := 0; trial < 5000; trial++ {
		size := random.Intn(len(line))
		for index := 0; index < size; index++ {
			line[index] = alphabet[random.Intn(len(alphabet))]
		}
		text := string(line[:size])
		if got, want := markedBy(fast, text), markedBy(expressions, text); got != want {
			t.Fatalf("%q: fast %s, expressions %s", text, got, want)
		}
	}
}

// Each shape's scanner against its expression on lines drawn from the bytes
// that shape is made of, where a generic corpus rarely forms one.
func TestShapesMatchTheirExpressions(t *testing.T) {
	for _, test := range []struct {
		id       string
		alphabet string
	}{
		{"prompt", "()[]aPpsSc0._-@:~/$%#>\\ \t"},
		{"url", "hTtPpsSwWfF:/.,;)]}?!x<\"' _-"},
		{"mac", "0aF9:-_ x"},
		{"uuid", "0aF9-_ x"},
		{"datetime", "0123456789-/:.,tTzZ+ x_"},
		{"ipv4", "0123456789.a_ "},
	} {
		preset, ok := PresetByID(test.id)
		if !ok {
			t.Fatalf("no preset %q", test.id)
		}
		fast, expressions := Compile([]Rule{preset.Rule}), Compile(regexOnly([]Rule{preset.Rule}))
		random := rand.New(rand.NewSource(int64(len(test.id))))
		line := make([]byte, 48)
		for trial := 0; trial < 20000; trial++ {
			size := random.Intn(len(line))
			for index := 0; index < size; index++ {
				line[index] = test.alphabet[random.Intn(len(test.alphabet))]
			}
			text := string(line[:size])
			if got, want := markedBy(fast, text), markedBy(expressions, text); got != want {
				t.Fatalf("%s %q: fast %s, expressions %s", test.id, text, got, want)
			}
		}
	}
}

func FuzzBuiltinFastPathMatchesTheExpressions(f *testing.F) {
	for _, seed := range []string{
		"", "error", "errorless", "active (running) ", "active (running)x",
		"10.0.0.12", "1.2.3.4.5", "a1.2.3.4b", "中文 error 10.0.0.12",
		"segmentation fault", "timed out", "WARNING ok passed", "[INFO][WARN] [DEBUG] [error]",
		"https://example.com/a?b=1.", "(http://x)", "52:54:00:12:34:56", "52-54-00-12-34-5",
		"123e4567-e89b-12d3-a456-426614174000", "2026-11-29T10:11:12.345+08:00", "2026/11/29 10:11:12,5Z",
		"10:11:12.1x", "2026-11-29 10:11:12+0800x",
		"ubuntu@prod-01:~$ ls", "[root@web-01 ~]# ", "(venv) [a@b c] $", "(a) (b) PS C:\\Users\\M> ",
		"[srv]: PS /root> ", "C:\\Program Files> ", "ps aux > out.txt", "user@host:~$HOME",
	} {
		f.Add(seed)
	}
	fast, expressions := Compile(Builtin()), Compile(regexOnly(Builtin()))
	f.Fuzz(func(t *testing.T, line string) {
		if len(line) > 2000 {
			line = line[:2000]
		}
		if got, want := markedBy(fast, line), markedBy(expressions, line); got != want {
			t.Fatalf("%q: fast %s, expressions %s", line, got, want)
		}
	})
}

// A rule's color may be an explicit RGB value instead of one of the scheme's
// named colors, and it marks exactly like a named one.
func TestARuleCanGiveItsTextAnExplicitColor(t *testing.T) {
	ink := RGB(0x50, 0xfa, 0x7b)
	if !ink.IsCustom() || Red.IsCustom() {
		t.Fatalf("custom = %v, red custom = %v", ink.IsCustom(), Red.IsCustom())
	}
	if red, green, blue := ink.Channels(); red != 0x50 || green != 0xfa || blue != 0x7b {
		t.Fatalf("channels = %02x %02x %02x", red, green, blue)
	}
	if name := ink.Name(); name != "#50fa7b" {
		t.Fatalf("name = %q, want #50fa7b", name)
	}
	if err := Validate(Rule{Pattern: "CUSTOMKEY", Color: ink}); err != nil {
		t.Fatalf("an explicit color was refused: %v", err)
	}
	set := Compile([]Rule{{Pattern: "CUSTOMKEY", Color: ink}})
	marks := make([]Color, len("CUSTOMKEY"))
	if !set.Mark([]byte("CUSTOMKEY"), marks) {
		t.Fatal("the rule with an explicit color marked nothing")
	}
	for _, mark := range marks {
		if mark != ink {
			t.Fatalf("marks = %v, want every byte in %v", marks, ink)
		}
	}
}

func TestColorNamesReadAndWriteEveryForm(t *testing.T) {
	for name, want := range map[string]Color{
		"red":     Red,
		"CYAN":    Cyan,
		"#50fa7b": RGB(0x50, 0xfa, 0x7b),
		"#FF5555": RGB(0xff, 0x55, 0x55),
		"#abc":    RGB(0xaa, 0xbb, 0xcc),
	} {
		if got := ColorFromName(name); got != want {
			t.Errorf("ColorFromName(%q) = %v, want %v", name, got, want)
		}
	}
	for _, name := range []string{"", "purple", "none", "#12", "#12345", "#1234567", "#gggggg"} {
		if got := ColorFromName(name); got != None {
			t.Errorf("ColorFromName(%q) = %v, want none", name, got)
		}
	}
	if got := Colors(); len(got) != 6 || got[0] != Red || got[5] != Magenta {
		t.Errorf("Colors() = %v, want the six named colors in chooser order", got)
	}
}
