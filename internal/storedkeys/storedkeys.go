// Package storedkeys reads the private keys Motty keeps in the vault instead of
// in files. A stored key is sealed under an sshkey: reference; the reference is
// what identity lists name and what a connection's StoredKey reader receives.
package storedkeys

import (
	"encoding/json"
	"errors"
)

// Key is what the vault holds under a stored-key reference: the user's name for
// the key, the private key text, and its certificate when one was imported.
type Key struct {
	Name        string `json:"name"`
	Key         string `json:"key"`
	Certificate string `json:"certificate,omitempty"`
}

// Reader is the vault operation reading a stored key needs.
type Reader interface {
	Get(name string) (value string, found bool, err error)
}

// Marshal encodes a stored key for the vault.
func Marshal(key Key) string {
	encoded, _ := json.Marshal(key)
	return string(encoded)
}

// Unmarshal decodes a stored key record.
func Unmarshal(value string) (Key, error) {
	var key Key
	if err := json.Unmarshal([]byte(value), &key); err != nil || key.Key == "" {
		return Key{}, errors.New("the saved key is damaged")
	}
	return key, nil
}

// Read reads the stored key a reference names from source.
func Read(source Reader, ref string) (Key, error) {
	value, found, err := source.Get(ref)
	switch {
	case err != nil:
		return Key{}, err
	case !found:
		return Key{}, errors.New("it is no longer saved in Motty")
	}
	return Unmarshal(value)
}

// KeyReader returns the sshconn Config.StoredKey callback for source.
func KeyReader(source Reader) func(string) ([]byte, error) {
	return func(ref string) ([]byte, error) {
		key, err := Read(source, ref)
		if err != nil {
			return nil, err
		}
		return []byte(key.Key), nil
	}
}

// CertificateReader returns the sshconn Config.StoredCertificate callback for
// source.
func CertificateReader(source Reader) func(string) ([]byte, error) {
	return func(ref string) ([]byte, error) {
		key, err := Read(source, ref)
		if err != nil {
			return nil, err
		}
		if key.Certificate == "" {
			return nil, nil
		}
		return []byte(key.Certificate), nil
	}
}
