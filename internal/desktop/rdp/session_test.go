package rdp

import (
	"context"
	"errors"
	"net"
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

func TestOpenRejectsInvalidAlternateShellBeforeDialing(t *testing.T) {
	dial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dialed with an invalid alternate shell")
		return nil, nil
	}
	_, err := Open(context.Background(), dial, "127.0.0.1:3389", desktop.Options{
		Username: "alice", Password: "pw", AlternateShell: "cmd\r\n",
	})
	if !errors.Is(err, rdpcore.ErrInvalidAlternateShell) {
		t.Fatalf("open error = %v, want %v", err, rdpcore.ErrInvalidAlternateShell)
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

func TestBitmapEncodingKeeps32BitsIndependentOfAVC(t *testing.T) {
	for _, noAVC := range []bool{false, true} {
		for _, depth := range []int{0, 32} {
			config := rdpcore.DefaultOptions()
			options := desktop.Options{NoH264: noAVC, ColorDepth: depth, Encoding: desktop.EncodingBitmap}
			applyQuality(config, options)
			if config.Depth != 32 || config.GFX {
				t.Errorf("bitmap, depth %d, NoH264 %v: depth %d, GFX %v", depth, noAVC, config.Depth, config.GFX)
			}
			options.Encoding = desktop.EncodingAuto
			applyQuality(config, options)
			if config.Depth != 32 || !config.GFX {
				t.Errorf("automatic, depth %d, NoH264 %v: depth %d, GFX %v", depth, noAVC, config.Depth, config.GFX)
			}
		}
	}
}
