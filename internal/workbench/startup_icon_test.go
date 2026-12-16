package workbench

import (
	"bytes"
	"path/filepath"
	"testing"
)

// The launcher reads the saved logo color before a workbench exists; it must
// match the default until a color is saved, then follow the saved choice.
func TestStartupIconReadsTheSavedIconColor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	defaultIcon := AppIcon()
	if got := StartupIcon(path); !bytes.Equal(got.RGBA, defaultIcon.RGBA) {
		t.Fatal("an unsaved icon color did not keep the default icon")
	}
	setLocalConfigValue(t, path, localKey, []byte(`{"icon_color":"blue"}`))
	if got := StartupIcon(path); got.Size != defaultIcon.Size || bytes.Equal(got.RGBA, defaultIcon.RGBA) {
		t.Fatal("the saved blue icon color was not used before a window exists")
	}
}
