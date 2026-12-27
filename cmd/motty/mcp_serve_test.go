//go:build darwin || windows || linux

package main

import (
	"flag"
	"path/filepath"
	"slices"
	"testing"

	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/appconfig"
	"motty/internal/configstore"
	"motty/internal/workbench"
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
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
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

	// An all-hosts grant must not be issued until at least one host is open to agents.
	if code := runMCPServe([]string{"--data-dir", dir, "--http-client", "ops", "--all-hosts", "--access", "allow-all", "--allow-shell"}); code != 1 {
		t.Fatalf("--http-client --all-hosts without agent hosts: exit %d, want 1", code)
	}

	db, err = store.Open(aiDatabasePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if record, ok, err := db.Setting("ai.mcp.http.client.ops"); err != nil || ok || record != "" {
		t.Fatalf("issued grant without an authorized host: record=%q ok=%v err=%v", record, ok, err)
	}
}

func TestMCPReloadArgsKeepRestrictions(t *testing.T) {
	flags := flag.NewFlagSet("mcp-serve", flag.ContinueOnError)
	flags.String("access", "", "")
	flags.String("data-dir", "", "")
	flags.Bool("allow-shell", false, "")
	var options workbench.AgentOptions
	for name, values := range map[string]*[]string{
		"host": &options.HostSelectors, "allow-tool": &options.AllowedTools, "transfer-root": &options.TransferRoots,
	} {
		flags.Func(name, "", func(value string) error { *values = append(*values, value); return nil })
	}
	if err := flags.Parse([]string{
		"--host", "web", "--host=ops", "--access", "observe", "--allow-shell=false",
		"--allow-tool", "list_hosts", "--allow-tool", "host_activity",
		"--transfer-root", "/a", "--transfer-root", "/b", "--data-dir", "/with spaces",
	}); err != nil {
		t.Fatal(err)
	}
	got := mcpReloadArgs(flags, options, []string{"host_a", "host_b"})[1:]
	want := []string{
		"mcp-serve", "--access=observe", "--allow-shell=false", "--allow-tool=list_hosts",
		"--allow-tool=host_activity", "--data-dir=/with spaces", "--host=host_a", "--host=host_b",
		"--transfer-root=/a", "--transfer-root=/b",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("updated arguments: %q", got)
	}
}
