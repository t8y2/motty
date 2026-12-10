package cli

import (
	"os"
	"path/filepath"
	"testing"

	"motty/internal/ai/store"
)

// resolve() is the entry point every Cursor operation uses (models, auth,
// login, a run). A selected .cmd/.ps1 launcher must resolve to the version's
// node.exe/index.js, and the launcher stays the saved path so an upgrade does
// not pin the old runtime.
func TestCursorLauncherResolvesThroughResolve(t *testing.T) {
	for _, ext := range []string{".cmd", ".bat", ".ps1"} {
		t.Run(ext, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "Cursor install")
			launcher := filepath.Join(root, "cursor-agent"+ext)
			writeCursorFile(t, launcher, "launcher")
			wantNode, wantEntry := cursorRuntimeFixture(t, filepath.Join(root, "versions", "2026.12.10-878bda3"))

			c, err := resolve(store.KindCursorCLI, launcher)
			if err != nil {
				t.Fatal(err)
			}
			if !sameCursorFile(t, c.program, wantNode) || len(c.args) != 1 || !sameCursorFile(t, c.args[0], wantEntry) {
				t.Fatalf("resolved = %+v, want %q + %q", c, wantNode, wantEntry)
			}
			saved, err := ExecutablePath(store.KindCursorCLI, launcher)
			if err != nil || !sameCursorFile(t, saved, launcher) {
				t.Fatalf("saved launcher = %q, error = %v", saved, err)
			}
			if info, err := os.Stat(launcher); err != nil || info.IsDir() {
				t.Fatalf("launcher fixture = %v", err)
			}
		})
	}
}
