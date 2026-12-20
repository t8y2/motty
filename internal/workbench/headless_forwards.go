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
		if saved.ForwardBindAddresses != nil {
			address, present := saved.ForwardBindAddresses[oldKey]
			// A record that took a uid on another device may still have this
			// device's address under its old key. The destination is part of
			// that key, so the entry is moved to the uid key or it is lost.
			if entry.UID != "" {
				legacy := savedForwardBindKeyLegacy(entry)
				if old, found := saved.ForwardBindAddresses[legacy]; found {
					delete(saved.ForwardBindAddresses, legacy)
					if !present {
						address, present = old, true
					}
				}
			}
			if present {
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

// Create adds one saved forward for an authorized SSH host and commits it.
func (h *headlessForwards) Create(a tools.ForwardCreateArgs, host Host) (string, error) {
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
	numbers := savedForwardNumbers(saved.Forwards)
	existing := make([]forwardRecord, 0, len(saved.Forwards))
	nextID := uint32(1)
	for index, entry := range saved.Forwards {
		if entry.ID >= nextID {
			nextID = entry.ID + 1
		}
		if numbers[index] >= nextID {
			nextID = numbers[index] + 1
		}
		if forward, ok := forwardRecordFromSaved(entry, numbers[index]); ok {
			existing = append(existing, forward)
		}
	}
	forward := forwardRecordFromCreate(a, host, nextID)
	if err := validateNewForward(existing, forward); err != nil {
		return hostFailureJSON("validation_error", "%s", err), nil
	}
	entry := savedForwardOf(forward)
	saved.Forwards = append(saved.Forwards, entry)
	if address := bindAddressForSave(a.BindAddress); address != "" {
		if saved.ForwardBindAddresses == nil {
			saved.ForwardBindAddresses = make(map[string]string)
		}
		saved.ForwardBindAddresses[savedForwardBindKey(entry)] = address
	}
	changes := changedSavedFields(previous, saved)
	if _, _, err := writeChangedFields(store, base, nil, changes); err != nil {
		if errors.Is(err, configstore.ErrConflict) {
			return hostFailureJSON("conflict", "the saved forwards changed while this create was prepared; list forwards again and retry"), nil
		}
		return "", err
	}
	return encodeSavedForwardOutcome(forwardViewOf(forward, false)), nil
}

// Remove deletes one saved forward and its device-local listener address.
func (h *headlessForwards) Remove(a tools.ForwardRemoveArgs) (string, error) {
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
	numbers := savedForwardNumbers(saved.Forwards)
	for index, entry := range saved.Forwards {
		forward, ok := forwardRecordFromSaved(entry, numbers[index])
		if !ok || forward.ID != a.ForwardID {
			continue
		}
		forward.BindAddress = forwardBindAddressFrom(forward, saved.ForwardBindAddresses)
		view := forwardViewOf(forward, false)
		saved.Forwards = slices.Delete(saved.Forwards, index, index+1)
		if saved.ForwardBindAddresses != nil {
			delete(saved.ForwardBindAddresses, savedForwardBindKey(entry))
			// An address still under the key used before uids would otherwise
			// pass to the next forward with the same connection settings.
			if entry.UID != "" {
				delete(saved.ForwardBindAddresses, savedForwardBindKeyLegacy(entry))
			}
			if len(saved.ForwardBindAddresses) == 0 {
				saved.ForwardBindAddresses = nil
			}
		}
		changes := changedSavedFields(previous, saved)
		if _, _, err := writeChangedFields(store, base, nil, changes); err != nil {
			if errors.Is(err, configstore.ErrConflict) {
				return hostFailureJSON("conflict", "the saved forwards changed while this removal was prepared; list forwards again and retry"), nil
			}
			return "", err
		}
		return encodeSavedForwardOutcome(view), nil
	}
	return hostFailureJSON("not_found", "no saved port forward has that forward_id"), nil
}

func encodeSavedForwardOutcome(view forwardView) string {
	raw, _ := json.Marshal(struct {
		Status  string      `json:"status"`
		Forward forwardView `json:"forward"`
	}{Status: "saved", Forward: view})
	return string(raw)
}
