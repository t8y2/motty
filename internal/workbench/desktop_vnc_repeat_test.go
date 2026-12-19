package workbench

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

func TestVNCHeldArrowReachesTheServerAsRepeatedDowns(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	driver := desktopDriver(t, state)
	picture := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	if err := driver.Click(picture.Bounds.X+picture.Bounds.Width/2, picture.Bounds.Y+picture.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := driver.KeyDown(gfx.KeyLeft, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := driver.KeyUp(gfx.KeyLeft, ""); err != nil {
		t.Fatal(err)
	}
	var keys [][]byte
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		keys = nil
		for _, message := range fixture.got() {
			if len(message) == 8 && message[0] == 4 {
				keys = append(keys, message)
			}
		}
		if len(keys) >= 5 {
			break
		}
	}
	if len(keys) != 5 {
		t.Fatalf("server received %d key events, want four downs and one up", len(keys))
	}
	for index, message := range keys {
		want := byte(1)
		if index == 4 {
			want = 0
		}
		if message[1] != want || binary.BigEndian.Uint32(message[4:]) != 0xff51 {
			t.Fatalf("key event %d=%v", index, message)
		}
	}
}

func TestDesktopRepeatWithoutARemotePressStaysLocal(t *testing.T) {
	remote := &desktopNotesRecorder{followingDesktop: newFollowingDesktop(800, 600, false)}
	view := newDesktopView(remote, false)
	view.press(gfx.KeyLeft, "", desktop.KeyEvent{Key: desktop.KeyLeft, Repeat: true})
	view.release(gfx.KeyLeft, "")
	if keys := remote.takeKeys(); len(keys) != 0 {
		t.Fatalf("repeat of a shortcut leaked to remote: %+v", keys)
	}
}
