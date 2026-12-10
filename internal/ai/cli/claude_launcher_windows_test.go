package cli

import (
	"os"
	"path/filepath"
	"testing"

	"motty/internal/ai/store"
)

// Claude Code 2.1+ npm installs ship bin/claude.exe instead of cli.js; the shim
// must resolve to that native binary rather than failing as unsupported.
func TestClaudeNPMShimResolvesNativeBinary(t *testing.T) {
	prefix := t.TempDir()
	shim := filepath.Join(prefix, "claude.cmd")
	exe := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	entry := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	for path, body := range map[string]string{
		shim: "@ECHO off\r\n\"%~dp0\\node_modules\\@anthropic-ai\\claude-code\\bin\\claude.exe\" %*\r\n",
		exe:  "", entry: "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c, err := resolve(store.KindClaudeCLI, shim)
	if err != nil {
		t.Fatal(err)
	}
	if c.program != exe || len(c.args) != 0 {
		t.Fatalf("resolved %q %q, want native %q", c.program, c.args, exe)
	}
}

func TestClaudeNPMShimStillUsesLegacyCLIJS(t *testing.T) {
	prefix := t.TempDir()
	shim := filepath.Join(prefix, "claude.cmd")
	entry := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	exe := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	node := filepath.Join(prefix, "node.exe")
	for path, body := range map[string]string{
		shim:  filepath.Join("%~dp0", "node_modules", "@anthropic-ai", "claude-code", "cli.js"),
		entry: "",
		exe:   "",
		node:  "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c, err := resolve(store.KindClaudeCLI, shim)
	if err != nil {
		t.Fatal(err)
	}
	if c.program != node || len(c.args) != 1 || c.args[0] != entry {
		t.Fatalf("resolved %q %q, want node %q with %q", c.program, c.args, node, entry)
	}
}
