package workbench

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"

	"motty/internal/aiproviderimport"
)

func TestAIImportChooseFilePreviewsSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cc-switch #1%20.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE providers (id TEXT PRIMARY KEY, app_type TEXT, name TEXT, settings_config TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO providers(id,app_type,name,settings_config) VALUES(?,?,?,?)`,
		"p", "claude", "SQLite Copy",
		`{"env":{"ANTHROPIC_BASE_URL":"https://relay.example.com","ANTHROPIC_AUTH_TOKEN":"fake-token"}}`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	options := testOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	cfg := &state.ai.cfg
	cfg.dialog, cfg.importStep = aiDialogImport, aiImportSources
	state.aiImportChooseFile()

	if cfg.importStep != aiImportPreview || cfg.importErr != "" {
		t.Fatalf("import step = %v, error = %q", cfg.importStep, cfg.importErr)
	}
	if len(cfg.importCandidates) != 1 {
		t.Fatalf("candidates = %#v", cfg.importCandidates)
	}
	candidate := cfg.importCandidates[0]
	if candidate.Source != aiproviderimport.SourceCCSwitch || candidate.Name != "SQLite Copy" ||
		candidate.BaseURL != "https://relay.example.com" || !candidate.Importable() || !cfg.importSelected[0] {
		t.Fatalf("preview candidate = %#v, selected = %v", candidate, cfg.importSelected[0])
	}
}
