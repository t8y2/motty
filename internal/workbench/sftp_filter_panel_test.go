package workbench

import (
	"strings"
	"testing"
	"time"
)

func TestSFTPFilterQuickControlsRewriteQuery(t *testing.T) {
	base := mustFilterQuery(t, "报告 ext:log size:>1.5GB age:<=24h")
	k := base.toggleKind(sftpKindFile)
	if got := k.render(); !strings.Contains(got, "kind:file") || !strings.Contains(got, "报告") || !strings.Contains(got, "ext:log") || !strings.Contains(got, "size:>") || !strings.Contains(got, "age:<=24h") {
		t.Fatalf("toggle file render = %q", got)
	}
	k = k.toggleKind(sftpKindFolder)
	if got := k.render(); !strings.Contains(got, "kind:file,folder") {
		t.Fatalf("toggle folder render = %q", got)
	}
	k = k.toggleKind(sftpKindFile)
	if got := k.render(); !strings.Contains(got, "kind:folder") || strings.Contains(got, "kind:file") {
		t.Fatalf("second toggle file render = %q", got)
	}
	if strings.Contains(base.render(), "kind:") {
		t.Fatalf("toggle mutated its receiver: %q", base.render())
	}

	typed := base.toggleType(sftpCategoryImage).toggleType(sftpCategoryCode)
	if got := typed.render(); !strings.Contains(got, "type:image,code") || strings.Contains(base.render(), "type:") {
		t.Fatalf("type render = %q base=%q", got, base.render())
	}
	if got := typed.toggleType(sftpCategoryImage).render(); !strings.Contains(got, "type:code") {
		t.Fatalf("untoggle type image render = %q", got)
	}

	sized := base.toggleSizePreset(sftpSizeGE, 1<<20)
	if got := sized.render(); !strings.Contains(got, "size:>=1MB") || strings.Contains(got, "size:>1.5GB") || strings.Contains(got, "age:<=24h") == false {
		t.Fatalf("size preset render = %q", got)
	}
	if !sized.sizePresetActive(sftpSizeGE, 1<<20) || sized.sizePresetActive(sftpSizeLT, 1<<20) || !base.sizePresetActive(sftpSizeGT, 1536<<20) {
		t.Fatalf("size preset active states wrong: sized=%q base=%q", sized.render(), base.render())
	}
	clearedSize := sized.toggleSizePreset(sftpSizeGE, 1<<20)
	if strings.Contains(clearedSize.render(), "size:") || clearedSize.sizePresetActive(sftpSizeGE, 1<<20) {
		t.Fatalf("second size toggle did not clear: %q", clearedSize.render())
	}
	small := clearedSize.toggleSizePreset(sftpSizeLT, 1<<20)
	if !small.sizePresetActive(sftpSizeLT, 1<<20) || small.sizePresetActive(sftpSizeGE, 1<<20) || !strings.Contains(small.render(), "size:<1MB") {
		t.Fatalf("small preset = %q", small.render())
	}

	aged := base.toggleAgePreset(7 * 24 * time.Hour)
	if got := aged.render(); !strings.Contains(got, "age:<=7d") || strings.Contains(got, "age:<=24h") || !aged.agePresetActive(7*24*time.Hour) || aged.agePresetActive(24*time.Hour) {
		t.Fatalf("age preset render = %q", got)
	}
	clearedAge := aged.toggleAgePreset(7 * 24 * time.Hour)
	if strings.Contains(clearedAge.render(), "age:") || strings.Contains(clearedAge.render(), "mtime:") {
		t.Fatalf("second age toggle did not clear: %q", clearedAge.render())
	}
	today := clearedAge.toggleTodayPreset("2026-12-17")
	if got := today.render(); !strings.Contains(got, "mtime:2026-12-17") || strings.Contains(got, "age:") || !today.todayPresetActive("2026-12-17") || today.agePresetActive(24*time.Hour) {
		t.Fatalf("today preset render = %q", got)
	}
	if got := today.toggleTodayPreset("2026-12-17").render(); strings.Contains(got, "mtime:") || strings.Contains(got, "age:") {
		t.Fatalf("second today toggle did not clear: %q", got)
	}
	customRange := mustFilterQuery(t, "age:>=7d age:<=30d")
	if !customRange.advanced() || customRange.agePresetActive(24*time.Hour) || customRange.agePresetActive(7*24*time.Hour) || customRange.agePresetActive(30*24*time.Hour) || customRange.todayPresetActive("2026-12-17") {
		t.Fatalf("custom age range mistaken for a preset: %q", customRange.render())
	}
	if got := customRange.toggleSizePreset(sftpSizeGE, 1<<20).render(); !strings.Contains(got, "age:>=7d age:<=30d") {
		t.Fatalf("size toggle disturbed custom time: %q", got)
	}

	exts, err := parseSFTPFilterExtDraft("LOG, .png, tar.gz, png")
	if err != nil || strings.Join(exts, ",") != "log,png,tar.gz" {
		t.Fatalf("draft extensions = %v err=%v", exts, err)
	}
	extended, err := base.setExtensions(exts)
	if err != nil || !strings.Contains(extended.render(), "ext:log,png,tar.gz") || strings.Count(extended.render(), "ext:") != 1 {
		t.Fatalf("setExtensions render = %q err=%v", extended.render(), err)
	}
	if got := extended.clearAdvanced().render(); got != "报告" || !strings.HasPrefix(extended.render(), "报告 ") {
		t.Fatalf("clearAdvanced = %q from %q", got, extended.render())
	}
	if got := mustFilterQuery(t, "abc").clearAdvanced().render(); got != "abc" {
		t.Fatalf("legacy clearAdvanced = %q", got)
	}
	if got := base.clearAdvanced().advanced(); got {
		t.Fatal("clearAdvanced left advanced state")
	}

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	entry := regularEntry("报告.log", 2<<20, now.Add(-time.Hour))
	for name, query := range map[string]sftpFilterQuery{"typed": typed, "sized": sized, "aged": aged, "today": today} {
		again, parseErr := parseSFTPFilterQuery(query.render())
		if parseErr != nil {
			t.Fatalf("%s render %q did not parse: %v", name, query.render(), parseErr)
		}
		if query.match(entry, entry.Name, now) != again.match(entry, entry.Name, now) {
			t.Errorf("%s round trip changed match: %q", name, query.render())
		}
	}
}

