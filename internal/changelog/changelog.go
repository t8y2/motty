// Package changelog reads the release notes published in docs/releases. It is
// the application's view of the same files the website's changelog uses.
package changelog

import (
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"motty/docs/releases"
)

// SectionKind is one of the changelog's canonical sections, in the order the
// website shows them.
type SectionKind uint8

const (
	SectionNew SectionKind = iota
	SectionImprovements
	SectionFixes
)

// Section is one titled list of changes in a release.
type Section struct {
	Kind  SectionKind
	Items []string
}

// Entry is a release's notes, already reduced to the sections its changelog
// shows: installation instructions and any other trailing sections are left out,
// as they are on the website.
type Entry struct {
	Version  string
	Sections []Section
}

var (
	versionFile = regexp.MustCompile(`^(\d+\.\d+\.\d+)\.md$`)
	dateLine    = regexp.MustCompile(`^(\d+\.\d+\.\d+) (\d{4}-\d{2}-\d{2})$`)
)

// versions is every release with notes, newest first. The files are in the
// binary and never change, so the list is read once.
var versions = sync.OnceValue(func() []string {
	entries, err := fs.ReadDir(releases.Notes, ".")
	if err != nil {
		return nil
	}
	var found []string
	for _, entry := range entries {
		if match := versionFile.FindStringSubmatch(entry.Name()); match != nil {
			found = append(found, match[1])
		}
	}
	slices.SortFunc(found, func(a, b string) int { return compareVersions(b, a) })
	return found
})

// Versions lists every release with notes, newest first. The returned slice is
// a copy the caller may change.
func Versions() []string { return slices.Clone(versions()) }

// dates maps a bundled version to its publication date, "YYYY-MM-DD".
var dates = sync.OnceValue(func() map[string]string {
	found := make(map[string]string)
	for _, line := range strings.Split(releases.Dates, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if match := dateLine.FindStringSubmatch(line); match != nil {
			found[match[1]] = match[2]
		}
	}
	return found
})

// Date returns the publication date of a bundled release as "YYYY-MM-DD".
func Date(version string) (string, bool) {
	date, ok := dates()[version]
	return date, ok
}

// Load returns the notes of a bundled release. English prefers the release's
// English notes when it has them and otherwise shows the Chinese notes, like
// the website does.
func Load(version string, english bool) (Entry, bool) {
	if !versionFile.MatchString(version + ".md") {
		return Entry{}, false
	}
	if english {
		if data, err := releases.Notes.ReadFile(version + ".en.md"); err == nil {
			return parse(version, string(data)), true
		}
	}
	data, err := releases.Notes.ReadFile(version + ".md")
	if err != nil {
		return Entry{}, false
	}
	return parse(version, string(data)), true
}

// Parse turns release notes as published, such as the feed's copy of a newer
// release, into the same sections Load returns.
func Parse(version, notes string) Entry { return parse(version, notes) }

func parse(version, body string) Entry {
	var items [3][]string
	current := -1
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			current = sectionKind(strings.TrimSpace(heading))
			continue
		}
		if current < 0 {
			continue
		}
		if item, ok := strings.CutPrefix(line, "- "); ok {
			if item = strings.TrimSpace(item); item != "" {
				items[current] = append(items[current], plainInline(item))
			}
		}
	}
	entry := Entry{Version: version}
	for kind, list := range items {
		if len(list) > 0 {
			entry.Sections = append(entry.Sections, Section{Kind: SectionKind(kind), Items: list})
		}
	}
	return entry
}

// sectionKind names the canonical section a heading belongs to, matching the
// names the website's changelog recognizes. A heading it does not know ends the
// list the notes are in, as the installation section is not part of a changelog.
func sectionKind(heading string) int {
	switch heading {
	case "新功能", "New", "New features":
		return int(SectionNew)
	case "改进", "Improved", "Improvements":
		return int(SectionImprovements)
	case "修复", "Fixed", "Fixes":
		return int(SectionFixes)
	}
	return -1
}

var (
	inlineLink = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	inlineCode = regexp.MustCompile("`([^`]+)`")
	inlineBold = regexp.MustCompile(`\*\*([^*]+)\*\*`)
)

// plainInline keeps the words of a Markdown list item and drops the markers the
// settings page's plain text cannot show: a link keeps its label, code and bold
// keep their text.
func plainInline(text string) string {
	text = inlineLink.ReplaceAllString(text, "$1")
	text = inlineCode.ReplaceAllString(text, "$1")
	return inlineBold.ReplaceAllString(text, "$1")
}

func compareVersions(a, b string) int {
	left, right := strings.Split(a, "."), strings.Split(b, ".")
	for index := 0; index < 3; index++ {
		x, y := 0, 0
		if index < len(left) {
			x, _ = strconv.Atoi(left[index])
		}
		if index < len(right) {
			y, _ = strconv.Atoi(right[index])
		}
		if x != y {
			return x - y
		}
	}
	return 0
}
