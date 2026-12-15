package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"motty/internal/ai/tools"
	"motty/internal/configstore"
)

// headlessForwards is the saved port forward list for a server that has no
// window: it reads the records at the configuration path and, under full
// access, changes them through the same encoder the application saves with.
// Every edit is a compare-and-swap against the records another process (a
// running window) may have changed: the store refuses a change built on an
// older read, and this reports that as a conflict instead of overwriting it.
// A running Motty applies the saved change when it reloads its configuration.
type headlessForwards struct {
	path string

	mu    sync.Mutex
	store *configstore.Store
}

func newHeadlessForwards(statePath string) *headlessForwards {
	return &headlessForwards{path: statePath}
}

// writable opens the configuration store once, on the first edit.
func (h *headlessForwards) writable() (*configstore.Store, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store != nil {
		return h.store, nil
	}
	store, err := configstore.OpenShared(h.path, configFormat)
	if err != nil {
		return nil, err
	}
	h.store = store
	return h.store, nil
}

// Close releases the writable store, if an edit opened one.
func (h *headlessForwards) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store != nil {
		h.store.Close()
		h.store = nil
	}
}

// List reads the saved forwards without writing anything.
func (h *headlessForwards) List(a tools.ForwardListArgs) (string, error) {
	entries, local, err := configstore.ReadOnly(h.path, configFormat)
	if err != nil {
		return "", err
	}
	saved, _, err := joinState(entries, local[localKey])
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(struct {
		Status   string        `json:"status"`
		Forwards []forwardView `json:"forwards"`
	}{Status: "ok", Forwards: savedForwardViews(saved)})
	return string(raw), nil
}

// savedForwardViews lists the valid saved forwards with the numbers the
// application restores them under.
func savedForwardViews(saved savedState) []forwardView {
	numbers := savedForwardNumbers(saved.Forwards)
	views := make([]forwardView, 0, len(saved.Forwards))
	for index, entry := range saved.Forwards {
		forward, ok := forwardRecordFromSaved(entry, numbers[index])
		if !ok {
			continue
		}
		forward.BindAddress = forwardBindAddressFrom(forward, saved.ForwardBindAddresses)
		views = append(views, forwardViewOf(forward, false))
	}
	return views
}

// Update applies one destination change and commits it.
func (h *headlessForwards) Update(a tools.ForwardUpdateArgs) (string, error) {
	store, err := h.writable()
	if err != nil {
		return "", err
	}
	entries, local, err := store.Load()
	if err != nil {
		return "", err
	}
	previous, base, err := joinState(entries, local[localKey])
	if err != nil {
		return "", err
	}
	saved := previous
	saved.Forwards = slices.Clone(previous.Forwards)
	saved.ForwardBindAddresses = maps.Clone(previous.ForwardBindAddresses)
	outcome := applySavedForwardUpdate(&saved, a)
	if outcome.status != "saved" {
		return outcome.JSON(), nil
	}
	changes := changedSavedFields(previous, saved)
	if len(changes) == 0 {
		return outcome.JSON(), nil
	}
	if _, _, err := writeChangedFields(store, base, nil, changes); err != nil {
		if errors.Is(err, configstore.ErrConflict) {
			return hostFailureJSON("conflict", "the saved forwards changed while this update was prepared; list forwards again and retry"), nil
		}
		return "", err
	}
	return outcome.JSON(), nil
}

type forwardEditOutcome struct {
	status  string
	message string
	view    forwardView
}

func (o forwardEditOutcome) JSON() string {
	if o.status == "saved" {
		raw, _ := json.Marshal(struct {
			Status  string      `json:"status"`
			Forward forwardView `json:"forward"`
		}{Status: "saved", Forward: o.view})
		return string(raw)
	}
	return hostFailureJSON(o.status, "%s", o.message)
}

func forwardEditSaved(view forwardView) forwardEditOutcome {
	return forwardEditOutcome{status: "saved", view: view}
}

func forwardEditFailure(status, format string, args ...any) forwardEditOutcome {
	return forwardEditOutcome{status: status, message: fmt.Sprintf(format, args...)}
}

// applySavedForwardUpdate finds the forward by the number it restores with,
// validates the new destination and updates the saved list and this device's
// listener address together.
func applySavedForwardUpdate(saved *savedState, a tools.ForwardUpdateArgs) forwardEditOutcome {
	numbers := savedForwardNumbers(saved.Forwards)
	for index, entry := range saved.Forwards {
		forward, ok := forwardRecordFromSaved(entry, numbers[index])
		if !ok || forward.ID != a.ForwardID {
			continue
		}
		changed, err := applyForwardDestination(&forward, a)
		if err != nil {
			return forwardEditFailure("validation_error", "%s", err)
		}
		if !changed {
			forward.BindAddress = forwardBindAddressFrom(forward, saved.ForwardBindAddresses)
			return forwardEditSaved(forwardViewOf(forward, false))
		}
		updated := entry
		updated.DestinationHost, updated.DestinationPort = forward.DestinationHost, forward.DestinationPort
		if updated.ID == 0 {
			updated.ID = forward.ID
		}
		oldKey, newKey := savedForwardBindKey(entry), savedForwardBindKey(updated)
		if oldKey != newKey && saved.ForwardBindAddresses != nil {
			if address, present := saved.ForwardBindAddresses[oldKey]; present {
				delete(saved.ForwardBindAddresses, oldKey)
				saved.ForwardBindAddresses[newKey] = address
			}
		}
		saved.Forwards[index] = updated
		view, _ := forwardRecordFromSaved(updated, forward.ID)
		view.BindAddress = forwardBindAddressFrom(view, saved.ForwardBindAddresses)
		return forwardEditSaved(forwardViewOf(view, false))
	}
	return forwardEditFailure("not_found", "no saved port forward has that forward_id")
}
