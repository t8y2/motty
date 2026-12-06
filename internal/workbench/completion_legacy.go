package workbench

import (
	"os"
	"path/filepath"
)

// removeLegacyInstalledCatalog deletes the command catalog an older build
// downloaded into the data directory. The catalog ships with the application
// now, so the file is stale data that would otherwise waste about 3.7 MB.
// Best effort: a read-only data directory simply keeps it.
func (state *State) removeLegacyInstalledCatalog() {
	path := state.options.StatePath
	if path == "" {
		return
	}
	_ = os.Remove(filepath.Join(filepath.Dir(path), "completion", "catalog.bin"))
}
