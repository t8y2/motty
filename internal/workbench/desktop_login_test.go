package workbench

import (
	"context"
	"testing"

	"motty/internal/desktop"
)

// loginDesktop is a remote desktop whose server authenticated a system account
// and still holds it, as macOS Screen Sharing does after ARD authentication: it
// records what the workbench types into it.
type loginDesktop struct {
	*pictureOnly
	text []string
	keys []desktop.KeyEvent
}

func (s *loginDesktop) Info() desktop.Info { return desktop.Info{Protocol: "VNC"} }
func (s *loginDesktop) Account() (string, string, bool) {
	return "yfb", "correct horse battery staple", true
}
func (s *loginDesktop) SendText(text string) error {
	s.text = append(s.text, text)
	return nil
}
func (s *loginDesktop) SendKey(event desktop.KeyEvent) error {
	s.keys = append(s.keys, event)
	return nil
}

// loginState opens a VNC host whose desktop is server.
func loginState(t *testing.T, server desktop.Session) (*State, *Session) {
	t.Helper()
	state, _ := realVNCState(t, "", func(context.Context, desktopRequest) (desktop.Session, error) {
		return server, nil
	})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the desktop", func() bool { return session.desk != nil })
	return state, session
}

// TestTheUserCanTypeTheMacAccountPasswordAtItsLoginWindow: macOS authenticates
// the connection with the account but still shows its own login window, where
// the same password has to be typed. The bar's action types it and presses
// Return, only when the user asks.
func TestTheUserCanTypeTheMacAccountPasswordAtItsLoginWindow(t *testing.T) {
	server := &loginDesktop{pictureOnly: newPictureOnly()}
	state, _ := loginState(t, server)
	canvas := paintDesk(state)
	if _, ok := hitByID(canvas, hitDesktopLogin); !ok {
		t.Fatal("the bar of an account-authenticated desktop offers no login password action")
	}
	state.Click(hitDesktopLogin)
	if len(server.text) != 1 || server.text[0] != "correct horse battery staple" {
		t.Fatalf("typed %q, want the account password once", server.text)
	}
	want := []desktop.KeyEvent{{Key: desktop.KeyEnter, Down: true}, {Key: desktop.KeyEnter}}
	if len(server.keys) != len(want) || server.keys[0] != want[0] || server.keys[1] != want[1] {
		t.Fatalf("keys %+v, want Return pressed and released", server.keys)
	}
}

// The tab's menu holds the same action for a host that shows the picture alone.
func TestTheTabMenuTypesTheMacAccountPasswordToo(t *testing.T) {
	server := &loginDesktop{pictureOnly: newPictureOnly()}
	state, _ := loginState(t, server)
	rightClickTab(state, hitTabList.At(int(state.deck.ActiveWorkspace())))
	canvas := paintDesk(state)
	row, ok := menuHit(canvas, state, hitTabMenuLogin)
	if !ok || row.Disabled {
		t.Fatalf("the tab menu offers the login password as %+v", row)
	}
	chooseMenu(t, state, hitTabMenuLogin)
	if len(server.text) != 1 || server.text[0] != "correct horse battery staple" {
		t.Fatalf("typed %q from the menu, want the account password once", server.text)
	}
}

// A desktop that authenticated no system account has nothing to type.
func TestNoLoginPasswordActionWithoutASystemAccount(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) {
		return newPictureOnly(), nil
	}
	addStreamHost(state, Host{Label: "Pi", Address: "pi.example.com", User: "pi", Protocol: protocolVNC})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the desktop", func() bool { return session.desk != nil })
	if _, ok := hitByID(paintDesk(state), hitDesktopLogin); ok {
		t.Fatal("a password-only desktop offers to type an account password")
	}
	rightClickTab(state, hitTabList.At(int(state.deck.ActiveWorkspace())))
	if _, ok := menuHit(paintDesk(state), state, hitTabMenuLogin); ok {
		t.Fatal("a password-only desktop offers the login password in its tab menu")
	}
}

// A connection that already ended types nothing, even if the action is asked for.
func TestAnEndedDesktopTypesNoLoginPassword(t *testing.T) {
	server := &loginDesktop{pictureOnly: newPictureOnly()}
	state, session := loginState(t, server)
	state.endDesktop(session)
	state.Click(hitDesktopLogin)
	if len(server.text) != 0 {
		t.Fatalf("an ended connection typed %q", server.text)
	}
}

// The whole path the report covers: a server that authenticates a system
// account (as macOS Screen Sharing does), the session that keeps it, and the bar
// action that types the account password and Return into the desktop.
func TestAVNCDesktopTypesTheAccountPasswordAtTheServersLoginWindow(t *testing.T) {
	fixture := startARDFixture(t)
	state, session := vncState(t, fixture)
	waitUntil(t, state, "the account question", func() bool { return state.modal == modalPassword })
	if len(state.passwordFields) != 2 {
		t.Fatalf("the account question has %d fields, want the account and its password", len(state.passwordFields))
	}
	state.passwordFields[0].Insert("yfb")
	state.passwordFields[1].Insert("correct horse")
	state.submitPassword()
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width == 200 })
	if _, ok := hitByID(paintDesk(state), hitDesktopLogin); !ok {
		t.Fatal("the bar of an account-authenticated desktop offers no login password action")
	}
	state.Click(hitDesktopLogin)
	waitUntil(t, state, "the password typed at the login window", func() bool {
		return fixture.typedText() == "correct horse\r"
	})
	if typed := fixture.typedText(); typed != "correct horse\r" {
		t.Fatalf("the desktop received %q (%d input messages), want the account password and Return", typed, len(fixture.got()))
	}
}
