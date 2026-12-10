package workbench

import (
	"testing"

	"motty/internal/configstore"
)

// A device-local value another build wrote — here a session field this build
// does not know, plus a zero it now omits — must not make a save look like a
// concurrent edit. Adding a host rewrites the window's session list, and that
// list's stored bytes differ from what this build re-encodes; the save must
// still go through instead of reporting "configuration changed".
func TestAddingAHostAfterAWindowValueAnotherBuildWrote(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/state.json"
	if err := saveState(path, savedState{Hosts: sampleHosts}); err != nil {
		t.Fatal(err)
	}
	stored := []byte(`{"sessions":[{"label":"Dev","address":"dev.example.com","user":"me","port":0,"legacy_field":true}],"active_session":1}`)
	seed, err := configstore.Open(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Commit(configstore.Change{Local: map[string][]byte{"window-1": stored}}); err != nil {
		seed.Close()
		t.Fatal(err)
	}
	seed.Close()

	_, options := newWorld(t)
	options.StatePath = path
	options.KnownHostsPath = dir + "/known_hosts"
	options.WindowID = 1
	state := newTestState(t, options)
	if len(state.sessions) != 1 {
		t.Fatalf("the stored session was not restored: %d", len(state.sessions))
	}
	state.Click(hitAddHost)
	typeInto(state, hitDialogLabel, "Edge")
	typeInto(state, hitDialogAddress, "edge.example.com")
	typeInto(state, hitDialogUser, "ops")
	state.Click(hitDialogSubmit)
	if state.dialogError != "" || state.modal != modalNone {
		t.Fatalf("adding a host was refused: modal=%v error=%q", state.modal, state.dialogError)
	}
	found := false
	for _, host := range state.hosts {
		found = found || host.Label == "Edge"
	}
	if !found {
		t.Fatal("the added host is missing from the catalog")
	}

	again := New(state.options)
	defer again.Close()
	found = false
	for _, host := range again.hosts {
		found = found || host.Label == "Edge"
	}
	if !found {
		t.Fatal("the added host did not survive a restart")
	}
}
