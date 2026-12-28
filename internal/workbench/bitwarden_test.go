package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"motty/internal/sshconn"
)

func TestBitwardenURIAddress(t *testing.T) {
	for _, test := range []struct{ raw, want string }{
		{"http://36.133.164.128:9500/crs", "36.133.164.128"},
		{"https://36.133.164.128:9500/crs", "36.133.164.128"},
		{"36.133.111.3", "36.133.111.3"},
		{"host:9500/path", "host"},
		{"http://[::1]:8080/", "::1"},
		{"", ""},
	} {
		if got := bitwardenURIAddress(test.raw); got != test.want {
			t.Errorf("bitwardenURIAddress(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func bitwardenTestItems() []bitwardenItem {
	return []bitwardenItem{
		{Name: "A-root", Login: &bitwardenLogin{Username: "root", Password: "p1", URIs: []bitwardenURI{{URI: "http://36.133.172.240:9500/crs"}}}},
		{Name: "B-cxkj", Login: &bitwardenLogin{Username: "cxkj", Password: "p2", URIs: []bitwardenURI{{URI: "36.133.172.240"}}}},
		{Name: "C-nouser", Login: &bitwardenLogin{Password: "p3", URIs: []bitwardenURI{{URI: "http://36.133.172.240"}}}},
		{Name: "D-other", Login: &bitwardenLogin{Username: "root", Password: "p4", URIs: []bitwardenURI{{URI: "10.0.0.1"}}}},
		{Name: "E-nopw", Login: &bitwardenLogin{Username: "root", Password: "", URIs: []bitwardenURI{{URI: "36.133.172.240"}}}},
	}
}

func bitwardenMatchNames(matches []bitwardenItem) string {
	names := make([]string, 0, len(matches))
	for _, item := range matches {
		names = append(names, item.Name)
	}
	return strings.Join(names, ",")
}

func TestBitwardenMatchesByAddressAndUser(t *testing.T) {
	items := bitwardenTestItems()
	for _, test := range []struct{ host, user, want string }{
		{"36.133.172.240", "root", "A-root,C-nouser"},
		{"36.133.172.240", "cxkj", "B-cxkj,C-nouser"},
		{"36.133.172.240", "ROOT", "A-root,C-nouser"},
		{"36.133.172.240", "", "A-root,B-cxkj,C-nouser"},
		{"10.0.0.1", "root", "D-other"},
		{"10.0.0.1", "cxkj", ""},
		{"192.168.0.1", "root", ""},
	} {
		if got := bitwardenMatchNames(bitwardenMatches(items, test.host, test.user)); got != test.want {
			t.Errorf("matches(%q, %q) = %q, want %q", test.host, test.user, got, test.want)
		}
	}
}

func TestBitwardenHostAuthentication(t *testing.T) {
	var host Host
	if !host.applyTransport(savedTransport{Authentication: "bitwarden"}) || host.Auth != authBitwarden {
		t.Fatal("Bitwarden authentication did not survive the catalog round trip")
	}
	if got := host.transport().Authentication; got != "bitwarden" {
		t.Fatalf("saved authentication = %q", got)
	}
	var catalog hostCatalog
	if auth := catalog.authenticationFor(host); auth.Methods != sshconn.AuthKeyboardInteractive|sshconn.AuthPassword || auth.Agent || len(auth.IdentityFiles) != 0 {
		t.Fatalf("authentication = %+v", auth)
	}
	if _, ok := hostPasswordSecretName(host); ok {
		t.Fatal("Bitwarden host has a password vault entry of its own")
	}
	state := newTestState(t, testOptions(t))
	state.editor.protocol, state.editor.auth = protocolSSH, authBitwarden
	if state.editor.auth.usesPassword() {
		t.Fatal("Bitwarden host shows a password field")
	}
	if state.hostOffersCredential() {
		t.Fatal("Bitwarden host offers a password credential")
	}
}

func TestHostDialogSelectsBitwarden(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	chooseNewHostType(state, connectionSSH)
	chooseSelectOption(t, state, state.messages.FieldAuthentication, state.messages.AuthBitwarden)
	typeInto(state, hitDialogLabel, "Vault")
	typeInto(state, hitDialogAddress, "36.133.172.240")
	typeInto(state, hitDialogUser, "root")
	state.Click(hitDialogSubmit)
	added := state.hosts[len(state.hosts)-1]
	if added.Auth != authBitwarden {
		t.Fatalf("added host authentication = %d, want bitwarden", added.Auth)
	}
}

func TestBitwardenLookupErrors(t *testing.T) {
	state := newTestState(t, testOptions(t))
	who := "root@36.133.172.240"

	t.Setenv("BW_SESSION", "")
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); !errors.Is(err, errBitwardenLocked) {
		t.Fatalf("no session error = %v", err)
	}

	t.Setenv("BW_SESSION", "test-session")
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })

	bitwardenListItems = func(context.Context) ([]byte, error) {
		return []byte(`[
			{"name":"A-root","login":{"username":"root","password":"p1","uris":[{"uri":"http://36.133.172.240:9500/crs"}]}},
			{"name":"A-root-2","login":{"username":"root","password":"p2","uris":[{"uri":"36.133.172.240"}]}}
		]`), nil
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); err == nil || !strings.Contains(err.Error(), who) ||
		!strings.Contains(err.Error(), "A-root") || !strings.Contains(err.Error(), "A-root-2") {
		t.Fatalf("ambiguous error = %v", err)
	}

	bitwardenListItems = func(context.Context) ([]byte, error) {
		return []byte(`[{"name":"A-root","login":{"username":"root","password":"p1","uris":[{"uri":"36.133.172.240"}]}}]`), nil
	}
	if got, err := state.bitwardenPassword("36.133.172.240", "root"); err != nil || got != "p1" {
		t.Fatalf("lookup = %q, %v", got, err)
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "cxkj"); err == nil || !strings.Contains(err.Error(), "cxkj@36.133.172.240") {
		t.Fatalf("no match error = %v", err)
	}

	bitwardenListItems = func(context.Context) ([]byte, error) {
		return nil, errBitwardenMissing
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); err == nil || err.Error() != state.messages.BitwardenMissing {
		t.Fatalf("missing CLI error = %v", err)
	}

	bitwardenListItems = func(context.Context) ([]byte, error) {
		return nil, errors.New("boom")
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("query error = %v", err)
	}
}
