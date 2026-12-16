package workbench

import (
	"sync"
	"testing"

	"motty/internal/sshconn"
	"motty/internal/vault"

	"github.com/vivaui/viva/gfx"
)

// memKeys is the system's secret store in memory, which a test can take away.
type memKeys struct {
	mu            sync.Mutex
	items         map[[2]string][]byte
	unavailable   bool
	locked        bool
	loads         int
	unlockedLoads int
}

func (keys *memKeys) Store(service, account string, secret []byte) error {
	keys.mu.Lock()
	defer keys.mu.Unlock()
	if keys.unavailable {
		return vault.ErrKeystoreUnavailable
	}
	if keys.items == nil {
		keys.items = make(map[[2]string][]byte)
	}
	keys.items[[2]string{service, account}] = append([]byte(nil), secret...)
	return nil
}

func (keys *memKeys) Load(service, account string) ([]byte, error) {
	keys.mu.Lock()
	defer keys.mu.Unlock()
	keys.loads++
	return keys.load(service, account)
}

func (keys *memKeys) LoadIfUnlocked(service, account string) ([]byte, error) {
	keys.mu.Lock()
	defer keys.mu.Unlock()
	keys.unlockedLoads++
	if keys.unavailable {
		return nil, vault.ErrKeystoreUnavailable
	}
	if keys.locked {
		return nil, vault.ErrKeystoreLocked
	}
	return keys.load(service, account)
}

func (keys *memKeys) load(service, account string) ([]byte, error) {
	if keys.unavailable {
		return nil, vault.ErrKeystoreUnavailable
	}
	secret, ok := keys.items[[2]string{service, account}]
	if !ok {
		return nil, vault.ErrKeystoreNotFound
	}
	return append([]byte(nil), secret...), nil
}

func (keys *memKeys) loadCount() int {
	keys.mu.Lock()
	defer keys.mu.Unlock()
	return keys.loads
}

func (keys *memKeys) unlockedLoadCount() int {
	keys.mu.Lock()
	defer keys.mu.Unlock()
	return keys.unlockedLoads
}

func (keys *memKeys) Delete(service, account string) error {
	keys.mu.Lock()
	defer keys.mu.Unlock()
	delete(keys.items, [2]string{service, account})
	return nil
}

// The saved login of the host the tests connect to, and where its secrets are
// kept.
var (
	prodCatalogID    = catalogIDFor(Host{Protocol: protocolSSH, Address: "prod.example.com", User: "deploy", Port: 22})
	prodPasswordName = hostSecretName(prodCatalogID, hostPasswordPart)
)

func askForPassword(state *State, fake *fakeConn, attempt int) {
	fake.set(func(s *sshconn.Status) {
		s.Phase, s.Attempt = sshconn.PhasePasswordPrompt, attempt
		s.Questions = []sshconn.Question{{Secret: true}}
		s.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
}

// signInSavingThePassword connects Production and answers its password prompt with
// the box ticked, until the server accepts it.
func signInSavingThePassword(t *testing.T, state *State, world *world, password string) *fakeConn {
	t.Helper()
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	if state.modal != modalPassword || !state.secrets.canSave {
		t.Fatalf("modal %d, can save %v", state.modal, state.secrets.canSave)
	}
	state.Click(hitPasswordSave)
	typeInto(state, hitPasswordField, password)
	state.Click(hitPasswordSubmit)
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	return fake
}

// settingsShows looks for a control on every category of the settings page, from
// the top down.
func settingsShows(state *State, id gfx.ID) bool {
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		state.selectSettingsCategory(category)
		for range 60 {
			canvas, _ := paintedTexts(state)
			if _, ok := hitByID(canvas, id); ok {
				return true
			}
			state.scrollSettings(gfx.ScrollEvent{DeltaY: 120, Precise: true})
		}
	}
	return false
}
