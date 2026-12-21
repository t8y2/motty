package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/configstore"
)

// TestExternalHostWriteReloadsDesktop guards #3254: a host written into the
// store by another process (mcp-serve's host_edit) must appear in a window that
// is already open. The watch wakes once per burst until its pending names are
// drained, so the first external write must not silence every later one.
func TestExternalHostWriteReloadsDesktop(t *testing.T) {
	_, options := newWorld(t)
	aiPath := filepath.Join(filepath.Dir(options.StatePath), "ai.db")
	options.AIStorePath = aiPath
	db, err := store.Open(aiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(agentModeSetting, AgentModeAllowAll); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.Wake()
	hub := NewAIHub(aiPath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()

	deadline := time.Now().Add(5 * time.Second)
	for {
		hub.mu.Lock()
		watching := hub.notesWatch != nil
		hub.mu.Unlock()
		if watching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the configuration directory is not being watched")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Another connection, like the separate mcp-serve process, adds a host.
	other, err := configstore.Open(options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	addExternalHost := func(label string) {
		t.Helper()
		entries, local, err := other.Load()
		if err != nil {
			t.Fatal(err)
		}
		previous, base, err := joinState(entries, local[localKey])
		if err != nil {
			t.Fatal(err)
		}
		edited := cloneCatalogState(previous)
		protocol, address, port, user := "ssh", "10.1.59.152", 22, "root"
		outcome := applyHostEdit(&edited, tools.HostEditArgs{
			Action: "create", Protocol: &protocol, Label: &label, Address: &address, Port: &port, User: &user,
		}, nil)
		if outcome.status != "saved" {
			t.Fatalf("create %q outcome = %+v", label, outcome)
		}
		if _, _, err := writeChangedFields(other, base, nil, changedSavedFields(previous, edited)); err != nil {
			t.Fatal(err)
		}
	}
	waitForHost := func(label string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			state.Wake()
			for _, host := range state.hosts {
				if host.Label == label {
					return
				}
			}
			if time.Now().After(deadline) {
				labels := make([]string, 0, len(state.hosts))
				for _, host := range state.hosts {
					labels = append(labels, host.Label)
				}
				t.Fatalf("host %q written by another connection never appeared; hosts = %v", label, labels)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// The first write wakes the watch and is reloaded before the second is made:
	// a later write has to wake it again rather than stay behind an undrained burst.
	addExternalHost("first-external-host")
	waitForHost("first-external-host")
	addExternalHost("second-external-host")
	waitForHost("second-external-host")
}
