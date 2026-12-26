package main

import (
	"net/http"
	"path/filepath"
	"sync"

	"motty/internal/storedkeys"
	"motty/internal/vault"
	"motty/internal/websession"
)

// The browser publishes whole files. Both files determine what a stored
// identity means, so replacing or removing either invalidates the same reader.
func registerVault(mux *http.ServeMux, service *websession.Service, dir, token string) *relayVault {
	reader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	changed := func() {
		reader.invalidate()
		if reader.onChange != nil {
			reader.onChange()
		}
	}
	mux.HandleFunc("/vault", serveStoredFile(reader.path, 8<<20, token, changed))
	mux.HandleFunc("/vault-key", serveStoredFile(reader.keys.Path, 4096, token, changed))
	service.StoredKey = storedkeys.KeyReader(reader)
	service.StoredCertificate = storedkeys.CertificateReader(reader)
	return reader
}

type relayVault struct {
	path     string
	keys     vault.FileKeystore
	onChange func()
	mu       sync.Mutex
	current  *vault.Vault
}

func (reader *relayVault) invalidate() {
	reader.mu.Lock()
	reader.current = nil
	reader.mu.Unlock()
}

// Get opens the current snapshot on first use after a change. Never fall back
// to an earlier snapshot: its key may have been revoked.
func (reader *relayVault) Get(name string) (string, bool, error) {
	reader.mu.Lock()
	defer reader.mu.Unlock()
	if reader.current == nil {
		opened, err := vault.Open(reader.path, reader.keys)
		if err != nil {
			return "", false, err
		}
		reader.current = opened
	}
	return reader.current.Get(name)
}
