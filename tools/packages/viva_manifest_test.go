package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/tools/manifest"
)

func TestLinuxPackageOmitsMarkdownFileAssociation(t *testing.T) {
	root := filepath.Join("..", "..")
	source, err := os.ReadFile(filepath.Join(root, "viva.toml"))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := manifest.Parse(manifest.FileName, root, string(source))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, kind := range loaded.App.FileTypes {
		if len(kind.Extensions) > 0 && kind.EnabledOn("linux") {
			t.Errorf("Linux package still registers %s (%v)", kind.Name, kind.Extensions)
		}
		if kind.Name != "Markdown document" {
			continue
		}
		found = true
		if !kind.EnabledOn("darwin") || !kind.EnabledOn("windows") || kind.EnabledOn("linux") {
			t.Errorf("Markdown platforms = %v, want darwin and windows only", kind.Platforms)
		}
		if kind.MIME == "text/markdown" {
			t.Errorf("Markdown MIME = %q, want no shared text/markdown association", kind.MIME)
		}
		if kind.UTI != "net.daringfireball.markdown" {
			t.Errorf("Markdown UTI = %q, want net.daringfireball.markdown", kind.UTI)
		}
	}
	if !found {
		t.Fatal("viva.toml has no Markdown document file type")
	}
}
