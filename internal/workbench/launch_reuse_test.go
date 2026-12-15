package workbench

import "testing"

// --reuse-window with no shell or directory asks only to bring the running
// window forward. It must leave the page and status alone instead of being
// read as an unreachable host target.
func TestReuseWindowAloneRaisesWithoutChangingPage(t *testing.T) {
	options := testOptions(t)
	options.Invalidate = func() {}
	raised := 0
	options.Raise = func() { raised++ }
	options.NewWindow = func() error {
		t.Fatal("--reuse-window alone opened a new window")
		return nil
	}
	state := newTestState(t, options)
	closeShells(t, state)
	state.Wake()
	state.activeSection = sectionSettings
	state.status = "kept"
	state.relaunchAction = relaunchNewWindow

	state.Launch([]string{"--reuse-window"})
	state.Wake()
	if raised != 1 || state.activeSection != sectionSettings || state.status != "kept" {
		t.Fatalf("after --reuse-window: raised=%d section=%d status=%q", raised, state.activeSection, state.status)
	}

	state.Launch([]string{"--background", "--reuse-window"})
	state.Wake()
	if raised != 1 || state.activeSection != sectionSettings || state.status != "kept" {
		t.Fatalf("after background --reuse-window: raised=%d section=%d status=%q", raised, state.activeSection, state.status)
	}
}
