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

func TestCancelPasswordFallbackKeepsSavedPassword(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	if err := state.secrets.vault.Set(prodPasswordName, "original"); err != nil {
		t.Fatal(err)
	}
	fake := connect(t, state, world)
	// SSH can fall back from keyboard-interactive to password after a disconnect.
	fake.set(func(s *sshconn.Status) {
		s.Phase, s.Attempt, s.Round, s.Exchange = sshconn.PhasePasswordPrompt, 1, 1, 1
		s.Questions = []sshconn.Question{{Text: "Password: ", Secret: true}}
		s.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
	if len(fake.passwords) != 1 || fake.passwords[0] != "original" {
		t.Fatal("the first prompt did not use the saved password")
	}
	fake.set(func(s *sshconn.Status) {
		s.Attempt, s.Exchange = 2, 2
		s.Questions = []sshconn.Question{{Secret: true}}
	})
	state.Wake()
	if state.modal != modalPassword || len(fake.passwords) != 1 || state.passwordFields[0].String() != "" {
		t.Fatal("the fallback should wait for a password in a blank field")
	}
	if state.passwordError != state.messages.PasswordRetryAutofill {
		t.Fatalf("password fallback message = %q, want %q", state.passwordError, state.messages.PasswordRetryAutofill)
	}
	state.Click(hitPasswordCancel)
	if got, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || got != "original" {
		t.Fatalf("original password missing after cancellation: found=%v err=%v", found, err)
	}
}

func TestPasswordRetryOnlyReplacesSavedPasswordOnSuccess(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	if err := state.secrets.vault.Set(prodPasswordName, "original"); err != nil {
		t.Fatal(err)
	}
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	askForPassword(state, fake, 2)
	state.Click(hitPasswordSave)
	typeInto(state, hitPasswordField, "replacement")
	state.Click(hitPasswordSubmit)
	if got, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || got != "original" {
		t.Fatalf("original password lost before sign-in: found=%v err=%v", found, err)
	}
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	if got, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || got != "replacement" {
		t.Fatalf("accepted replacement was not saved: found=%v err=%v", found, err)
	}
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
