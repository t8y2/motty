package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"

	"motty/internal/buildinfo"
	"motty/internal/configstore"
	"motty/internal/update"
)

func configWriter() string { return buildinfo.ProductName + " " + update.Current }

// projectState strips unknown fields through the typed DTO, without creating
// absent fields from its defaults. Raw data stays in SQLite; this projection
// only describes the fields a save is allowed to change.
func projectState(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return []byte("{}"), nil
	}
	projected, err := projectStateFields(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(projected)
}

func projectStateFields(raw []byte) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var original map[string]json.RawMessage
	if err := json.Unmarshal(raw, &original); err != nil {
		return nil, err
	}
	preserved := map[string]json.RawMessage{}
	for _, key := range []string{collapsedGroupsKey, linkedNotesKey, linkedNoteFoldersKey} {
		if value, present := original[key]; present {
			preserved[key] = value
			delete(original, key)
		}
	}
	rest := raw
	if len(preserved) > 0 {
		var err error
		rest, err = json.Marshal(original)
		if err != nil {
			return nil, err
		}
	}
	var saved savedState
	if err := json.Unmarshal(rest, &saved); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		return nil, err
	}
	var projected map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &projected); err != nil {
		return nil, err
	}
	for key := range projected {
		if _, present := original[key]; !present {
			delete(projected, key)
		}
	}
	for key, value := range preserved {
		projected[key] = value
	}
	return projected, nil
}

func projectRecord(key configstore.Key, raw []byte) ([]byte, error) {
	var payload recordPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	name, single := key.ID, true
	if key.Kind != kindSetting && key.Kind != kindDeviceSetting {
		found := false
		for _, entity := range entityFields {
			if entity.kind == key.Kind {
				name, single, found = entity.field, entity.single, true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("cannot edit unknown record kind %q", key.Kind)
		}
	}
	data := payload.Data
	if !single {
		data = append(append([]byte{'['}, data...), ']')
	}
	wrapped, err := json.Marshal(map[string]json.RawMessage{name: data})
	if err != nil {
		return nil, err
	}
	projected, err := projectState(wrapped)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(projected, &fields); err != nil {
		return nil, err
	}
	data = fields[name]
	if !single {
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, err
		}
		if len(items) != 1 {
			return nil, fmt.Errorf("invalid %s record", key.Kind)
		}
		data = items[0]
	}
	if len(data) == 0 {
		// Zero-valued scalar settings are omitted by savedState.
		data = payload.Data
	}
	payload.Data = data
	return json.Marshal(payload)
}

func localPatch(before, after []byte) (configstore.JSONChange, error) {
	before, err := projectLocalPatch(before)
	if err != nil {
		return configstore.JSONChange{}, err
	}
	after, err = projectLocalPatch(after)
	return configstore.JSONChange{Before: before, After: after}, err
}

// Recent connection times use a monotonic merge after the ordinary field patch.
func projectLocalPatch(raw []byte) ([]byte, error) {
	fields, err := projectStateFields(raw)
	if err != nil {
		return nil, err
	}
	if err := keepLocalPatchLists(fields, raw); err != nil {
		return nil, err
	}
	delete(fields, "recent_connections")
	// Moving recognized toolbar fields to a shared record removes those fields,
	// not future metadata an older-compatible writer must keep in this object.
	// An empty object on both sides is neutral when there is no legacy value.
	if _, present := fields["toolbars"]; !present {
		fields["toolbars"] = json.RawMessage(`{}`)
	}
	return json.Marshal(fields)
}

// Keep atomic lists as stored, including lists nested inside known objects.
// Re-encoding a workspace can omit an explicit false from an older build.
func keepLocalPatchLists(fields map[string]json.RawMessage, raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(raw, &stored); err != nil {
		return err
	}
	for name, projected := range fields {
		value := stored[name]
		if len(value) == 0 || bytes.Equal(value, projected) {
			continue
		}
		switch value[0] {
		case '[':
			fields[name] = value
		case '{':
			if len(projected) == 0 || projected[0] != '{' {
				continue
			}
			var nested map[string]json.RawMessage
			if err := json.Unmarshal(projected, &nested); err != nil {
				return err
			}
			if err := keepLocalPatchLists(nested, value); err != nil {
				return err
			}
			updated, err := json.Marshal(nested)
			if err != nil {
				return err
			}
			fields[name] = updated
		}
	}
	return nil
}
