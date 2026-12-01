package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
)

func TestRDMImportOffersTheSavedPasswordAndKeepsTheFolder(t *testing.T) {
	// SafePassword is "ccb" as Remote Desktop Manager obfuscates it.
	export := `[{"ConnectionType": 77, "Name": "vm", "Group": "Lab\\VM",
		"Terminal": {"Host": "vm.example", "HostPort": 2146, "Username": "root", "SafePassword": "WqYhDbiAsH8="}}]`
	path := filepath.Join(t.TempDir(), "rdm.json")
	if err := os.WriteFile(path, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportRDM)
	if state.modal != modalSessionImportPreview || len(state.hosts) != 0 || state.sessionImport.eligible != 1 {
		t.Fatalf("modal=%d hosts=%d eligible=%d, want a preview offering one password", state.modal, len(state.hosts), state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts = %+v", state.hosts)
	}
	host := state.hosts[0]
	if host.Label != "vm" || host.Group != "Lab/VM" || host.Address != "vm.example" || host.User != "root" || host.Port != 2146 {
		t.Fatalf("host = %+v", host)
	}
	if value, found := vaultValue(t, state, hostSecretName(host.CatalogID, hostPasswordPart)); !found || value != "ccb" {
		t.Fatalf("saved password = %q, %v, want ccb", value, found)
	}
}

func TestRDMImportOffersTheRDPPasswordAndKeepsTheDomain(t *testing.T) {
	// SafePassword is "2020.peng" as Remote Desktop Manager obfuscates an RDP
	// entry's password.
	export := `[{"ConnectionType": 1, "Name": "win", "Group": "Lab\\VM", "Url": "win.example",
		"RDP": {"UserName": "alice", "Domain": "CORP", "SafePassword": "PALM8BD8VrfAhendLKgbFg=="}}]`
	path := filepath.Join(t.TempDir(), "rdm.json")
	if err := os.WriteFile(path, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportRDM)
	if state.modal != modalSessionImportPreview || len(state.hosts) != 0 || state.sessionImport.eligible != 1 {
		t.Fatalf("modal=%d hosts=%d eligible=%d, want a preview offering one password", state.modal, len(state.hosts), state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts = %+v", state.hosts)
	}
	host := state.hosts[0]
	if host.Protocol != protocolRDP || host.Label != "win" || host.Group != "Lab/VM" || host.Address != "win.example" ||
		host.User != `CORP\alice` || host.Port != defaultRDPPort {
		t.Fatalf("host = %+v", host)
	}
	if value, found := vaultValue(t, state, hostSecretName(host.CatalogID, hostPasswordPart)); !found || value != "2020.peng" {
		t.Fatalf("saved password = %q, %v, want 2020.peng", value, found)
	}
}
