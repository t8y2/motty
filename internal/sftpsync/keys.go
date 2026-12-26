package sftpsync

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// GenerateHostKey creates a new Ed25519 SSH host key and returns its OpenSSH
// PEM encoding together with the parsed ssh.Signer.
func GenerateHostKey() (string, ssh.Signer, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "motty-sftp-sync")
	if err != nil {
		return "", nil, err
	}
	pemText := string(pem.EncodeToMemory(block))
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return "", nil, err
	}
	return pemText, signer, nil
}

// ParseHostKey parses an OpenSSH private key PEM stored in the vault.
func ParseHostKey(pemText string) (ssh.Signer, error) {
	return ssh.ParsePrivateKey([]byte(pemText))
}

// ParseAuthorizedKeys parses one or more OpenSSH authorized_keys lines.
func ParseAuthorizedKeys(text string) ([]ssh.PublicKey, error) {
	var keys []ssh.PublicKey
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			return nil, fmt.Errorf("sftpsync: invalid authorized key: %w", err)
		}
		keys = append(keys, pub)
	}
	return keys, nil
}
