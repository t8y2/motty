package cli

import (
	"os"
	"path/filepath"
	"testing"

	"motty/internal/ai/store"
)

// CodeBuddy's npm package exposes an extensionless Node entry; the Windows
// shim must resolve to that entry under node rather than fail as unsupported.
func TestCodeBuddyNPMShimUsesNodeEntry(t *testing.T) {
	prefix := t.TempDir()
	shim := filepath.Join(prefix, "codebuddy.cmd")
	entry := filepath.Join(prefix, "node_modules", "@tencent-ai", "codebuddy-code", "bin", "codebuddy")
	node := filepath.Join(prefix, "node.exe")
	for path, body := range map[string]string{
		shim:  filepath.Join("%~dp0", "node_modules", "@tencent-ai", "codebuddy-code", "bin", "codebuddy"),
		entry: "",
		node:  "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c, err := resolve(store.KindCodeBuddyCLI, shim)
	if err != nil {
		t.Fatal(err)
	}
	if c.program != node || len(c.args) != 1 || c.args[0] != entry {
		t.Fatalf("resolved %q %q, want node %q with %q", c.program, c.args, node, entry)
	}
}
