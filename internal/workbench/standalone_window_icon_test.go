package workbench

import (
	"bytes"
	"testing"
)

func TestStandaloneWindowConfigsUseCustomIconColor(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	defaultIcon := AppIcon()

	if !state.setIconColor(iconBlue) {
		t.Fatal("setIconColor(iconBlue) returned false")
	}
	blueIcon := state.WindowIcon()
	if bytes.Equal(blueIcon.RGBA, defaultIcon.RGBA) {
		t.Fatal("blue WindowIcon pixels match default mint AppIcon")
	}

	remote := &remoteToolsWindow{owner: state, mode: remoteModeContainers}
	remote.ui.language, remote.ui.messages = state.language, state.messages
	remote.ui.appearance, remote.ui.pal, remote.ui.theme = state.appearance, state.pal, state.theme
	if got := remote.config().Icon; !bytes.Equal(got.RGBA, blueIcon.RGBA) {
		t.Fatal("remote tools standalone window did not use the configured custom icon color")
	}

	doc := &fileDocument{owner: state, cacheKey: "doc-1", name: "app.conf", source: "local"}
	if got := doc.config().Icon; !bytes.Equal(got.RGBA, blueIcon.RGBA) {
		t.Fatal("file document standalone window did not use the configured custom icon color")
	}
	if got := doc.comparisonConfig().Icon; !bytes.Equal(got.RGBA, blueIcon.RGBA) {
		t.Fatal("file comparison standalone window did not use the configured custom icon color")
	}

	manager := &fileWindowManager{
		documents: map[string]*fileDocument{"doc-1": doc},
		order:     []string{"doc-1"},
	}
	if got := manager.config().Icon; !bytes.Equal(got.RGBA, blueIcon.RGBA) {
		t.Fatal("file editor standalone window did not use the configured custom icon color")
	}

	// Nil-safe fallbacks keep default artwork when no owner state is attached.
	if got := (&fileWindowManager{}).config().Icon; !bytes.Equal(got.RGBA, defaultIcon.RGBA) {
		t.Fatal("empty fileWindowManager did not fall back to default AppIcon")
	}
	var nilState *State
	if got := nilState.WindowIcon(); !bytes.Equal(got.RGBA, defaultIcon.RGBA) {
		t.Fatal("nil State.WindowIcon did not fall back to default AppIcon")
	}
}
