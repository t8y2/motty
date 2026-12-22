//go:build darwin || windows || linux

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/appconfig"
	"motty/internal/configstore"
)

func TestRunMCPServeAllHostsFlagValidation(t *testing.T) {
	dir := t.TempDir()

	// --all-hosts without --http-client is rejected with exit code 2.
	if code := runMCPServe([]string{"--data-dir", dir, "--all-hosts"}); code != 2 {
		t.Fatalf("--all-hosts without --http-client: exit %d, want 2", code)
	}
	if code := runMCPServe([]string{"--data-dir", dir, "--revoke-http-client", "ops", "--all-hosts"}); code != 2 {
		t.Fatalf("--all-hosts with --revoke-http-client: exit %d, want 2", code)
	}

	// Prepare minimal config.db and ai.db with an enabled desktop MCP token.
	cfgPath := filepath.Join(dir, "config.db")
	cs, err := configstore.Open(cfgPath, appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	_ = cs.Close()

	db, err := store.Open(aiDatabasePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.token", mcp.GenerateToken()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", "allow-all"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Both --all-hosts and --host must fail.
	if code := runMCPServe([]string{"--data-dir", dir, "--http-client", "ops", "--all-hosts", "--host", "web"}); code != 1 {
		t.Fatalf("both --all-hosts and --host: exit %d, want 1", code)
	}

	// Neither --all-hosts nor --host must fail.
	if code := runMCPServe([]string{"--data-dir", dir, "--http-client", "ops"}); code != 1 {
		t.Fatalf("neither --all-hosts nor --host: exit %d, want 1", code)
	}

	// --http-client with --all-hosts succeeds and persists all_hosts: true.
	if code := runMCPServe([]string{"--data-dir", dir, "--http-client", "ops", "--all-hosts", "--access", "allow-all", "--allow-shell"}); code != 0 {
		t.Fatalf("--http-client --all-hosts: exit %d, want 0", code)
	}

	db, err = store.Open(aiDatabasePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	record, ok, err := db.Setting("ai.mcp.http.client.ops")
	if err != nil || !ok {
		t.Fatalf("missing client grant: ok=%v err=%v", ok, err)
	}
	var parsed struct {
		AllHosts   bool     `json:"all_hosts"`
		Hosts      []string `json:"hosts"`
		AllowShell bool     `json:"shell"`
	}
	if err := json.Unmarshal([]byte(record), &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.AllHosts || len(parsed.Hosts) != 0 || !parsed.AllowShell {
		t.Fatalf("unexpected grant record: %s", record)
	}
}
