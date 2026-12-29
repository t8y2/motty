package workbench

import (
	"os"
	"path/filepath"
	"strings"
)

// IsMarkdownLaunch reports whether args consist solely of existing Markdown
// files to open in the Notes section.
func IsMarkdownLaunch(args []string) bool {
	_, ok := markdownLaunchPaths(args)
	return ok
}

// SplitFileLaunchBatch classifies an external open batch (such as macOS Finder
// selecting both folders and Markdown files together) into Markdown document
// paths and local directory paths, preserving each group's order. If any
// non-flag argument is neither a Markdown file nor an existing directory (or
// an unknown option switch is present), it returns ok=false so the caller can
// fall through to other launch parsers.
func SplitFileLaunchBatch(args []string) (markdown, dirs []string, ok bool) {
	for _, raw := range args {
		switch raw {
		case "", "--background", "-ssh":
			continue
		}
		if strings.HasPrefix(raw, "-") {
			return nil, nil, false
		}
		info, err := os.Stat(raw)
		if err != nil {
			return nil, nil, false
		}
		resolved := raw
		if !filepath.IsAbs(resolved) {
			resolved, err = filepath.Abs(resolved)
			if err != nil {
				return nil, nil, false
			}
		}
		resolved = filepath.Clean(resolved)
		switch {
		case info.IsDir():
			dirs = append(dirs, resolved)
		case info.Mode().IsRegular() && isMarkdownName(raw):
			markdown = append(markdown, resolved)
		default:
			return nil, nil, false
		}
	}
	return markdown, dirs, len(markdown) > 0 || len(dirs) > 0
}

// markdownLaunchPaths reports whether args name existing Markdown files to link
// as notes. The operating system uses this path when Motty is chosen from Open
// with or as the default application for .md and .markdown. A bare name that is
// not a file is left for the usual connection parser.
func markdownLaunchPaths(args []string) ([]string, bool) {
	var paths []string
	for _, path := range args {
		switch path {
		case "", "--background", "-ssh":
			continue
		}
		if !isMarkdownName(path) {
			return nil, false
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, false
		}
		if !filepath.IsAbs(path) {
			path, err = filepath.Abs(path)
			if err != nil {
				return nil, false
			}
		}
		paths = append(paths, filepath.Clean(path))
	}
	return paths, len(paths) > 0
}

// openMarkdownFiles links documents the system opened with Motty. A linked note
// keeps the file as its source, so the same file opened again selects the
// existing note instead of creating another.
func (state *State) openMarkdownFiles(paths []string) {
	if !state.flushNoteDraft() {
		return
	}
	state.setActiveSection(sectionNotes)
	state.noteLinksRecheck()
	state.refreshNoteHosts()
	state.linkNotePaths(paths)
}
