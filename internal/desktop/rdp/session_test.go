package rdp

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	"motty/internal/desktop"
	rdpcore "motty/internal/rdpcore"
)

// Standard RDP security has no certificate step to ask the password at, so the
// question is asked before the connection is opened. A cancelled question must
// not dial.
func TestStandardSecurityAsksForThePasswordBeforeDialing(t *testing.T) {
	cancelled := errors.New("cancelled")
	var asked bool
	dial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dialed before the password question was answered")
		return nil, nil
	}
	_, err := Open(context.Background(), dial, "127.0.0.1:3389", desktop.Options{
		Username: "alice", StandardSecurity: true,
		AskPassword: func() (string, error) {
			asked = true
			return "", cancelled
		},
	})
	if !asked {
		t.Fatal("the password was not asked for")
	}
	if !errors.Is(err, cancelled) {
		t.Fatalf("open error = %v, want the cancelled question", err)
	}
}

func TestQualityOptionsReachTheRDPClient(t *testing.T) {
	apply := func(opts desktop.Options) *rdpcore.Options {
		config := rdpcore.DefaultOptions()
		applyQuality(config, opts)
		return config
	}
	// A host that never chose keeps what a session has always had.
	config := apply(desktop.Options{})
	if config.Depth != 32 || !config.GFX {
		t.Errorf("default: depth %d, GFX %v", config.Depth, config.GFX)
	}
	if config.Wallpaper || config.FullWindowDrag || config.MenuAnimations || config.DesktopComposition ||
		!config.Theming || !config.CursorShadow || !config.FontSmoothing {
		t.Errorf("default effects: %+v", config)
	}
	// A lower depth is only honoured without the graphics pipeline.
	for _, depth := range []int{24, 16} {
		config := apply(desktop.Options{ColorDepth: depth})
		if int(config.Depth) != depth || config.GFX {
			t.Errorf("depth %d: got depth %d, GFX %v", depth, config.Depth, config.GFX)
		}
	}
	// 8 is not an RDP choice of this client: it stays at 32.
	if config := apply(desktop.Options{ColorDepth: 8}); config.Depth != 32 || !config.GFX {
		t.Errorf("depth 8: got depth %d, GFX %v", config.Depth, config.GFX)
	}
	// Every effect has its own switch, both ways.
	config = apply(desktop.Options{Effects: &desktop.Effects{Wallpaper: true, WindowDrag: true, Animations: true, Composition: true}})
	if !config.Wallpaper || !config.FullWindowDrag || !config.MenuAnimations || !config.DesktopComposition ||
		config.Theming || config.CursorShadow || config.FontSmoothing {
		t.Errorf("custom effects: %+v", config)
	}
}

func TestSecurityOptionsReachTheRDPClient(t *testing.T) {
	apply := func(opts desktop.Options) *rdpcore.Options {
		config := rdpcore.DefaultOptions()
		applySecurity(config, opts)
		return config
	}
	config := apply(desktop.Options{})
	if config.Security != rdpcore.SecurityNegotiate || config.LegacyTLS || config.RawNTLM {
		t.Errorf("default: security %d, legacy TLS %v, raw NTLM %v", config.Security, config.LegacyTLS, config.RawNTLM)
	}
	if config := apply(desktop.Options{TLSOnly: true}); config.Security != rdpcore.SecurityTLSOnly {
		t.Errorf("TLS only: security %d", config.Security)
	}
	if config := apply(desktop.Options{StandardSecurity: true}); config.Security != rdpcore.SecurityStandard {
		t.Errorf("standard security: security %d", config.Security)
	}
	if config := apply(desktop.Options{LegacyTLS: true, RawNTLM: true}); !config.LegacyTLS || !config.RawNTLM {
		t.Errorf("compatibility switches: legacy TLS %v, raw NTLM %v", config.LegacyTLS, config.RawNTLM)
	}
}

func TestAudioOptionsReachTheRDPClient(t *testing.T) {
	config := rdpcore.DefaultOptions()
	applyAudio(config, desktop.Options{})
	if config.Sound != nil || config.AudioInput != nil {
		t.Fatalf("default audio options set callbacks: Sound=%v AudioInput=%v", config.Sound != nil, config.AudioInput != nil)
	}

	config = rdpcore.DefaultOptions()
	applyAudio(config, desktop.Options{Audio: true, Microphone: true})
	if config.Sound == nil || config.AudioInput == nil {
		t.Fatalf("enabled audio options missing callbacks: Sound=%v AudioInput=%v", config.Sound != nil, config.AudioInput != nil)
	}
}

func TestMarkDirtyKeepsOnlyUncoveredRects(t *testing.T) {
	session := &Session{}
	full := desktop.Rect{Width: 100, Height: 100}
	for range 20 {
		session.markDirty(0, 0, 100, 100)
	}
	if len(session.dirty) != 1 || session.dirty[0] != full {
		t.Fatalf("repeated full updates = %v, want one", session.dirty)
	}
	session.markDirty(10, 10, 5, 5)
	if len(session.dirty) != 1 {
		t.Fatalf("a covered rect was kept: %v", session.dirty)
	}
	session = &Session{}
	session.markDirty(10, 10, 5, 5)
	session.markDirty(30, 30, 5, 5)
	session.markDirty(0, 0, 100, 100)
	if len(session.dirty) != 1 || session.dirty[0] != full {
		t.Fatalf("covering rect left %v", session.dirty)
	}
}

