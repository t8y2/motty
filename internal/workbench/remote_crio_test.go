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

func TestRemoteCRIOffersOnlySupportedTabsAndActions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runtime remotetools.Runtime
	}{
		{"CRI-O", remotetools.RuntimeCRIO},
		{"containerd CRI", remotetools.RuntimeContainerdCRI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testRemoteCRIOffersOnlySupportedTabsAndActions(t, tc.runtime)
		})
	}
}

func testRemoteCRIOffersOnlySupportedTabsAndActions(t *testing.T, runtime remotetools.Runtime) {
	state, _, _, _ := liveSession(t)
	state.remote.session = state.activeSessionID
	state.remote.collectedAt = time.Now()
	state.remote.runtimeKnown = true
	state.remote.runtime = runtime

	tabs := state.containerTabs()
	if len(tabs) != 2 || tabs[0] != remoteContainers || tabs[1] != remoteImages {
		t.Fatalf("CRI tabs = %v", tabs)
	}
	for _, tab := range tabs {
		if tab == remoteCompose || tab == remoteVolumes || tab == remoteNetworks {
			t.Fatalf("CRI exposes unsupported tab %v", tab)
		}
	}
	for _, tab := range state.containerDetailTabs() {
		if tab == hitRemoteContainerDetailsNetworks {
			t.Fatal("CRI exposes the network details tab")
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
			t.Fatalf("CRI container actions include unsupported %v", unsupported)
		}
	}
	for _, supported := range []gfx.ID{hitRemoteStart, hitRemoteStop, hitRemoteRestart, hitRemoteLogs} {
		if !actionPresent(actions[:], count, supported) {
			t.Fatalf("CRI container actions lack %v", supported)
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
			t.Fatalf("CRI image actions include unsupported %v", unsupported)
		}
	}
	for _, supported := range []gfx.ID{hitRemotePull, hitRemoteRemove} {
		if !actionPresent(actions[:], count, supported) {
			t.Fatalf("CRI image actions lack %v", supported)
		}
	}
	if got := state.remoteErrorText(fmt.Errorf("%w: test", remotetools.ErrEngineUnsupported)); got != state.messages.Tools.RemoteErrEngineUnsupported {
		t.Fatalf("unsupported error text = %q", got)
	}
}

// A Kubernetes node reached through nerdctl keeps the full engine UI; only the
// CRI runtimes lose the tabs and actions their API cannot serve.
func TestRemoteKubernetesNerdctlIsNotRestrictedToCRITabs(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.remote.runtimeKnown = true
	state.remote.runtime = remotetools.RuntimeContainerdK8s
	if got := state.containerTabs(); len(got) != len(containerTabChoices) {
		t.Fatalf("Kubernetes nerdctl tabs = %v", got)
	}
	if state.remoteCRI() {
		t.Fatal("Kubernetes nerdctl was treated as a CRI runtime")
	}
}
