package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"motty/internal/configstore"
)

// rebaseEntries lays the shared records this window changed since previousBase
// over the records read from the store after a conflict. A record only this
// window touched takes its new payload; a record both windows touched merges
// field by field through the same projection a normal patch uses, and only a
// change to the same field is a conflict. Records the other window changed and
// this window did not stay as the store holds them.
func rebaseEntries(entries []configstore.Entry, previousBase *configBase, desired []configstore.Entry) ([]configstore.Entry, error) {
	return rebaseEntriesWithOpaque(entries, previousBase, desired, nil)
}

func rebaseEntriesWithOpaque(entries []configstore.Entry, previousBase *configBase, desired []configstore.Entry, currentOpaque map[configstore.Key][]byte) ([]configstore.Entry, error) {
	puts, deletes := previousBase.diff(desired)
	if len(puts) == 0 && len(deletes) == 0 {
		return entries, nil
	}
	merged := make(map[configstore.Key]configstore.Entry, len(entries)+len(puts))
	for _, entry := range entries {
		merged[configstore.Key{Kind: entry.Kind, ID: entry.ID}] = entry
	}
	syncExcludedTouched := false
	var desiredSyncExcluded []byte
	var hasDesiredSyncExcluded bool
	for _, entry := range desired {
		if entry.Kind == syncExcludedKey.Kind && entry.ID == syncExcludedKey.ID {
			desiredSyncExcluded, hasDesiredSyncExcluded = entry.Payload, true
			break
		}
	}
	currentGenEntry, hasCurrentGen := merged[syncScopeGenerationKey]
	for _, put := range puts {
		key := configstore.Key{Kind: put.Kind, ID: put.ID}
		if key == syncExcludedKey {
			syncExcludedTouched = true
			continue
		}
		if key == syncScopeGenerationKey {
			if err := rebaseSyncScopeGeneration(merged, previousBase, currentOpaque, put); err != nil {
				return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, err)
			}
			continue
		}
		if key == syncConfigKey {
			stale, held := previousBase.payloads[syncConfigKey]
			if held {
				// JSONChange.Apply writes canonical (alphabetical) key order,
				// while splitState marshals struct field order; skip a no-op
				// re-encoding so an unrelated edit never conflicts with a
				// peer's sync change.
				if before, err := projectRecord(key, stale); err == nil {
					if after, err := projectRecord(key, put.Payload); err == nil && bytes.Equal(before, after) {
						continue
					}
				}
			}
			if _, opaque := currentOpaque[syncConfigKey]; opaque {
				return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
			}
			if !held {
				if existing, exists := merged[syncConfigKey]; exists {
					if !bytes.Equal(existing.Payload, put.Payload) {
						return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
					}
					continue
				}
				merged[syncConfigKey] = put
				continue
			}
			current, exists := merged[syncConfigKey]
			if !exists {
				return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
			}
			if bytes.Equal(current.Payload, stale) {
				merged[syncConfigKey] = put
				continue
			}
			if !bytes.Equal(current.Payload, put.Payload) {
				return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
			}
			continue
		}
		stale, held := previousBase.payloads[key]
		if !held {
			if _, opaque := previousBase.opaque[key]; opaque {
				if existing, exists := merged[key]; exists {
					if !bytes.Equal(existing.Payload, put.Payload) {
						return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
					}
					continue
				}
				merged[key] = put
				continue
			}
			if _, exists := merged[key]; exists {
				// This window had no baseline for the key (a record re-keyed after a
				// migration, for one), so it has no change of its own to merge over
				// the record the other window wrote.
				continue
			}
			merged[key] = put
			continue
		}
		current, exists := merged[key]
		if !exists {
			return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
		}
		if bytes.Equal(current.Payload, stale) {
			merged[key] = put
			continue
		}
		payload, err := mergeRecordPayload(key, current.Payload, stale, put.Payload)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, err)
		}
		current.Payload = payload
		merged[key] = current
	}
	for _, key := range deletes {
		if key == syncExcludedKey {
			syncExcludedTouched = true
			continue
		}
		current, exists := merged[key]
		if !exists {
			continue
		}
		if !bytes.Equal(current.Payload, previousBase.payloads[key]) {
			return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
		}
		delete(merged, key)
	}
	if err := rebaseSyncExcluded(merged, previousBase, currentOpaque, currentGenEntry.Payload, hasCurrentGen, desiredSyncExcluded, hasDesiredSyncExcluded, syncExcludedTouched); err != nil {
		return nil, fmt.Errorf("%s %s: %w", syncExcludedKey.Kind, syncExcludedKey.ID, err)
	}
	rebuilt := make([]configstore.Entry, 0, len(merged))
	for _, entry := range merged {
		rebuilt = append(rebuilt, entry)
	}
	sortEntries(rebuilt)
	return rebuilt, nil
}

