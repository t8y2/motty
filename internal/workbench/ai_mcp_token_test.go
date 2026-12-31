package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/store"
)

func TestAIMCPCustomTokenSettings(t *testing.T) {
	dir := t.TempDir()
	aiPath := filepath.Join(dir, "ai.db")
	state := newTestState(t, Options{
		StatePath: filepath.Join(dir, "config.db"), KnownHostsPath: filepath.Join(dir, "known_hosts"),
		AIStorePath: aiPath,
	})
	if _, err := state.aiStore(); err != nil {
		t.Fatal(err)
	}
	readDB := func() string {
		t.Helper()
		db, err := store.Open(aiPath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		v, _, err := db.Setting("ai.mcp.token")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	custom := "internal-custom-mcp-token-0123456789"
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert(custom)
	state.aiCommitMCPToken()
	if state.ai.cfg.mcpTokenError || state.ai.settings.mcpToken != custom || readDB() != custom {
		t.Fatalf("custom token not saved: err=%v settings=%q db=%q", state.ai.cfg.mcpTokenError, state.ai.settings.mcpToken, readDB())
	}

	// The field keeps invalid characters so the commit reports them instead of
	// silently rewriting a pasted value.
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert("Bearer internal-custom-token-0123456789")
	if got := state.ai.cfg.mcpTokenInput.String(); !strings.Contains(got, " ") {
		t.Fatalf("token field silently dropped spaces: %q", got)
	}
	state.aiCommitMCPToken()
	if !state.ai.cfg.mcpTokenError || state.ai.settings.mcpToken != custom || readDB() != custom {
		t.Fatalf("token with spaces was not refused: err=%v settings=%q db=%q", state.ai.cfg.mcpTokenError, state.ai.settings.mcpToken, readDB())
	}

	// A short token is refused and leaves the stored one in place.
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert("too-short")
	state.aiCommitMCPToken()
	if !state.ai.cfg.mcpTokenError || state.ai.settings.mcpToken != custom || readDB() != custom {
		t.Fatalf("short token was not refused: err=%v settings=%q db=%q", state.ai.cfg.mcpTokenError, state.ai.settings.mcpToken, readDB())
	}

	// Clearing the field restores automatic generation.
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert("")
	state.aiCommitMCPToken()
	if state.ai.cfg.mcpTokenError || !state.ai.cfg.tokenReset || state.ai.settings.mcpToken != "" || readDB() != "" {
		t.Fatalf("clearing token did not restore automatic generation: err=%v reset=%v settings=%q db=%q",
			state.ai.cfg.mcpTokenError, state.ai.cfg.tokenReset, state.ai.settings.mcpToken, readDB())
	}
}

func TestMCPCustomTokenHubReadSettings(t *testing.T) {
	dir := t.TempDir()
	aiPath := filepath.Join(dir, "ai.db")
	db, err := store.Open(aiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		t.Fatal(err)
	}
	custom := "internal-custom-mcp-token-0123456789"
	if err := db.SetSetting("ai.mcp.token", custom); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	hub := NewAIHub(aiPath)
	t.Cleanup(hub.Close)
	enabled, _, token, _, _, _, _, _, _, err := hub.readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !enabled || token != custom {
		t.Fatalf("hub read custom token: enabled=%v token=%q", enabled, token)
	}

	// An invalid stored token is replaced instead of preventing startup.
	db, err = store.Open(aiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.token", "bad token with spaces"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	_, _, token, _, _, _, _, _, _, err = hub.readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || strings.Contains(token, " ") || len(token) < 24 {
		t.Fatalf("invalid token was not regenerated: %q", token)
	}
}

func TestParseMCPToken(t *testing.T) {
	cases := []struct {
		value string
		ok    bool
	}{
		{"", true},
		{"short", false},
		{"has space in the token-0123456789", false},
		{"tab\tin-token-0123456789abcdefghij", false},
		{"non-ascii-token-0123456789-é", false},
		{"internal-custom-mcp-token-0123456789", true},
		{"Abcdefghijklmnopqrstuvwx_-~+/=", true},
		{"token-with-\"quote-0123456789abcdef", false},
		{"token-with-$dollar-0123456789abcdef", false},
		{"token-with-`tick-0123456789abcdef", false},
	}
	for _, tc := range cases {
		_, err := parseMCPToken(tc.value)
		if (err == nil) != tc.ok {
			t.Fatalf("parseMCPToken(%q) error = %v, want ok=%v", tc.value, err, tc.ok)
		}
	}
}
