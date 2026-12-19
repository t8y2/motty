package workbench

import (
	"path/filepath"
	"strings"
)

// isMarkdownName reports whether name is a Markdown document Motty can render.
func isMarkdownName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return true
	}
	return false
}
