package workbench

import (
	"fmt"
	"testing"
	"time"

	"motty/internal/remotetools"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func actionPresent(actions []components.ButtonAction, count int, id gfx.ID) bool {
	for i := 0; i < count; i++ {
		if actions[i].ID == id {
			return true
		}
	}
	return false
}

func TestRemoteCRIOOffersOnlySupportedTabsAndActions(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.remote.session = state.activeSessionID
	state.remote.collectedAt = time.Now()
	state.remote.runtimeKnown = true
	state.remote.runtime = remotetools.RuntimeCRIO

	tabs := state.containerTabs()
	if len(tabs) != 2 || tabs[0] != remoteContainers || tabs[1] != remoteImages {
		t.Fatalf("CRI-O tabs = %v", tabs)
	}
	for _, tab := range tabs {
		if tab == remoteCompose || tab == remoteVolumes || tab == remoteNetworks {
			t.Fatalf("CRI-O exposes unsupported tab %v", tab)
		}
	}
	for _, tab := range state.containerDetailTabs() {
		if tab == hitRemoteContainerDetailsNetworks {
			t.Fatal("CRI-O exposes the network details tab")
		}
	}
	state.remote.tab = remoteContainers
	state.remote.containers = []remotetools.Container{{
		ID: "a1b2c3d4e5f6", Name: "web", Image: "nginx:latest", State: "running", Status: "Up 2 minutes",
	}}
	state.remote.selected = "a1b2c3d4e5f6"
	state.rebuildRemoteRows()
	actions, count := state.remoteToolActionsMode(false)
	for _, unsupported := range []gfx.ID{hitRemotePause, hitRemoteUnpause, hitRemoteRename} {
		if actionPresent(actions[:], count, unsupported) {
			t.Fatalf("CRI-O container actions include unsupported %v", unsupported)
		}
	}
	for _, supported := range []gfx.ID{hitRemoteStart, hitRemoteStop, hitRemoteRestart, hitRemoteLogs} {
		if !actionPresent(actions[:], count, supported) {
			t.Fatalf("CRI-O container actions lack %v", supported)
		}
	}

	state.remote.tab = remoteImages
	state.remote.resources = []remotetools.Resource{
		{Key: "nginx:latest", Cells: []string{"nginx:latest", "111111111111", "50MiB", "-"}},
	}
	state.remote.selected = "nginx:latest"
	state.rebuildRemoteRows()
	actions, count = state.remoteToolActionsMode(false)
	for _, unsupported := range []gfx.ID{hitRemoteImageHistory, hitRemoteImageTag, hitRemoteExport} {
		if actionPresent(actions[:], count, unsupported) {
			t.Fatalf("CRI-O image actions include unsupported %v", unsupported)
		}
	}
	for _, supported := range []gfx.ID{hitRemotePull, hitRemoteRemove} {
		if !actionPresent(actions[:], count, supported) {
			t.Fatalf("CRI-O image actions lack %v", supported)
		}
	}
	if got := state.remoteErrorText(fmt.Errorf("%w: test", remotetools.ErrEngineUnsupported)); got != state.messages.Tools.RemoteErrEngineUnsupported {
		t.Fatalf("unsupported error text = %q", got)
	}
}