type recordedKeyboardEvent struct {
	unicode bool
	code    uint16
	pressed bool
	repeat  bool
}

type recordingKeyboard struct {
	events []recordedKeyboardEvent
}

func (k *recordingKeyboard) SendKeyboard(scancode uint16, pressed, repeat bool) error {
	k.events = append(k.events, recordedKeyboardEvent{code: scancode, pressed: pressed, repeat: repeat})
	return nil
}

func (k *recordingKeyboard) SendUnicode(codepoint uint16, pressed, repeat bool) error {
	k.events = append(k.events, recordedKeyboardEvent{unicode: true, code: codepoint, pressed: pressed, repeat: repeat})
	return nil
}

// TestSendTextUsesScancodesForUSKeyboardAndUnicodeForOtherRunes verifies issue
// #2582: SendText sends printable US-keyboard ASCII characters as scancode
// press/release pairs (matching SendKey, so Windows consoles like PowerShell
// PSReadLine and xrdp terminals receive them), while characters outside a US
// keyboard (accented, CJK, surrogate-pair emoji) go as Unicode events.
func TestSendTextUsesScancodesForUSKeyboardAndUnicodeForOtherRunes(t *testing.T) {
	rec := &recordingKeyboard{}
	session := &Session{input: rec}

	if err := session.SendText("hostname"); err != nil {
		t.Fatalf("SendText(hostname): %v", err)
	}
	wantHostname := []recordedKeyboardEvent{
		{code: 0x23, pressed: true}, {code: 0x23, pressed: false}, // h
		{code: 0x18, pressed: true}, {code: 0x18, pressed: false}, // o
		{code: 0x1F, pressed: true}, {code: 0x1F, pressed: false}, // s
		{code: 0x14, pressed: true}, {code: 0x14, pressed: false}, // t
		{code: 0x31, pressed: true}, {code: 0x31, pressed: false}, // n
		{code: 0x1E, pressed: true}, {code: 0x1E, pressed: false}, // a
		{code: 0x32, pressed: true}, {code: 0x32, pressed: false}, // m
		{code: 0x12, pressed: true}, {code: 0x12, pressed: false}, // e
	}
	if !slices.Equal(rec.events, wantHostname) {
		t.Fatalf("SendText(hostname) = %+v, want %+v", rec.events, wantHostname)
	}

	// Shifted US characters wrap Left Shift (0x2A), CRLF/CR/LF become Enter,
	// Tab becomes Tab, and non-US characters (BMP and surrogate pairs) use Unicode.
	rec.events = nil
	if err := session.SendText("A!\r\n\té世🎉\x00\x7f"); err != nil {
		t.Fatalf("SendText(mixed): %v", err)
	}
	wantMixed := []recordedKeyboardEvent{
		// A: Shift down, 'a' (0x1E) down/up, Shift up
		{code: 0x2A, pressed: true}, {code: 0x1E, pressed: true}, {code: 0x1E, pressed: false}, {code: 0x2A, pressed: false},
		// !: Shift down, '1' (0x02) down/up, Shift up
		{code: 0x2A, pressed: true}, {code: 0x02, pressed: true}, {code: 0x02, pressed: false}, {code: 0x2A, pressed: false},
		// \r\n -> single Enter (0x1C)
		{code: 0x1C, pressed: true}, {code: 0x1C, pressed: false},
		// \t -> Tab (0x0F)
		{code: 0x0F, pressed: true}, {code: 0x0F, pressed: false},
		// é (U+00E9) -> Unicode down/up
		{unicode: true, code: 0x00E9, pressed: true}, {unicode: true, code: 0x00E9, pressed: false},
		// 世 (U+4E16) -> Unicode down/up
		{unicode: true, code: 0x4E16, pressed: true}, {unicode: true, code: 0x4E16, pressed: false},
		// 🎉 (U+1F389 -> surrogate pair 0xD83C, 0xDF89) -> high/low down, high/low up
		{unicode: true, code: 0xD83C, pressed: true}, {unicode: true, code: 0xDF89, pressed: true},
		{unicode: true, code: 0xD83C, pressed: false}, {unicode: true, code: 0xDF89, pressed: false},
	}
	if !slices.Equal(rec.events, wantMixed) {
		t.Fatalf("SendText(mixed) = %+v, want %+v", rec.events, wantMixed)
	}
}

func TestSendTextRespectsHeldShiftAndBoundsLength(t *testing.T) {
	rec := &recordingKeyboard{}
	session := &Session{input: rec, shift: true}

	// With Shift held, 'A' needs no extra Shift press, while 'a' temporarily
	// releases Shift and restores it afterwards.
	if err := session.SendText("Aa"); err != nil {
		t.Fatalf("SendText(Aa): %v", err)
	}
	want := []recordedKeyboardEvent{
		{code: 0x1E, pressed: true}, {code: 0x1E, pressed: false},
		{code: 0x2A, pressed: false}, {code: 0x1E, pressed: true}, {code: 0x1E, pressed: false}, {code: 0x2A, pressed: true},
	}
	if !slices.Equal(rec.events, want) {
		t.Fatalf("SendText(Aa) with shift held = %+v, want %+v", rec.events, want)
	}

	if err := session.SendText(strings.Repeat("a", maxTyped+1)); err == nil {
		t.Fatal("SendText exceeding maxTyped succeeded, want error")
	}
}
