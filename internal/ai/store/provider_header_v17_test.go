package store

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// openTempNamed opens the store at the database file already on disk.
func openTempNamed(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// TestVersion16ProviderHeaderMigratesToList moves the single header pair of
// the intermediate schema onto the multi-value list of version 17.
func TestVersion16ProviderHeaderMigratesToList(t *testing.T) {
	path := t.TempDir() + "/v16.db"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(strings.Join(migrations[:16], ";") + `
		INSERT INTO providers(id,name,kind,base_url,api_key,enabled,header_name,header_value)
		VALUES('p1','Relay','openai','https://relay.example.com/v1','',1,'X-Custom-Header','tenant-1');
		PRAGMA user_version = 16;`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	db.Close()

	s := openTempNamed(t, path)
	got, err := s.Providers()
	if err != nil {
		t.Fatal(err)
	}
	want := []ProviderHeader{{Name: "X-Custom-Header", Value: "tenant-1"}}
	if len(got) != 1 || !slices.Equal(got[0].Headers, want) {
		t.Fatalf("providers = %+v, headers want %v", got, want)
	}
}
