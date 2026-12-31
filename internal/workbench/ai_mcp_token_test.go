package workbench

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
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
	readDB := func(key string) string {
		t.Helper()
		db, err := store.Open(aiPath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		v, _, err := db.Setting(key)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	custom := "internal-custom-mcp-token-0123456789"
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert(custom)
	state.aiCommitMCPToken()
	if state.ai.cfg.mcpTokenError || state.ai.settings.mcpToken != custom || readDB(mcpTokenSetting) != custom {
		t.Fatalf("custom token not saved: err=%v settings=%q db=%q", state.ai.cfg.mcpTokenError, state.ai.settings.mcpToken, readDB(mcpTokenSetting))
	}
	// The generated token is the server's: it is stored apart and a custom
	// value never leaves one behind beside it.
	if got := readDB(mcpTokenAutoSetting); got != "" {
		t.Fatalf("a custom token left a generated token behind: %q", got)
	}

	// The field keeps invalid characters so the commit reports them instead of
	// silently rewriting a pasted value.
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert("Bearer internal-custom-token-0123456789")
	if got := state.ai.cfg.mcpTokenInput.String(); !strings.Contains(got, " ") {
		t.Fatalf("token field silently dropped spaces: %q", got)
	}
	state.aiCommitMCPToken()
	if !state.ai.cfg.mcpTokenError || state.ai.settings.mcpToken != custom || readDB(mcpTokenSetting) != custom {
		t.Fatalf("token with spaces was not refused: err=%v settings=%q db=%q", state.ai.cfg.mcpTokenError, state.ai.settings.mcpToken, readDB(mcpTokenSetting))
	}

	// A short token is refused and leaves the stored one in place.
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert("too-short")
	state.aiCommitMCPToken()
	if !state.ai.cfg.mcpTokenError || state.ai.settings.mcpToken != custom || readDB(mcpTokenSetting) != custom {
		t.Fatalf("short token was not refused: err=%v settings=%q db=%q", state.ai.cfg.mcpTokenError, state.ai.settings.mcpToken, readDB(mcpTokenSetting))
	}

	// Clearing the field restores automatic generation, and drops the token the
	// server had generated so the next one is new.
	state.aiBeginMCPTokenEdit()
	state.ai.cfg.mcpTokenInput.Insert("")
	state.aiCommitMCPToken()
	if state.ai.cfg.mcpTokenError || !state.ai.cfg.tokenReset || state.ai.settings.mcpToken != "" || readDB(mcpTokenSetting) != "" {
		t.Fatalf("clearing token did not restore automatic generation: err=%v reset=%v settings=%q db=%q",
			state.ai.cfg.mcpTokenError, state.ai.cfg.tokenReset, state.ai.settings.mcpToken, readDB(mcpTokenSetting))
	}
	if got := readDB(mcpTokenAutoSetting); got != "" {
		t.Fatalf("clearing the custom token kept the generated token: %q", got)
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
	if err := db.SetSetting(mcpTokenSetting, custom); err != nil {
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

	// With no custom token a generated one is used, and it is stored in its own
	// setting: the custom one stays empty, so the field keeps showing it empty
	// and the server can rotate the generated token without rewriting a choice.
	db, err = store.Open(aiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(mcpTokenSetting, ""); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	_, _, token, _, _, _, _, _, _, err = hub.readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || len(token) < 24 {
		t.Fatalf("no generated token: %q", token)
	}
	db, err = store.Open(aiPath)
	if err != nil {
		t.Fatal(err)
	}
	generated, _, err := db.Setting(mcpTokenAutoSetting)
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := db.Setting(mcpTokenSetting)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if generated != token || kept != "" {
		t.Fatalf("generated token stored as %q with custom %q, want %q and empty", generated, kept, token)
	}

	// An unusable stored value is replaced instead of preventing startup.
	db, err = store.Open(aiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(mcpTokenSetting, "bad token with spaces"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(mcpTokenAutoSetting, ""); err != nil {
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

func TestMCPTokenEpochReplacesRevocationState(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ai.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first := "first-custom-mcp-token-0123456789"
	epoch, err := ensureMCPTokenEpoch(db, first)
	if err != nil {
		t.Fatal(err)
	}
	if epoch.ID == "" {
		t.Fatal("no revocation epoch was recorded")
	}
	if again, err := ensureMCPTokenEpoch(db, first); err != nil || again.ID != epoch.ID {
		t.Fatalf("the same token got another epoch: %q then %q (%v)", epoch.ID, again.ID, err)
	}
	// A replaced token gets an epoch of its own, and setting the old value back
	// gets a new one again: the state that revokes a grant is never reused.
	second, err := ensureMCPTokenEpoch(db, first+"-rotated")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == epoch.ID {
		t.Fatal("rotating the master token kept the revocation epoch")
	}
	restored, err := ensureMCPTokenEpoch(db, first)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ID == epoch.ID || restored.ID == second.ID {
		t.Fatalf("restoring the master token reused epoch %q", restored.ID)
	}
	if stored := readMCPTokenEpoch(db); stored.ID != restored.ID || stored.Digest != mcpTokenDigest(first) {
		t.Fatalf("stored epoch = %+v, want the restored one", stored)
	}
	// A record that cannot be read revokes everything instead of granting it.
	if err := db.SetSetting(mcpTokenEpochSetting, "{"); err != nil {
		t.Fatal(err)
	}
	if stored := readMCPTokenEpoch(db); stored.ID != "" {
		t.Fatalf("an unreadable epoch read as %q", stored.ID)
	}
}

func TestMCPMasterTokenRotationRevokesClientGrants(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	hub := NewAIHub(w.options.AIDatabasePath)
	defer hub.Close()
	state := newTestState(t, Options{
		StatePath: w.options.StatePath, KnownHostsPath: w.options.KnownHostsPath,
		AIStorePath: w.options.AIDatabasePath, Keystore: w.keys,
	})
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	opts := w.options
	opts.AllHosts = true
	opts.AccessLimit = AgentModeAllowAll
	clientToken, err := ConfigureHTTPClient(opts, "ops", false)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	ping := func(server *AIHub, token string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, server.Address(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if code := ping(hub, clientToken); code != http.StatusOK {
		t.Fatalf("the issued client token returned %d, want 200", code)
	}

	// Replacing the master token revokes the grant issued under the old one.
	first := hub.token
	rotated := "rotated-custom-mcp-token-0123456789"
	if err := db.SetSetting(mcpTokenSetting, rotated); err != nil {
		t.Fatal(err)
	}
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.token != rotated {
		t.Fatalf("hub token = %q, want the custom token", hub.token)
	}
	if code := ping(hub, clientToken); code != http.StatusUnauthorized {
		t.Fatalf("a client token issued for the old master token returned %d, want 401", code)
	}

	// Setting the master token back to the value the grant was issued under
	// does not bring it back: the revocation is a state of its own.
	if err := db.SetSetting(mcpTokenSetting, first); err != nil {
		t.Fatal(err)
	}
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.token != first {
		t.Fatalf("hub token = %q, want the restored token", hub.token)
	}
	if code := ping(hub, clientToken); code != http.StatusUnauthorized {
		t.Fatalf("the old client token came back after the master token was restored (%d)", code)
	}

	// A grant issued after the change works, and the revocation outlives the
	// process that made it.
	fresh, err := ConfigureHTTPClient(opts, "ops", false)
	if err != nil {
		t.Fatal(err)
	}
	if code := ping(hub, fresh); code != http.StatusOK {
		t.Fatalf("the client token issued after the rotation returned %d, want 200", code)
	}
	hub.Close()
	restarted := NewAIHub(w.options.AIDatabasePath)
	defer restarted.Close()
	restarted.Add(state, nil)
	if err := restarted.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if code := ping(restarted, clientToken); code != http.StatusUnauthorized {
		t.Fatalf("the revoked client token returned %d after a restart, want 401", code)
	}
	if code := ping(restarted, fresh); code != http.StatusOK {
		t.Fatalf("the current client token returned %d after a restart, want 200", code)
	}
}

// Tab reaches the token field the way a keyboard user does: the field opens an
// edit while it holds the focus, takes what is typed and applies it on Enter.
func TestMCPTokenFieldFromTabToCommit(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	driver := modalEventDriverSize(t, state, 1200, 900)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	// The token field sits in the page's last group, below the view a 900 px
	// window opens at; a scroll area culls what it holds out of view before it
	// declares a hit, so Tab cannot reach the field until the page shows it.
	state.settingsScroll = state.settingsContent
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	reached := false
	for range 200 {
		if err := driver.Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if driver.Snapshot().Focused == hitAISetMCPToken {
			reached = true
			break
		}
	}
	if !reached {
		t.Fatalf("Tab never reached the token field (last focus %v)", driver.Snapshot().Focused)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if !state.ai.cfg.mcpTokenEditing {
		t.Fatal("the keyboard on the token field did not open an edit")
	}
	custom := "keyboard-custom-mcp-token-0123456789"
	if err := driver.Type(custom); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.ai.cfg.mcpTokenError {
		t.Fatal("the typed token was refused")
	}
	if got := state.ai.settings.mcpToken; got != custom {
		t.Fatalf("committed token %q, want %q", got, custom)
	}
	if stored, ok, err := state.ai.store.Setting(mcpTokenSetting); err != nil || !ok || stored != custom {
		t.Fatalf("stored token %q, %v, %v", stored, ok, err)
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

// Tab leaves the token field with the typed value committed, and Escape drops
// it: the rest of the keyboard path through the field.
func TestMCPTokenFieldTabCommitsAndEscapeCancels(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	driver := modalEventDriverSize(t, state, 1200, 900)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	state.settingsScroll = state.settingsContent
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	focusToken := func() {
		t.Helper()
		for range 200 {
			if err := driver.Key(gfx.KeyTab, 0); err != nil {
				t.Fatal(err)
			}
			if driver.Snapshot().Focused == hitAISetMCPToken {
				if err := driver.Pump(); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("Tab never reached the token field (last focus %v)", driver.Snapshot().Focused)
	}
	focusToken()
	custom := "tab-committed-mcp-token-0123456789"
	if err := driver.Type(custom); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.ai.cfg.mcpTokenEditing {
		t.Fatal("Tab left the token field still editing")
	}
	if got := state.ai.settings.mcpToken; got != custom {
		t.Fatalf("committed token %q, want %q", got, custom)
	}
	if stored, ok, err := state.ai.store.Setting(mcpTokenSetting); err != nil || !ok || stored != custom {
		t.Fatalf("stored token %q, %v, %v", stored, ok, err)
	}

	focusToken()
	if err := driver.Type("escaped-custom-mcp-token-0123456789"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.ai.cfg.mcpTokenEditing {
		t.Fatal("Escape left the token field editing")
	}
	if got := state.ai.settings.mcpToken; got != custom {
		t.Fatalf("Escape changed the token to %q, want %q", got, custom)
	}
}
