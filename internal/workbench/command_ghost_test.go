package workbench

import "testing"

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
