package vnc

import (
	"encoding/binary"
	"io"
	"testing"
	"time"

	"motty/internal/desktop"
)

func TestRepeatSendsDownEventsAndOneFinalRelease(t *testing.T) {
	for _, key := range []desktop.KeyEvent{{Key: desktop.KeyLeft}, {Key: desktop.KeyRight}, {Rune: 'a', Typed: 'A'}} {
		session, server := open(t, desktop.Options{})
		defer session.Close()
		if _, err := io.ReadFull(server, make([]byte, 10)); err != nil {
			t.Fatal(err)
		}
		for index := range 5 {
			event := key
			event.Down, event.Repeat = index < 4, index > 0 && index < 4
			if err := session.SendKey(event); err != nil {
				t.Fatal(err)
			}
		}
		server.SetReadDeadline(time.Now().Add(time.Second))
		for index := range 5 {
			var message [8]byte
			if _, err := io.ReadFull(server, message[:]); err != nil {
				t.Fatal(err)
			}
			wantDown := byte(1)
			if index == 4 {
				wantDown = 0
			}
			if message[0] != 4 || message[1] != wantDown || binary.BigEndian.Uint32(message[4:]) != keysymFor(key) {
				t.Fatalf("key event %d = %v", index, message)
			}
		}
	}
}
