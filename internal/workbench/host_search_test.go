package workbench

import "testing"

func TestMatchesHostPinyinAndMixedQueries(t *testing.T) {
	host := Host{
		Label:   "北京Windows",
		Address: "10.0.0.10",
		User:    "Administrator",
		Group:   "生产环境",
		Tags:    "核心数据库",
		Notes:   "重庆备用节点",
	}

	cases := []struct {
		query string
		want  bool
	}{
		{"bj", true},
		{"beijing", true},
		{"bjwin", true},
		{"b'j", true},     // IME composition apostrophe
		{"b’j", true},     // IME right single quotation mark
		{"b'j'win", true}, // IME composition mixed pinyin+English
		{"beijingwin", true},
		{"bj win", true},
		{"windows", true},
		{"sc", true},      // Group: 生产环境
		{"hxsjk", true},   // Tags: 核心数据库
		{"cq", true},      // Notes: 重庆备用节点
		{"zq", true},      // Polyphone: 重庆
		{"10.0.0", true},  // Address literal substring
		{"bj sc", true},   // Cross-field: Label + Group
		{"sh", true},      // Group: 生产环境 (sheng...)
		{"gz", false},     // Unrelated pinyin
		{"bjsh", false},   // Mismatched mixed pinyin
		{"bk", false},     // Non-Han label stays literal
	}

	for _, tc := range cases {
		var search hostSearchGroups
		search.setQuery(tc.query, connectionAll, "")
		if got := search.matches(host); got != tc.want {
			t.Errorf("fuzzy query %q: got %v, want %v", tc.query, got, tc.want)
		}
	}

	exactCases := []struct {
		query string
		want  bool
	}{
		{"bj", false},
		{"beijing", false},
		{"bjwin", false},
		{"sc", false},
		{"cq", false},
		{"北京", true},
		{"windows", true},
		{"北京windows", true},
		{"10.0.0", true},
		{"生产", true},
	}

	for _, tc := range exactCases {
		var search hostSearchGroups
		search.setExact(true)
		search.setQuery(tc.query, connectionAll, "")
		if got := search.matches(host); got != tc.want {
			t.Errorf("exact query %q: got %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestConnectPickerSearchMode(t *testing.T) {
	label := "北京Windows"
	search := "北京windows 10.0.0.10"
	if !matchesConnectWordsMode(search, label, []string{"bj"}, false) {
		t.Fatal("expected fuzzy connect picker to match pinyin query bj")
	}
	if matchesConnectWordsMode(search, label, []string{"bj"}, true) {
		t.Fatal("expected exact connect picker to reject pinyin query bj")
	}
	if !matchesConnectWordsMode(search, label, []string{"windows"}, true) {
		t.Fatal("expected exact connect picker to match literal substring")
	}
}
