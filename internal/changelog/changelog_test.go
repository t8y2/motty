package changelog

import (
	"slices"
	"testing"
)

func TestVersionsAreNewestFirst(t *testing.T) {
	versions := Versions()
	if len(versions) == 0 {
		t.Fatal("no release notes")
	}
	for index := 1; index < len(versions); index++ {
		if compareVersions(versions[index-1], versions[index]) <= 0 {
			t.Fatalf("%q comes before %q", versions[index-1], versions[index])
		}
	}
}

func TestEveryBundledReleaseHasADate(t *testing.T) {
	versions := Versions()
	if len(versions) == 0 {
		t.Fatal("no release notes")
	}
	for _, version := range versions {
		date, ok := Date(version)
		if !ok || !dateLine.MatchString(version+" "+date) {
			t.Fatalf("release %s has date %q; every bundled release needs one in docs/releases/dates.txt", version, date)
		}
	}
}

func TestLoadKeepsCanonicalSectionsAndDropsInstall(t *testing.T) {
	// 0.1.3 lists its sections in a different order in the file; the changelog
	// shows them in the shared order and leaves the installation section out.
	entry, ok := Load("0.1.3", false)
	if !ok {
		t.Fatal("0.1.3 has no notes")
	}
	if len(entry.Sections) != 3 {
		t.Fatalf("sections = %d, want new, improvements, fixes", len(entry.Sections))
	}
	for index, want := range []SectionKind{SectionNew, SectionImprovements, SectionFixes} {
		if got := entry.Sections[index].Kind; got != want {
			t.Fatalf("section %d is kind %d, want %d", index, got, want)
		}
		if len(entry.Sections[index].Items) == 0 {
			t.Fatalf("section %d is empty", index)
		}
	}
}

func TestLoadPrefersEnglishWhenTheReleaseHasIt(t *testing.T) {
	english, ok := Load("0.3.9", true)
	if !ok {
		t.Fatal("0.3.9 has no notes")
	}
	chinese, _ := Load("0.3.9", false)
	if slices.Equal(english.Sections[0].Items, chinese.Sections[0].Items) {
		t.Fatal("English notes fell back to the Chinese text although the release has them")
	}
	// A release without English notes still has a changelog entry.
	if fallback, ok := Load("0.5.3", true); !ok || len(fallback.Sections) == 0 {
		t.Fatal("English fallback for a Chinese-only release has no notes")
	}
}

func TestParseDropsInlineMarkersAndUnknownSections(t *testing.T) {
	entry := Parse("9.9.9", "## 新功能\n\n- 打开 `motty mcp-serve`，见 [文档](https://example.com) 和 **重点**。\n\n## 安装\n\n- 不进入更新日志。\n\n## 修复\n\n- 修好一件事。\n")
	if len(entry.Sections) != 2 || entry.Sections[0].Kind != SectionNew || entry.Sections[1].Kind != SectionFixes {
		t.Fatalf("sections = %+v", entry.Sections)
	}
	got := entry.Sections[0].Items[0]
	want := "打开 motty mcp-serve，见 文档 和 重点。"
	if got != want {
		t.Fatalf("item = %q, want %q", got, want)
	}
	if len(entry.Sections[1].Items) != 1 || entry.Sections[1].Items[0] != "修好一件事。" {
		t.Fatalf("fixes = %q", entry.Sections[1].Items)
	}
}
