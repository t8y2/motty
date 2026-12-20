//go:build linux || darwin

package vnc

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"motty/internal/desktop"
)

// Run against a loopback VNC server with a focused xev window, whose log is
// named by MOTTY_VNC_REPEAT_LOG. The real server injects every key into X11.
func TestLiveRepeatedArrowHasNoServerGeneratedRepeats(t *testing.T) {
	address, log := os.Getenv("MOTTY_VNC_REPEAT_ADDR"), os.Getenv("MOTTY_VNC_REPEAT_LOG")
	if address == "" || log == "" {
		t.Skip("requires a private loopback VNC server and xev log")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Open(ctx, (&net.Dialer{}).DialContext, address, desktop.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := strings.Count(read(), "KeyPress event")
	key := desktop.KeyEvent{Key: desktop.KeyLeft, Down: true}
	if err := session.SendKey(key); err != nil {
		t.Fatal(err)
	}
	// Holding a key without client repeats must not manufacture input on the server.
	time.Sleep(800 * time.Millisecond)
	if count := strings.Count(read(), "KeyPress event") - before; count != 1 {
		t.Fatalf("server produced %d presses for one client press", count)
	}
	key.Repeat = true
	for range 3 {
		if err := session.SendKey(key); err != nil {
			t.Fatal(err)
		}
		time.Sleep(40 * time.Millisecond)
	}
	key.Down, key.Repeat = false, false
	if err := session.SendKey(key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(800 * time.Millisecond)
	if count := strings.Count(read(), "KeyPress event") - before; count != 4 {
		t.Fatalf("server received %d presses, want exactly four", count)
	}
}
