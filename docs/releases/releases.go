// Package releases holds the published release notes. The website's changelog
// and the application's Updates page both read these files, so a release only
// writes its notes once.
package releases

import "embed"

// Notes holds every release note, named "<version>.md" or, when the release has
// an English version, "<version>.en.md".
//
//go:embed *.md
var Notes embed.FS

// Dates holds the publication dates of the bundled releases, one
// "version YYYY-MM-DD" line each. GitHub is the source of record; releaseprep
// adds a release here when it prepares the release, so the application can show
// dates without a network request.
//
//go:embed dates.txt
var Dates string
