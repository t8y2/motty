package workbench

import (
	"testing"
	"time"
)

// Saving a host with a password writes the secret and the configuration in one
// vault transaction. The save must not reload the other windows while that
// transaction holds the vault lock: their reload reads the vault's stored
// identities, so a second window turned a host save into a deadlock (#1819).
func TestSavingAPasswordHostWithAnotherWindowOpenDoesNotDeadlock(t *testing.T) {
	_, options := newWorld(t)
	group := NewGroup()
	options.Group = group
	first := newTestState(t, options)
	second := newTestState(t, options)
	if len(group.members) != 2 {
		t.Fatalf("group has %d windows, want two", len(group.members))
	}

	first.Click(hitAddHost)
	typeInto(first, hitDialogLabel, "new host")
	typeInto(first, hitDialogAddress, "new.example.com")
	typeInto(first, hitDialogUser, "ops")
	typeInto(first, hitDialogPassword, "hunter2")

	done := make(chan struct{})
	go func() {
		first.Click(hitDialogSubmit)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("saving a password host with a second window open deadlocked")
	}

	if first.modal != modalNone {
		t.Fatalf("the form stayed open after the save (modal %v, error %q)", first.modal, first.dialogError)
	}
	added := false
	for _, host := range first.hosts {
		if host.Address == "new.example.com" {
			added = true
		}
	}
	if !added {
		t.Fatal("the host was not added")
	}
	// The other window reloads after the transaction releases the vault lock.
	reloaded := false
	for _, host := range second.hosts {
		if host.Address == "new.example.com" {
			reloaded = true
		}
	}
	if !reloaded {
		t.Fatal("the other window did not reload the host that was saved")
	}
}

// A save made inside another store's transaction must leave the other windows
// alone; the caller announces the saved snapshot once the lock is released.
func TestAnInVaultTransactionSaveDoesNotReloadOtherWindows(t *testing.T) {
	_, options := newWorld(t)
	group := NewGroup()
	options.Group = group
	first := newTestState(t, options)
	second := newTestState(t, options)
	if len(group.members) != 2 {
		t.Fatalf("group has %d windows, want two", len(group.members))
	}
	before := first.lastSaved
	first.hosts = append(first.hosts, Host{
		ID: first.nextHostID, Label: "saved", Address: "saved.example.com",
		Port: 22, User: "ops", Protocol: protocolSSH,
	})
	first.nextHostID++
	if err := first.saveWithResultWithoutRefresh(); err != nil {
		t.Fatalf("the save inside the transaction failed: %v", err)
	}
	for _, host := range second.hosts {
		if host.Address == "saved.example.com" {
			t.Fatal("the save reloaded another window while its transaction held the vault lock")
		}
	}
	first.configurationSaved(changedSavedFields(before, first.lastSaved), false, false)
	reloaded := false
	for _, host := range second.hosts {
		if host.Address == "saved.example.com" {
			reloaded = true
		}
	}
	if !reloaded {
		t.Fatal("the other window did not reload after the save announced its snapshot")
	}
}
