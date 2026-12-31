package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/changelog"
	"motty/internal/i18n"
	"motty/internal/update"
)

func TestRussianChangelogUsesInternationalSiteAndLocalDate(t *testing.T) {
	state := newTestState(t, withSystemLanguages(freshOptions(t), "ru"))
	if got := state.changelogWebsiteURL(); got != changelogWebsiteEN {
		t.Errorf("Russian release notes link = %q", got)
	}
	if got := state.changelogDateLabel("2026-03-09"); !strings.HasSuffix(got, " 09.03.2026") {
		t.Errorf("Russian release date = %q", got)
	}
}

func TestUpdatesPageShowsTheChangelog(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.update.release = update.Release{Version: "9.9.9", Notes: "## New\n\n- A newer thing.\n"}
	state.update.available = true
	state.selectSettingsCategory(settingsUpdates)
	paint := func(size gfx.Size) (*gfx.Canvas, []string) {
		canvas := new(gfx.Canvas)
		state.Paint(canvas, size)
		return canvas, textsOf(canvas)
	}
	canvas, texts := paint(gfx.Size{Width: 1400, Height: 12000})
	m := state.messages.Tools
	if !contains(texts, m.ChangelogTitle) || !contains(texts, "v9.9.9") || !contains(texts, m.ChangelogLoadMore) {
		t.Fatalf("the changelog does not list versions: %q", texts)
	}
	firstBundled := changelog.Versions()[0]
	if date, ok := changelog.Date(firstBundled); !ok || !contains(texts, state.changelogDateLabel(date)) {
		t.Fatalf("the changelog does not show the release date of v%s: %q", firstBundled, texts)
	}
	if contains(texts, "A newer thing.") || len(state.settings.changelog.entries) != 0 {
		t.Fatal("the changelog read notes before a version row was opened")
	}
	if _, ok := hitByID(canvas, changelogRowID(0)); !ok {
		t.Fatal("the first version row is not a target")
	}
	if _, ok := hitByID(canvas, changelogRowID(changelogPageSize)); ok {
		t.Fatal("the changelog painted more than its first batch")
	}
	if _, ok := hitByID(canvas, hitSettingsChangelogSite); !ok {
		t.Fatal("the changelog has no link to the website")
	}
	if _, ok := hitByID(canvas, hitSettingsUpdateCheck); !ok {
		t.Fatal("the Updates page has no update check")
	}
	// Opening a row reads and shows its notes; closing it hides them again.
	state.Click(changelogRowID(0))
	canvas, texts = paint(gfx.Size{Width: 1400, Height: 12000})
	if !contains(texts, m.ChangelogNew) || !contains(texts, "A newer thing.") {
		t.Fatalf("the opened version's notes are not shown: %q", texts)
	}
	state.Click(changelogRowID(0))
	canvas, texts = paint(gfx.Size{Width: 1400, Height: 12000})
	if contains(texts, "A newer thing.") {
		t.Fatal("closing the row kept its notes on the page")
	}
	// A bundled version opens its own notes.
	view := state.changelogVersions()
	index := slices.Index(view.versions, "v"+update.Current)
	if index < 0 {
		t.Fatalf("the running version v%s is not in the changelog list %q", update.Current, view.versions)
	}
	state.Click(changelogRowID(index))
	canvas, texts = paint(gfx.Size{Width: 1400, Height: 12000})
	entry, ok := changelog.Load(update.Current, true)
	if !ok || len(entry.Sections) == 0 || len(entry.Sections[0].Items) == 0 {
		t.Fatalf("no bundled notes for the running version %q", update.Current)
	}
	if item := entry.Sections[0].Items[0]; !containsChangelogItem(texts, item) {
		t.Fatalf("the running version's note %q is not shown: %q", item, texts)
	}
	// Loading more shows the next batch of versions.
	if _, ok := hitByID(canvas, hitSettingsChangelogMore); !ok {
		t.Fatal("the changelog has no load more button while more versions remain")
	}
	state.Click(hitSettingsChangelogMore)
	canvas, _ = paint(gfx.Size{Width: 1400, Height: 12000})
	if _, ok := hitByID(canvas, changelogRowID(changelogPageSize)); !ok {
		t.Fatal("loading more did not show the next version row")
	}
	// About no longer holds the update controls.
	state.selectSettingsCategory(settingsAbout)
	canvas, _ = paint(gfx.Size{Width: 1400, Height: 4000})
	if _, ok := hitByID(canvas, hitSettingsUpdateCheck); ok {
		t.Fatal("About still shows the update check")
	}
}

// A paragraph paints one text per line, dropping spaces at line breaks.
// Match the whole item across consecutive lines, including breaks within CJK text.
func containsChangelogItem(texts []string, item string) bool {
	for i := range texts {
		rest := item
		for _, line := range texts[i:] {
			next, ok := strings.CutPrefix(rest, line)
			if !ok {
				break
			}
			rest = strings.TrimLeft(next, " ")
			if rest == "" {
				return true
			}
		}
	}
	return false
}

func BenchmarkPaintSettingsUpdates(b *testing.B) {
	for _, name := range []string{"collapsed", "expanded"} {
		b.Run(name, func(b *testing.B) {
			state := newTestState(b, testOptions(b))
			state.setLanguage(i18n.English)
			state.Click(hitSettings)
			state.selectSettingsCategory(settingsUpdates)
			if name == "expanded" {
				state.settings.changelog.open = map[string]bool{"v" + update.Current: true}
			}
			var canvas gfx.Canvas
			size := gfx.Size{Width: 1400, Height: 900}
			state.Paint(&canvas, size)
			b.ReportAllocs()
			for b.Loop() {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
		})
	}
}

func BenchmarkChangelogLoad(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		changelog.Load(update.Current, true)
	}
}
