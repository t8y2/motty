package workbench

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/ai/tools"
	"motty/internal/desktop"

	"github.com/vivaui/viva/app"
)

// typingDesktop records the keys and text an assistant or the paste path sends.
type typingDesktop struct {
	mu              sync.Mutex
	keys            []desktop.KeyEvent
	texts           []string
	accountUser     string
	accountPassword string
}

func (s *typingDesktop) Info() desktop.Info { return desktop.Info{Protocol: "RDP"} }
func (s *typingDesktop) Size() (int, int)   { return 100, 100 }
func (s *typingDesktop) Present(desktop.Presenter) bool {
	return false
}
func (s *typingDesktop) Snapshot(dst []byte) ([]byte, int, int) { return dst, 100, 100 }
func (s *typingDesktop) Done() <-chan struct{}                  { return nil }
func (s *typingDesktop) Err() error                             { return nil }
func (s *typingDesktop) SendPointer(int, int, desktop.Buttons) error {
	return nil
}
func (s *typingDesktop) SendWheel(int, int, desktop.Wheel, desktop.Buttons) error { return nil }
func (s *typingDesktop) SendKey(event desktop.KeyEvent) error {
	s.mu.Lock()
	s.keys = append(s.keys, event)
	s.mu.Unlock()
	return nil
}
func (s *typingDesktop) SendText(text string) error {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	return nil
}
func (s *typingDesktop) SetClipboard(string) error       { return nil }
func (s *typingDesktop) RemoteClipboard() (string, bool) { return "", false }
func (s *typingDesktop) Bells() int                      { return 0 }
func (s *typingDesktop) SetActive(bool)                  {}
func (s *typingDesktop) Close() error                    { return nil }
func (s *typingDesktop) Account() (string, string, bool) {
	return s.accountUser, s.accountPassword, true
}

// The assistant's type action is key-style input: each character is a key
// event, so on RDP a US-keyboard character goes as its scancode instead of a
// Unicode event that Windows PowerShell 5.1 with PSReadLine 2.0 ignores
// (issue #2582). Tabs and line breaks are the named keys, and every key is
// released.
func TestAssistantTypeSendsKeyPresses(t *testing.T) {
	remote := &typingDesktop{}
	run := &desktopAIRun{remote: remote, width: 100, height: 100, stop: make(chan struct{})}
	input := desktopAIInput{remote: remote}
	action := tools.DesktopAction{Kind: tools.DesktopType, Text: "Host 1!\r\nnext\tend\r中"}
	if err := run.step(context.Background(), &input, action, func(int, int) {}); err != nil {
		t.Fatal(err)
	}
	var want []desktop.KeyEvent
	runeKey := func(r rune) {
		want = append(want, desktop.KeyEvent{Rune: r, Down: true}, desktop.KeyEvent{Rune: r})
	}
	namedKey := func(key desktop.Key) {
		want = append(want, desktop.KeyEvent{Key: key, Down: true}, desktop.KeyEvent{Key: key})
	}
	for _, r := range "Host 1!" {
		runeKey(r)
	}
	namedKey(desktop.KeyEnter)
	for _, r := range "next" {
		runeKey(r)
	}
	namedKey(desktop.KeyTab)
	for _, r := range "end" {
		runeKey(r)
	}
	namedKey(desktop.KeyEnter)
	runeKey('中')

	if len(remote.texts) != 0 {
		t.Errorf("type action sent character-style text %q, want key events", remote.texts)
	}
	if !reflect.DeepEqual(remote.keys, want) {
		t.Errorf("keys sent:\n%+v\nwant:\n%+v", remote.keys, want)
	}
	if len(input.keys) != 0 {
		t.Errorf("%d keys left held after typing", len(input.keys))
	}
}

// A long type action is paced: 129 characters sent in one burst came out
// garbled on Windows Server 2022 RDP, so chunks are separated by a pause
// (#2582 review).
func TestAssistantTypePacesLongText(t *testing.T) {
	remote := &typingDesktop{}
	run := &desktopAIRun{remote: remote, width: 100, height: 100, stop: make(chan struct{})}
	input := desktopAIInput{remote: remote}
	// 33 characters cross one 32-character chunk boundary, which must pause.
	text := strings.Repeat("a", 33)
	started := time.Now()
	if err := run.step(context.Background(), &input, tools.DesktopAction{Kind: tools.DesktopType, Text: text}, func(int, int) {}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < desktopTypePause {
		t.Errorf("type of %d characters took %v, want a %v pause between chunks", len(text), elapsed, desktopTypePause)
	}
	if len(remote.keys) != 2*len(text) {
		t.Errorf("sent %d key events, want %d", len(remote.keys), 2*len(text))
	}
	if len(remote.texts) != 0 {
		t.Errorf("type action sent character-style text %q, want key events", remote.texts)
	}
}

// The chunk budget spans the whole action, not each line: two short lines
// whose total crosses a chunk boundary still pause between chunks.
func TestAssistantTypePacesAcrossLines(t *testing.T) {
	remote := &typingDesktop{}
	run := &desktopAIRun{remote: remote, width: 100, height: 100, stop: make(chan struct{})}
	input := desktopAIInput{remote: remote}
	text := strings.Repeat("a", 20) + "\n" + strings.Repeat("b", 20)
	started := time.Now()
	if err := run.step(context.Background(), &input, tools.DesktopAction{Kind: tools.DesktopType, Text: text}, func(int, int) {}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < desktopTypePause {
		t.Errorf("type of two 20-character lines took %v, want a %v pause between chunks", elapsed, desktopTypePause)
	}
	if want := 2 * len(text); len(remote.keys) != want {
		t.Errorf("sent %d key events, want %d", len(remote.keys), want)
	}
	if len(remote.texts) != 0 {
		t.Errorf("type action sent character-style text %q, want key events", remote.texts)
	}
}

// With sharing off, Paste uses the remote clipboard. Explicit typing and login
// passwords use Unicode character input so the remote layout cannot alter them.
func TestPasteAndLoginPasswordKeepCharacterInput(t *testing.T) {
	const text = "Pässwörd 中文 € @!"
	remote := &typingDesktop{}
	state, session := fileDesktopState(t, remote, false, Options{
		ClipboardText:  func() (string, error) { return text, nil },
		ClipboardFiles: func() ([]string, error) { return nil, app.ErrNoFiles },
	})
	state.pasteDesktop(session.desk, app.TextEvent{Kind: app.TextPaste, Text: text})
	if len(remote.texts) != 0 {
		t.Fatal("sharing-off paste sent local clipboard text")
	}
	if len(remote.keys) == 0 {
		t.Fatal("sharing-off paste did not invoke remote paste")
	}

	remote.keys = nil
	state.typeDesktopClipboard(session)
	if !reflect.DeepEqual(remote.texts, []string{text}) || len(remote.keys) != 0 {
		t.Errorf("explicit typing sent text %q, keys %+v, want only %q", remote.texts, remote.keys, text)
	}

	remote = &typingDesktop{accountUser: "Administrator", accountPassword: text}
	view := &desktopView{session: remote, account: remote}
	view.typeLoginPassword()
	if !reflect.DeepEqual(remote.texts, []string{text}) {
		t.Errorf("login password sent text %q, want %q", remote.texts, text)
	}
	wantKeys := []desktop.KeyEvent{{Key: desktop.KeyEnter, Down: true}, {Key: desktop.KeyEnter}}
	if !reflect.DeepEqual(remote.keys, wantKeys) {
		t.Errorf("login password sent keys %+v, want only Enter", remote.keys)
	}
}