// mergeRecordPayload applies the fields this window changed from stale to
// desired onto the record the store now holds. Fields this build cannot project
// stay with the current record.
func mergeRecordPayload(key configstore.Key, current, stale, desired []byte) ([]byte, error) {
	before, err := projectRecord(key, stale)
	if err != nil {
		return nil, err
	}
	after, err := projectRecord(key, desired)
	if err != nil {
		return nil, err
	}
	return configstore.JSONChange{Before: before, After: after}.Apply(current)
}

// rebaseSyncScopeGeneration keeps the highest known sync-scope migration
// generation when two sessions save concurrently, so a conflict never
// downgrades a generation or overwrites an unreadable generation/exclusion
// record written by a newer build.
func rebaseSyncScopeGeneration(merged map[configstore.Key]configstore.Entry, previousBase *configBase, currentOpaque map[configstore.Key][]byte, put configstore.Entry) error {
	if _, opaque := currentOpaque[syncScopeGenerationKey]; opaque {
		return nil
	}
	if _, opaque := currentOpaque[syncExcludedKey]; opaque {
		return nil
	}
	if _, opaque := previousBase.opaque[syncScopeGenerationKey]; opaque {
		if existing, exists := merged[syncScopeGenerationKey]; exists {
			if !bytes.Equal(existing.Payload, put.Payload) {
				return configstore.ErrConflict
			}
			return nil
		}
		merged[syncScopeGenerationKey] = put
		return nil
	}
	desiredGen, err := decodeSyncScopeGenerationPayload(put.Payload, true)
	if err != nil {
		return configstore.ErrConflict
	}
	if current, exists := merged[syncScopeGenerationKey]; exists {
		currentGen, err := decodeSyncScopeGenerationPayload(current.Payload, true)
		if err != nil {
			return configstore.ErrConflict
		}
		if currentGen >= desiredGen {
			return nil
		}
	}
	merged[syncScopeGenerationKey] = put
	return nil
}

