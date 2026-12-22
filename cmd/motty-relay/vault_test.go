package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"motty/internal/storedkeys"
	"motty/internal/vault"
	"motty/internal/websession"
)

func TestSessionReadersFollowBrowserVaultChanges(t *testing.T) {
	mux := http.NewServeMux()
	service := &websession.Service{}
	registerVault(mux, service, t.TempDir(), "token")
	const ref = "sshkey:imported"
	if _, err := service.StoredKey(ref); err == nil {
		t.Fatal("unexpected key before sync")
	}
	dir := t.TempDir()
	keyPath, dataPath := filepath.Join(dir, "vault.key"), filepath.Join(dir, "vault.json")
	source, err := vault.Open(dataPath, vault.FileKeystore{Path: keyPath})
	if err != nil {
		t.Fatal(err)
	}
	publish := func(endpoint, file string) {
		t.Helper()
		method := http.MethodDelete
		var data []byte
		if file != "" {
			method = http.MethodPut
			var err error
			data, err = os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(method, endpoint+"?token=token", bytes.NewReader(data)))
		if response.Code != http.StatusNoContent {
			t.Fatalf("%s %s: %d", method, endpoint, response.Code)
		}
	}
	check := func(want string) {
		t.Helper()
		key, err := service.StoredKey(ref)
		cert, certErr := service.StoredCertificate(ref)
		if want == "" {
			if err == nil || certErr == nil || len(key) != 0 || len(cert) != 0 {
				t.Fatal("removed identity is still usable")
			}
			return
		}
		if err != nil || certErr != nil || string(key) != want || string(cert) != want+"-cert" {
			t.Fatalf("session did not read the current key and certificate: %v, %v", err, certErr)
		}
	}
	for _, version := range []string{"first", "replacement"} {
		if err := source.Set(ref, storedkeys.Marshal(storedkeys.Key{Key: version, Certificate: version + "-cert"})); err != nil {
			t.Fatal(err)
		}
		if version == "first" {
			publish("/vault-key", keyPath)
		}
		publish("/vault", dataPath)
		check(version)
	}
	publish("/vault-key", "")
	check("")
	publish("/vault-key", keyPath)
	check("replacement")
	publish("/vault", "")
	check("")
}
