package workbench

import (
	"slices"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// lockKeyDesktop is a remote desktop that records what it is told about this
// computer's lock keys.
type lockKeyDesktop struct {
	*fileDesktop
	mu   sync.Mutex
	keys []desktop.LockKeys
}

func (s *lockKeyDesktop) SyncLockKeys(keys desktop.LockKeys) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, keys)
	return nil
}

func (s *lockKeyDesktop) told() []desktop.LockKeys {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]desktop.LockKeys(nil), s.keys...)
}

// The remote desktop that holds the keyboard is told which of this computer's
// lock keys are on when the window regains focus: another application may have
// toggled Caps Lock while the remote, which never saw the key, still types the
// other case. A desktop whose keyboard was handed back to Motty is left alone,
// and told again once it has the keyboard.
func TestWindowRegainingFocusTellsTheRemoteDesktopTheLockKeys(t *testing.T) {
	remote := &lockKeyDesktop{fileDesktop: newFileDesktop()}
	state, session := fileDesktopState(t, remote, false, Options{})
	state.options.LockKeys = func() gfx.LockKeys { return gfx.LockKeys{CapsLock: true} }

	state.WindowConfig(app.Config{}).OnActivate()
	want := []desktop.LockKeys{{CapsLock: true}}
	if got := remote.told(); !slices.Equal(got, want) {
		t.Fatalf("after the window regained focus the remote was told %+v, want %+v", got, want)
	}

	// The keyboard goes back to Motty: the remote has none to tell.
	state.toggleCapture(session.desk)
	state.options.LockKeys = func() gfx.LockKeys { return gfx.LockKeys{NumLock: true} }
	state.WindowConfig(app.Config{}).OnActivate()
	if got := remote.told(); !slices.Equal(got, want) {
		t.Fatalf("with the keyboard released the remote was told %+v, want %+v", got, want)
	}

	// And it is told again when the keyboard is handed back to it.
	state.toggleCapture(session.desk)
	want = append(want, desktop.LockKeys{NumLock: true})
	if got := remote.told(); !slices.Equal(got, want) {
		t.Fatalf("after the keyboard came back the remote was told %+v, want %+v", got, want)
	}
}
