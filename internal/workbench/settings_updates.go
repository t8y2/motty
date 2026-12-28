package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/changelog"
	"motty/internal/i18n"
)

// changelogPageSize is how many version rows the changelog shows at first and
// adds each time the reader asks for more.
const changelogPageSize = 5

const (
	changelogWebsiteZH = "https://motty.page/zh/changelog"
	changelogWebsiteEN = "https://motty.page/en/changelog"
)

// changelogState is what the Updates page's changelog needs between paints:
// the versions offered, how many are shown, which rows are open and the parsed
// notes of those rows.
type changelogState struct {
	// prepared says versions was built for updateRelease; a newly found release
	// adds its version to the list without re-reading the bundled ones.
	prepared      bool
	updateRelease string   // the feed's newer version without the v, or ""
	updateVersion string   // the feed's newer version as "vX.Y.Z", or ""
	versions      []string // "vX.Y.Z", newest first

	shown int             // how many versions are shown; zero means changelogPageSize
	open  map[string]bool // versions whose notes are expanded

	// entries caches parsed notes by version, keyed inside each entry by the
	// language and feed notes they were made from, so an open row is not reparsed
	// on every paint but a language change shows the other language.
	entries map[string]changelogCacheEntry

	// dateLabels caches each release date formatted in the language it was made
	// for, so painting a row does not format the date again.
	dateLabels map[changelogDateKey]string
}

type changelogDateKey struct {
	date     string
	language i18n.Language
}

type changelogCacheEntry struct {
	language i18n.Language
	notes    string
	entry    changelog.Entry
	ok       bool
}

// changelogVersions prepares the version list, adding a newer release the
// update check found to the bundled history.
func (state *State) changelogVersions() *changelogState {
	view := &state.settings.changelog
	release := ""
	if state.update.available {
		release = state.update.release.Version
	}
	if !view.prepared || view.updateRelease != release {
		available := ""
		if release != "" {
			available = "v" + release
		}
		bundled := changelog.Versions()
		versions := make([]string, 0, len(bundled)+1)
		if release != "" && !slices.Contains(bundled, release) {
			versions = append(versions, available)
		}
		for _, version := range bundled {
			versions = append(versions, "v"+version)
		}
		view.versions = versions
		view.updateRelease = release
		view.updateVersion = available
		view.prepared = true
	}
	return view
}

// changelogEntryFor returns a version's notes. A version that came from the
// update feed rather than the embedded files is parsed from its feed notes.
func (state *State) changelogEntryFor(version string) (changelog.Entry, bool) {
	view := &state.settings.changelog
	notes := ""
	if view.updateVersion != "" && version == view.updateVersion {
		notes = state.update.release.Notes
	}
	if cached, ok := view.entries[version]; ok && cached.language == state.language && cached.notes == notes {
		return cached.entry, cached.ok
	}
	raw := strings.TrimPrefix(version, "v")
	entry, ok := changelog.Load(raw, state.useEnglishChangelog())
	if !ok && view.updateVersion != "" && version == view.updateVersion {
		entry, ok = changelog.Parse(raw, notes), true
	}
	if view.entries == nil {
		view.entries = make(map[string]changelogCacheEntry)
	}
	view.entries[version] = changelogCacheEntry{language: state.language, notes: notes, entry: entry, ok: ok}
	return entry, ok
}

func (state *State) changelogSectionTitle(kind changelog.SectionKind) string {
	m := state.messages.Tools
	switch kind {
	case changelog.SectionNew:
		return m.ChangelogNew
	case changelog.SectionImprovements:
		return m.ChangelogImprovements
	case changelog.SectionFixes:
		return m.ChangelogFixes
	}
	return ""
}

var changelogMonths = [...]string{
	"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

// changelogDateLabel formats a release date like the website's changelog, in
// the current language, keeping the formatted string between paints.
func (state *State) changelogDateLabel(date string) string {
	view := &state.settings.changelog
	key := changelogDateKey{date: date, language: state.language}
	if label, ok := view.dateLabels[key]; ok {
		return label
	}
	label := state.formatChangelogDate(date)
	if view.dateLabels == nil {
		view.dateLabels = make(map[changelogDateKey]string)
	}
	view.dateLabels[key] = label
	return label
}

func (state *State) formatChangelogDate(date string) string {
	if len(date) != 10 || date[4] != '-' || date[7] != '-' {
		return ""
	}
	month := int(date[5]-'0')*10 + int(date[6]-'0')
	day := int(date[8]-'0')*10 + int(date[9]-'0')
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return ""
	}
	prefix := state.messages.Tools.ChangelogPublishedOn
	switch state.language {
	case i18n.Russian:
		return fmt.Sprintf("%s %02d.%02d.%s", prefix, day, month, date[:4])
	case i18n.English:
		return fmt.Sprintf("%s %s %d, %s", prefix, changelogMonths[month-1], day, date[:4])
	}
	return fmt.Sprintf("%s %s年%d月%d日", prefix, date[:4], month, day)
}

// The project publishes its release notes in Chinese and English only.
func (state *State) useEnglishChangelog() bool {
	return state.language != i18n.Chinese && state.language != i18n.TraditionalChinese
}

func (state *State) changelogWebsiteURL() string {
	if state.useEnglishChangelog() {
		return changelogWebsiteEN
	}
	return changelogWebsiteZH
}

// changelogRowID names one version row of the changelog list.
func changelogRowID(index int) gfx.ID { return hitChangelogRows.At(index) }

