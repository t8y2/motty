package workbench

import (
	"bytes"
	"fmt"

	"motty/internal/configstore"
)

// rebaseEntries lays the shared records this window changed since previousBase
// over the records read from the store after a conflict. A record only this
// window touched takes its new payload; a record both windows touched merges
// field by field through the same projection a normal patch uses, and only a
// change to the same field is a conflict. Records the other window changed and
// this window did not stay as the store holds them.
func rebaseEntries(entries []configstore.Entry, previousBase *configBase, desired []configstore.Entry) ([]configstore.Entry, error) {
	puts, deletes := previousBase.diff(desired)
	if len(puts) == 0 && len(deletes) == 0 {
		return entries, nil
	}
	merged := make(map[configstore.Key]configstore.Entry, len(entries)+len(puts))
	for _, entry := range entries {
		merged[configstore.Key{Kind: entry.Kind, ID: entry.ID}] = entry
	}
	for _, put := range puts {
		key := configstore.Key{Kind: put.Kind, ID: put.ID}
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
		if key == syncConfigKey {
			if !bytes.Equal(current.Payload, put.Payload) {
				return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
			}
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
		current, exists := merged[key]
		if !exists {
			continue
		}
		if !bytes.Equal(current.Payload, previousBase.payloads[key]) {
			return nil, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
		}
		delete(merged, key)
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
