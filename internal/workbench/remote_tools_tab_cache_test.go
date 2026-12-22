package workbench

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// Opening the container manager reads both containers and images; switching to
// images then shows the prefetched listing without running the command again.
func TestOpeningContainerToolsLoadsContainersAndImages(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool {
		return !state.remote.loading && len(state.remote.rows) == 2 &&
			state.remote.tabCache[remoteImages].attempted && state.remote.tabReads[remoteImages] == 0
	})
	imagesReads := server.ranPart("images --format")
	if imagesReads != 1 {
		t.Fatalf("images listing ran %d times while containers were shown, want its prefetch once", imagesReads)
	}
	state.remote.tab = remoteImages
	state.applyRemoteTab()
	if state.remote.loading {
		t.Fatal("switching to prefetched images showed a loading state")
	}
	if len(state.remote.rows) != 2 {
		t.Fatalf("images rows after switching = %d, want 2 from the prefetch", len(state.remote.rows))
	}
	if got := server.ranPart("images --format"); got != imagesReads {
		t.Fatalf("switching to images ran its listing again (%d reads before, %d after)", imagesReads, got)
	}
}

// A read still in flight when the user switches away is kept: switching back
// waits for that same read instead of starting it a second time, and its
// answer lands in the tab's cache even while another tab is shown.
func TestSwitchingTabsKeepsInFlightRead(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	imagesStarted := make(chan struct{})
	releaseImages := make(chan struct{})
	var imagesOnce sync.Once
	var imagesMu sync.Mutex
	imagesRuns := 0
	imageReads := func() int {
		imagesMu.Lock()
		defer imagesMu.Unlock()
		return imagesRuns
	}
	fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
		if strings.Contains(unwrapRemoteShell(command), "images --format") {
			imagesMu.Lock()
			imagesRuns++
			imagesMu.Unlock()
			imagesOnce.Do(func() { close(imagesStarted) })
			<-releaseImages
		}
		return server.run(ctx, command, limit)
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	awaitRemoteCommand(t, imagesStarted, "the prefetched images read")

	state.remote.tab = remoteImages
	state.applyRemoteTab()
	if !state.remote.loading {
		t.Fatal("switching to a tab mid-read did not show its loading state")
	}
	state.remote.tab = remoteContainers
	state.applyRemoteTab()
	if state.remote.loading || len(state.remote.rows) != 2 {
		t.Fatalf("switching back to cached containers: loading=%v rows=%d, want cached rows", state.remote.loading, len(state.remote.rows))
	}
	if got := imageReads(); got != 1 {
		t.Fatalf("returning to containers restarted the images read: %d listings ran, want 1", got)
	}

	close(releaseImages)
	waitFor(t, state, func() bool {
		return state.remote.tabCache[remoteImages].attempted && state.remote.tabReads[remoteImages] == 0
	})
	state.remote.tab = remoteImages
	state.applyRemoteTab()
	if state.remote.loading {
		t.Fatal("switching to images after its read finished in the background shows loading")
	}
	if len(state.remote.rows) != 2 {
		t.Fatalf("images rows from the read finished while hidden = %d, want 2", len(state.remote.rows))
	}
	if got := imageReads(); got != 1 {
		t.Fatalf("images listing ran %d times in total, want once", got)
	}
}