// paintChangelog declares the Updates page's changelog: a collapsed row per
// version, a batch at a time. A row's notes are read and laid out only while
// it is open. The notes come from the published files the website uses, or
// from the feed when a newer release is available, so the list needs no network
// of its own.
func (state *State) paintChangelog(page *settingsPage) {
	view := state.changelogVersions()
	if len(view.versions) == 0 {
		return
	}
	m, pal := state.messages.Tools, state.pal
	page.group(m.ChangelogTitle, func() {
		shown := page.changelogShown(view)
		for index := 0; index < shown; index++ {
			version := view.versions[index]
			open := view.open[version]
			page.separator()
			page.changelogRow(index, version, open)
			if !open {
				continue
			}
			entry, ok := state.changelogEntryFor(version)
			if !ok || len(entry.Sections) == 0 {
				page.tileBox(func() {
					ui.Paragraph(m.UpdateNotesEmpty, 0).FontSize(metrics.FontSizeS).Color(pal.muted)
				})
				continue
			}
			page.tileBox(func() {
				ui.Column().FillWidth().Gap(14).Children(func() {
					for _, section := range entry.Sections {
						ui.Column().FillWidth().Gap(6).Children(func() {
							ui.Text(state.changelogSectionTitle(section.Kind)).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
							ui.Column().FillWidth().Gap(4).Children(func() {
								for _, item := range section.Items {
									ui.Row().FillWidth().Gap(8).Items(ui.Start).Children(func() {
										ui.Text("•").FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(20).Width(12).Shrink(0)
										ui.Paragraph(item, 0).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(20).Grow(1)
									})
								}
							})
						})
					}
				})
			})
		}
		page.separator()
		ui.Row().FillWidth().MinHeight(50).PadSides(8, 14, 8, 14).Gap(8).Items(ui.Center).Justify(ui.End).Children(func() {
			if shown < len(view.versions) {
				ui.Button(m.ChangelogLoadMore).Small().Hit(hitSettingsChangelogMore, m.ChangelogLoadMore).Variant(components.ButtonDefault).Shrink(0)
			}
			ui.Button(m.ChangelogWebsite).Small().Hit(hitSettingsChangelogSite, m.ChangelogWebsite).Variant(components.ButtonDefault).Shrink(0)
		})
	})
}

// changelogShown is how many rows the current batch shows.
func (page *settingsPage) changelogShown(view *changelogState) int {
	shown := view.shown
	if shown < changelogPageSize {
		shown = changelogPageSize
	}
	return min(shown, len(view.versions))
}

// changelogRow declares one version row: its version chip, a NEW badge on the
// newest one, its publication date and a chevron that says whether its notes
// are open. Its hover and focus background spans the card and uses the card's
// corner radius, so it neither leaves a strip at the edges nor paints square
// corners over the card.
func (page *settingsPage) changelogRow(index int, version string, open bool) {
	pal := page.state.pal
	id := changelogRowID(index)
	canvas := page.canvas()
	var background gfx.Color
	if canvas != nil && canvas.Hovered() == id {
		background = pal.surfaceSoft
	}
	row := ui.Row().FillWidth().MinHeight(44).PadSides(8, 14, 8, 14).Gap(10).Items(ui.Center).Radius(radius.surface).Background(background)
	if canvas != nil && canvas.FocusVisible() == id {
		row = row.Stroke(1.5, withAlpha(pal.focus, 0.5))
	}
	page.hitOn(row, id, version, gfx.HitOptions{
		Role: gfx.RoleButton, Expandable: true, Expanded: open, Cursor: gfx.PointerCursorHand,
	})
	dateLabel := ""
	if date, ok := changelog.Date(strings.TrimPrefix(version, "v")); ok {
		dateLabel = page.state.changelogDateLabel(date)
	}
	row.Children(func() {
		chip := ui.Row().Height(24).PadSides(0, 8, 0, 8).Gap(4).Shrink(0).Items(ui.Center).Radius(radius.item).Background(pal.surfaceSoft)
		chip.Children(func() {
			ui.Icon(lucideIcons[iconTags]).Size(12, 12).Color(pal.muted).Shrink(0)
			ui.Text(version).Mono().FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text)
		})
		if index == 0 {
			badge := ui.Row().Height(18).PadSides(0, 6, 0, 6).Shrink(0).Items(ui.Center).Radius(9).Background(withAlpha(pal.accent, 0.14))
			badge.Children(func() {
				label := "NEW"
				if page.state.language == i18n.Russian {
					label = "Новая"
				}
				ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.accent)
			})
		}
		if dateLabel != "" {
			ui.Text(dateLabel).FontSize(metrics.FontSizeS).Color(pal.muted).Grow(1).Ellipsis()
		} else {
			ui.Spacer().Grow(1)
		}
		glyph := iconChevronDown
		if open {
			glyph = iconChevronUp
		}
		ui.Icon(lucideIcons[glyph]).Size(14, 14).Color(pal.muted).Shrink(0)
	})
}

// clickChangelog handles the presses of the changelog rows and its footer.
func (state *State) clickChangelog(id gfx.ID) bool {
	if id.Scope() == hitChangelogRows {
		view := state.changelogVersions()
		index := item(id)
		if index < 0 || index >= len(view.versions) {
			return true
		}
		version := view.versions[index]
		if view.open[version] {
			delete(view.open, version)
		} else {
			if view.open == nil {
				view.open = make(map[string]bool)
			}
			view.open[version] = true
		}
		return true
	}
	switch id {
	case hitSettingsChangelogMore:
		view := state.changelogVersions()
		shown := view.shown
		if shown < changelogPageSize {
			shown = changelogPageSize
		}
		view.shown = min(shown+changelogPageSize, len(view.versions))
	case hitSettingsChangelogSite:
		state.openExternal(state.changelogWebsiteURL())
	default:
		return false
	}
	return true
}
