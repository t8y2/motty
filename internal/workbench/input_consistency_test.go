package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// A real host echoes the bytes it is sent. local is the model receiving the
// final keyboard writes, so a duplicate key appears there even though the
// fake channel's outgoing log looks exactly like one key.
func TestKeyboardPassThroughEchoesOnce(t *testing.T) {
	state, _, _, shell := liveSession(t)
	t0 := state.sessions[0].term
	if !t0.shellWriteEligible(injectionInput{bytes: []byte("llss"), logical: []byte("llss"), typing: true}) {
		t.Fatal("remote prompt did not receive literal keyboard input")
	}
	shell.onWrite = func(p []byte) {
		// Write to the emulator only, not the physical host port, and only for
		// ASCII input; this is its normal terminal echo on a UTF-8 POSIX host.
		if !strings.ContainsAny(string(p), "\x1b\x03\x04\r\n") {
			t0.screen.Write(p)
		}
	}
	if accepted := t0.send([]byte("llss")); !accepted {
		t.Fatal("typing was rejected")
	}
	if got := strings.TrimSpace(strings.Join(rows(t0), "\n")); got != "llss" {
		t.Fatalf("host echo shows %q, want llss", got)
	}
	if got := shell.typed(); got != "llss" {
		t.Fatalf("wire input = %q, want llss", got)
	}

	// Ctrl+C must not be mistaken for a command. Keep it away from the fake
	// host reply because a real shell handles its own quoting and echo.
	shell.onWrite = func(p []byte) {
		if !strings.ContainsAny(string(p), "\x03\x04\r\n") {
			t0.screen.Write(p)
		}
	}
	if accepted := t0.send([]byte("\x03")); !accepted {
		t.Fatal("interrupt was rejected")
	}
	if got := shell.typed(); got != "llss\x03" {
		t.Fatalf("wire input = %q, want llss + Ctrl+C", got)
	}
	if got, want := strings.TrimSpace(strings.Join(rows(t0), "\n")), "llss"; got != want {
		t.Fatalf("interrupt altered view to %q", got)
	}
}

func TestPhysicalKeyAndTextInputUseTheSameRouter(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[len(state.sessions)-1]
	t0 := session.term
	shell.onWrite = func(p []byte) { t0.screen.Write(p) }
	hit := terminalTestHit(state, session)
	for _, event := range []gfx.KeyEvent{
		{Text: "l", Typed: "l", Target: hit},
		{Text: "l", Typed: "l", Target: hit},
		{Text: "s", Typed: "s", Target: hit},
		{Text: "s", Typed: "s", Target: hit},
	} {
		state.Key(event)
	}
	_ = state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
	if got, want := strings.TrimSpace(strings.Join(rows(t0), "\n")), "llssx"; got != want {
		t.Fatalf("physical key and text echo = %q, want %q", got, want)
	}
	if got, want := shell.typed(), "llssx"; got != want {
		t.Fatalf("physical input on wire = %q, want %q", got, want)
	}
}

func rows(t *terminal) []string {
	var out []string
	for y := 0; y < 24; y++ {
		out = append(out, t.screen.RowText(y))
	}
	return out
}
