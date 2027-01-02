package storedkeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeReader is a vault that answers the references it was given.
type fakeReader map[string]string

func (reader fakeReader) Get(name string) (string, bool, error) {
	value, found := reader[name]
	return value, found, nil
}

func TestCertificateReaderPrefersFreshFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path+"-cert.pub", []byte("ssh-ed25519-cert-v01@openssh.com fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := "sshkey:test"
	reader := fakeReader{ref: Marshal(Key{
		Name:             "work",
		Key:              "-----BEGIN PRIVATE KEY-----",
		Certificate:      "ssh-ed25519-cert-v01@openssh.com kept",
		SourcePath:       path,
		FreshCertificate: true,
	})}
	certificate, err := CertificateReader(reader)(ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(certificate), "fresh") {
		t.Fatalf("want the certificate beside the original file, got %q", certificate)
	}
}

func TestCertificateReaderFallsBackWhenFileIsGone(t *testing.T) {
	ref := "sshkey:test"
	reader := fakeReader{ref: Marshal(Key{
		Name:             "work",
		Key:              "-----BEGIN PRIVATE KEY-----",
		Certificate:      "ssh-ed25519-cert-v01@openssh.com kept",
		SourcePath:       filepath.Join(t.TempDir(), "missing"),
		FreshCertificate: true,
	})}
	certificate, err := CertificateReader(reader)(ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(certificate), "kept") {
		t.Fatalf("want the kept copy, got %q", certificate)
	}
}

func TestCertificateReaderKeepsCopyWithoutFresh(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path+"-cert.pub", []byte("ssh-ed25519-cert-v01@openssh.com fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := "sshkey:test"
	reader := fakeReader{ref: Marshal(Key{
		Name:        "work",
		Key:         "-----BEGIN PRIVATE KEY-----",
		Certificate: "ssh-ed25519-cert-v01@openssh.com kept",
		SourcePath:  path,
	})}
	certificate, err := CertificateReader(reader)(ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(certificate), "kept") {
		t.Fatalf("want the kept copy, got %q", certificate)
	}
}

func TestCertificateReaderEmptyWhenNoCertificate(t *testing.T) {
	ref := "sshkey:test"
	reader := fakeReader{ref: Marshal(Key{Name: "work", Key: "-----BEGIN PRIVATE KEY-----"})}
	certificate, err := CertificateReader(reader)(ref)
	if err != nil {
		t.Fatal(err)
	}
	if certificate != nil {
		t.Fatalf("want no certificate, got %q", certificate)
	}
}