func TestSFTPFilterExtensionDraft(t *testing.T) {
	for _, test := range []struct {
		draft string
		want  string
	}{
		{" log, .PNG , tar.gz ,", "log,png,tar.gz"},
		{"", ""}, {"   ", ""}, {",", ""}, {"log", "log"}, {"log,,png", "log,png"},
	} {
		got, err := parseSFTPFilterExtDraft(test.draft)
		if err != nil || strings.Join(got, ",") != test.want {
			t.Errorf("draft %q = %v err=%v want %q", test.draft, got, err, test.want)
		}
	}
	original := mustFilterQuery(t, "报告 ext:log")
	for _, draft := range []string{"tar.", "a..b", "log,..png", "log,.", "a b", ".."} {
		got, err := parseSFTPFilterExtDraft(draft)
		if err == nil || err.Kind != sftpFilterErrBadExtension || got != nil {
			t.Errorf("invalid draft %q = %v,%+v", draft, got, err)
		}
		if _, setErr := original.setExtensions([]string{draft}); setErr == nil || original.render() != "报告 ext:log" {
			t.Errorf("invalid setExtensions %q mutated query or succeeded: %q err=%v", draft, original.render(), setErr)
		}
	}
}

func TestSFTPFilterFitQuery(t *testing.T) {
	short := mustFilterQuery(t, "size:>=1MB")
	if text, ok := fitSFTPFilterQuery(short); !ok || text != "size:>=1MB" {
		t.Fatalf("short fit = %q,%v", text, ok)
	}
	runes := mustFilterQuery(t, strings.Repeat("报", 250)+" size:>=1MB")
	text, ok := fitSFTPFilterQuery(runes)
	if ok {
		t.Fatalf("overlong rune query accepted: %d runes %q", len([]rune(text)), text)
	}
	if len([]rune(text)) <= sftpFilterMaxRunes || len(text) <= sftpFilterMaxRunes {
		t.Fatalf("test did not exceed rune limit while bytes wording: runes=%d bytes=%d", len([]rune(text)), len(text))
	}
	exact := sftpFilterQuery{legacy: true, name: strings.Repeat("a", sftpFilterMaxRunes)}
	if text, ok := fitSFTPFilterQuery(exact); !ok || len([]rune(text)) != sftpFilterMaxRunes {
		t.Fatalf("exact limit rejected: runes=%d ok=%v", len([]rune(text)), ok)
	}
	over := sftpFilterQuery{legacy: true, name: strings.Repeat("a", sftpFilterMaxRunes+1)}
	if _, ok := fitSFTPFilterQuery(over); ok {
		t.Fatal("limit+1 accepted")
	}
}
