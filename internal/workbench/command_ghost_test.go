package workbench

import (
	"testing"

	"motty/internal/completion"
)

func TestSnippetKeywordFindsMixedScriptNameInEitherScript(t *testing.T) {
	const name = "检测bbr是否开启"
	for _, line := range []string{"检测", "是否", "bbr", "检测bbr", "bbr是否"} {
		if !snippetKeyword(line, name) {
			t.Errorf("snippetKeyword(%q, %q) = false, want true", line, name)
		}
	}
	entry := snippet{Name: name, Command: "sysctl net.ipv4.tcp_congestion_control"}
	if !snippetNameKeywordCandidate("bbr", entry) {
		t.Fatal("the English keyword inside a mixed Chinese/English quick command name was not found")
	}
}

func TestSnippetKeywordKeepsLatinWordBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		line string
		want bool
	}{
		{"Deploy prod-x", "prod", true},
		{"Deploy prod-x", "prod-x", true},
		{"Deploy prod-x", "rod", false},
		{"检测prod工具", "rod", false},
		{"检测bbr是否开启", "bbrx", false},
	} {
		if got := snippetKeyword(tc.line, tc.name); got != tc.want {
			t.Errorf("snippetKeyword(%q, %q) = %v, want %v", tc.line, tc.name, got, tc.want)
		}
	}
}

// A Chinese-named quick command is named by pinyin initials or syllables
// without switching the input method on.
func TestSnippetNamePinyinCandidate(t *testing.T) {
	shutdown := snippet{Name: "关机", Command: "shutdown -h now"}
	restart := snippet{Name: "重启 nginx", Command: "systemctl restart nginx"}
	deploy := snippet{Name: "Deploy prod", Command: "echo deploy"}
	hidden := snippet{Name: "关机", Command: " shutdown -h now"}
	for _, tc := range []struct {
		name  string
		line  string
		entry snippet
		want  bool
	}{
		{"initials", "gj", shutdown, true},
		{"syllables", "guanji", shutdown, true},
		{"stretch across syllables", "uanj", shutdown, true},
		{"polyphone first reading", "zq", restart, true},
		{"polyphone other reading", "cq", restart, true},
		{"upper case is typed input", "GJ", shutdown, false},
		{"one letter is too broad", "g", shutdown, false},
		{"han is a keyword match", "关", shutdown, false},
		{"latin name has no reading", "plo", deploy, false},
		{"hidden command is never offered", "gj", hidden, false},
		{"name prefix keeps its own row", "gj", snippet{Name: "gj关机", Command: "echo hi"}, false},
	} {
		if got := snippetNamePinyinCandidate(tc.line, tc.entry); got != tc.want {
			t.Errorf("%s: snippetNamePinyinCandidate(%q, %q) = %v, want %v", tc.name, tc.line, tc.entry.Name, got, tc.want)
		}
	}
}

func TestSnippetNamePinyinOffersCompletionRow(t *testing.T) {
	state := &State{snippets: snippetsUI{list: []snippet{
		{Name: "关机", Command: "shutdown -h now"},
		{Name: "重启 nginx", Command: "systemctl restart nginx"},
	}}}
	for _, tc := range []struct{ line, command string }{
		{"gj", "shutdown -h now"},
		{"guanji", "shutdown -h now"},
		{"cq", "systemctl restart nginx"},
	} {
		var got []completion.Candidate
		state.addSnippetCandidates(tc.line, func(candidate completion.Candidate) { got = append(got, candidate) })
		if len(got) != 1 || got[0].Text != tc.command || !got[0].ReplaceLine || !got[0].Snippet {
			t.Errorf("addSnippetCandidates(%q) = %+v, want one replace-line row for %q", tc.line, got, tc.command)
		}
	}
	var got []completion.Candidate
	state.addSnippetCandidates("GJ", func(candidate completion.Candidate) { got = append(got, candidate) })
	if len(got) != 0 {
		t.Errorf("upper-case input matched pinyin rows: %+v", got)
	}
}

// A name matched by pinyin is listed once, even when it also starts with the
// typed text.
func TestSnippetNamePinyinDoesNotRepeatPrefixMatch(t *testing.T) {
	state := &State{snippets: snippetsUI{list: []snippet{
		{Name: "gj关机", Command: "echo hi"},
	}}}
	var got []completion.Candidate
	state.addSnippetCandidates("gj", func(candidate completion.Candidate) { got = append(got, candidate) })
	if len(got) != 1 {
		t.Fatalf("addSnippetCandidates(\"gj\") listed %d rows, want one: %+v", len(got), got)
	}
}

// A multi-line shell script that parses a URL assigns "authority"; that is not
// a secret key, so the quick command naming it must still be offered by its
// Chinese name and by pinyin (#3396).
func TestSnippetNameOfferedWhenCommandMentionsAuthority(t *testing.T) {
	script := "url=https://example.com\nauthority=\"${url#*://}\"\ncurl -sS \"$url\"\n"
	state := &State{snippets: snippetsUI{list: []snippet{
		{Name: "网站健康检查", Command: script},
		{Name: "指定域名健康检查", Command: script},
		{Name: "密钥命令", Command: "passwd=hunter2"},
	}}}
	for _, tc := range []struct {
		line  string
		index int
	}{
		{"网站健康检查", 0},
		{"网站", 0},
		{"wzjkjc", 0},
		{"指定域名", 1},
		{"zdymjkjc", 1},
	} {
		var got []completion.Candidate
		state.addSnippetCandidates(tc.line, func(candidate completion.Candidate) { got = append(got, candidate) })
		if len(got) != 1 || !got[0].SnippetSend || got[0].SnippetIndex != tc.index {
			t.Errorf("addSnippetCandidates(%q) = %+v, want one send row for snippet %d", tc.line, got, tc.index)
		}
	}
	var secret []completion.Candidate
	state.addSnippetCandidates("密钥", func(candidate completion.Candidate) { secret = append(secret, candidate) })
	if len(secret) != 0 {
		t.Errorf("a secret-looking command was offered by name: %+v", secret)
	}
}
