package configstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// WebGrantsKey is local to this deployment. Never sync these grants to another
// relay or inherit a desktop profile's authorizations.
const WebGrantsKey = "web.mcp.grants"

type WebGrants struct {
	Hosts []string `json:"agent_hosts,omitempty"`
	Mode  string   `json:"agent_host_mode,omitempty"`
}

type WebGrantsChange struct {
	Before, After WebGrants
}

func (g WebGrants) encoded() []byte {
	if len(g.Hosts) == 0 && g.Mode == "" {
		return nil
	}
	b, _ := json.Marshal(g)
	return b
}

func (s *Store) WebGrants(ctx context.Context) (WebGrants, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM local WHERE key=?", WebGrantsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return WebGrants{}, nil
	}
	if err != nil {
		return WebGrants{}, err
	}
	var g WebGrants
	err = json.Unmarshal(raw, &g)
	return g, err
}

// Only these two fields of the browser's state are deployment-wide. Include
// their old value in the host transaction so a stale page cannot regrant access.
func (m *memoryStore) grantsChange(change Change) (*WebGrantsChange, error) {
	patch, patched := change.LocalPatch["state"]
	after, replaced := change.Local["state"]
	if !patched && !replaced {
		return nil, nil
	}
	var before []byte
	if patched {
		before, after = patch.Before, patch.After
	} else {
		m.mu.Lock()
		before = m.locals["state"]
		m.mu.Unlock()
	}
	var g WebGrantsChange
	if len(before) > 0 {
		if err := json.Unmarshal(before, &g.Before); err != nil {
			return nil, err
		}
	}
	if len(after) > 0 {
		if err := json.Unmarshal(after, &g.After); err != nil {
			return nil, err
		}
	}
	if g.Before.Mode == g.After.Mode && slices.Equal(g.Before.Hosts, g.After.Hosts) {
		return nil, nil
	}
	return &g, nil
}

// Ignore stale grants in localStorage, including pre-MCP browser profiles.
func (m *memoryStore) installGrants(g WebGrants) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := m.locals["state"]
	if len(raw) == 0 && len(g.Hosts) == 0 && g.Mode == "" {
		return nil
	}
	fields := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		if fields == nil {
			return errors.New("invalid local state")
		}
	}
	delete(fields, "agent_hosts")
	delete(fields, "agent_host_mode")
	if len(g.Hosts) > 0 {
		fields["agent_hosts"], _ = json.Marshal(g.Hosts)
	}
	if g.Mode != "" {
		fields["agent_host_mode"], _ = json.Marshal(g.Mode)
	}
	data, err := json.Marshal(fields)
	if err == nil {
		m.locals["state"] = data
	}
	return err
}
