//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/headless"
	"motty/internal/filecontent"
	"motty/internal/sftpclient"
)

// An ANSI log opens in the document editor, paints its escape bytes as a
// visible ESC tag, and keeps the original bytes in the editor for saving.
func TestANSILogShowsEscapeTagInEditor(t *testing.T) {
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	t.Cleanup(state.Close)
	data := []byte("PLAY [coin_monitor_ct] ***\n\x1b[0;33mchanged: [172.30.129.223]\x1b[0m\n")
	decoded, err := filecontent.Decode(data, "", 10<<20)
	if err != nil {
		t.Fatalf("decode ANSI log: %v", err)
	}
	d := &fileDocument{
		owner:     state,
		cacheKey:  "ansi-log",
		name:      "run.log",
		location:  "/tmp/run.log",
		source:    state.messages.FileWindow.Local,
		previewMB: 10,
	}
	d.revision = sftpclient.NewRevision(data, "")
	d.setText(decoded, nil)
	config := d.config()
	config.Width, config.Height = 800, 600
	view, err := headless.Open(config, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(800, 600); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	labels := 0
	for _, painted := range view.Texts() {
		labels += strings.Count(painted, "ESC")
	}
	if labels != 2 {
		t.Fatalf("painted %d ESC tags, want 2; texts=%q", labels, view.Texts())
	}
	if d.editor.String() != string(data) {
		t.Fatalf("editor text = %q, want source bytes %q", d.editor.String(), data)
	}
}