// rebaseSyncExcluded merges concurrent edits to device-setting/sync_excluded as
// a set of excluded categories relative to previousBase's effective (migrated)
// scope: categories this window excluded are added to the store's current
// exclusions and categories this window re-enabled are removed, preserving
// independent edits from another session as well as unknown categories written
// by newer builds.
func rebaseSyncExcluded(merged map[configstore.Key]configstore.Entry, previousBase *configBase, currentOpaque map[configstore.Key][]byte, currentGenPayload []byte, hasCurrentGen bool, desiredPayload []byte, hasDesired, touched bool) error {
	if _, opaque := previousBase.opaque[syncExcludedKey]; opaque {
		if !touched {
			return nil
		}
		if _, currentO := currentOpaque[syncExcludedKey]; currentO {
			return configstore.ErrConflict
		}
		if existing, exists := merged[syncExcludedKey]; exists {
			if !hasDesired || !bytes.Equal(existing.Payload, desiredPayload) {
				return configstore.ErrConflict
			}
			return nil
		}
		if hasDesired {
			merged[syncExcludedKey] = configstore.Entry{Kind: syncExcludedKey.Kind, ID: syncExcludedKey.ID, Payload: desiredPayload}
		}
		return nil
	}
	prevGenPayload, hadPrevGen := previousBase.payloads[syncScopeGenerationKey]
	prevGen, err := decodeSyncScopeGenerationPayload(prevGenPayload, hadPrevGen)
	if err != nil {
		return configstore.ErrConflict
	}
	if _, currentO := currentOpaque[syncExcludedKey]; currentO {
		if touched {
			return configstore.ErrConflict
		}
		if prevGen < syncScopeGeneration {
			stalePayload, hadStale := previousBase.payloads[syncExcludedKey]
			rawStale, err := decodeSyncExcludedPayload(stalePayload, hadStale)
			if err != nil {
				return configstore.ErrConflict
			}
			effectiveStale := migrateSyncScope(newSyncScope(rawStale), prevGen).excludedCopy()
			desired, err := decodeSyncExcludedPayload(desiredPayload, hasDesired)
			if err != nil {
				return configstore.ErrConflict
			}
			if !slices.Equal(effectiveStale, desired) {
				return configstore.ErrConflict
			}
		}
		return nil
	}
	if _, opaque := currentOpaque[syncScopeGenerationKey]; opaque {
		stalePayload, hadStale := previousBase.payloads[syncExcludedKey]
		rawStale, err := decodeSyncExcludedPayload(stalePayload, hadStale)
		if err != nil {
			return configstore.ErrConflict
		}
		effectiveStale := migrateSyncScope(newSyncScope(rawStale), prevGen).excludedCopy()
		desired, err := decodeSyncExcludedPayload(desiredPayload, hasDesired)
		if err != nil {
			return configstore.ErrConflict
		}
		if !touched && slices.Equal(effectiveStale, desired) {
			return nil
		}
		if prevGen < syncScopeGeneration {
			return configstore.ErrConflict
		}
		currentGenPayload, hasCurrentGen = nil, false
	}
	if !touched && prevGen >= syncScopeGeneration {
		if !hasCurrentGen {
			if _, opaque := currentOpaque[syncScopeGenerationKey]; opaque {
				return nil
			}
			// Store lost its generation marker; fall through to ensure any
			// unmigrated exclusions are checked before saving generation 1.
		} else if currentGen, err := decodeSyncScopeGenerationPayload(currentGenPayload, true); err != nil || currentGen >= syncScopeGeneration {
			return nil
		}
	}
	currentGen := syncScopeGeneration
	if _, opaque := currentOpaque[syncScopeGenerationKey]; !opaque {
		currentGen, err = decodeSyncScopeGenerationPayload(currentGenPayload, hasCurrentGen)
		if err != nil {
			return configstore.ErrConflict
		}
	}
	stalePayload, hadStale := previousBase.payloads[syncExcludedKey]
	rawStale, err := decodeSyncExcludedPayload(stalePayload, hadStale)
	if err != nil {
		return configstore.ErrConflict
	}
	effectiveStale := migrateSyncScope(newSyncScope(rawStale), prevGen).excludedCopy()
	desired, err := decodeSyncExcludedPayload(desiredPayload, hasDesired)
	if err != nil {
		return configstore.ErrConflict
	}
	currentEntry, hasCurrent := merged[syncExcludedKey]
	if slices.Equal(effectiveStale, desired) {
		if currentGen >= syncScopeGeneration || !hasCurrent {
			return nil
		}
		rawCurrent, err := decodeSyncExcludedPayload(currentEntry.Payload, hasCurrent)
		if err != nil {
			return configstore.ErrConflict
		}
		effectiveCurrent := migrateSyncScope(newSyncScope(rawCurrent), currentGen).excludedCopy()
		if slices.Equal(rawCurrent, effectiveCurrent) {
			return nil
		}
		return storeSyncExcludedEntry(merged, effectiveCurrent)
	}
	rawCurrent, err := decodeSyncExcludedPayload(currentEntry.Payload, hasCurrent)
	if err != nil {
		return configstore.ErrConflict
	}
	effectiveCurrent := migrateSyncScope(newSyncScope(rawCurrent), currentGen).excludedCopy()
	result := make([]syncCategory, 0, len(effectiveCurrent)+len(desired))
	for _, category := range effectiveCurrent {
		if slices.Contains(effectiveStale, category) && !slices.Contains(desired, category) {
			continue
		}
		result = append(result, category)
	}
	for _, category := range desired {
		if !slices.Contains(effectiveStale, category) {
			result = append(result, category)
		}
	}
	return storeSyncExcludedEntry(merged, newSyncScope(result).excludedCopy())
}

func storeSyncExcludedEntry(merged map[configstore.Key]configstore.Entry, normalized []syncCategory) error {
	if len(normalized) == 0 {
		delete(merged, syncExcludedKey)
		return nil
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(recordPayload{Data: data})
	if err != nil {
		return err
	}
	merged[syncExcludedKey] = configstore.Entry{Kind: syncExcludedKey.Kind, ID: syncExcludedKey.ID, Payload: payload}
	return nil
}
