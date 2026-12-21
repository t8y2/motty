package workbench

import (
	"slices"
	"testing"

	"motty/internal/desktop"
	"motty/internal/sshconn"
)

func TestRDPBitmapChoiceSurvivesEditAndReconnect(t *testing.T) {
	for _, noH264 := range []bool{false, true} {
		host := Host{ID: 1, Protocol: protocolRDP, NoH264: noH264}
		choices, current := colorDepthSelection(true, host.ColorDepth, host.PreferredEncoding)
		if current != choices[0] || current.bitmap {
			t.Fatal("default host should use the graphics pipeline")
		}
		bitmap := colorDepthChoice{bitmap: true}
		if !slices.Contains(choices, bitmap) {
			t.Fatal("bitmap choice missing")
		}
		chosen := host
		bitmap.apply(true, &chosen.ColorDepth, &chosen.PreferredEncoding)
		saved := hostWithQuality(host, chosen)
		if reusePolicyFor(host) == reusePolicyFor(saved) {
			t.Fatal("changing transport must renegotiate the connection")
		}
		var restored Host
		if !restored.applyTransport(saved.transport()) {
			t.Fatal("could not reload host")
		}
		var editor hostEditor
		editor.load(restored)
		if editor.rdpGraphicsEnabled() || editor.noH264 != noH264 {
			t.Fatal("bitmap mode must disable AVC without losing the user's preference")
		}
		edited := editor.host(host.ID)
		_, selection := colorDepthSelection(true, edited.ColorDepth, edited.PreferredEncoding)
		if selection != bitmap || edited.PreferredEncoding != desktop.EncodingBitmap || edited.NoH264 != noH264 {
			t.Fatalf("reloaded choice %+v, encoding %q, NoH264 %v", selection, edited.PreferredEncoding, edited.NoH264)
		}
		current.apply(true, &editor.colorDepth, &editor.desktopEncoding)
		if !editor.rdpGraphicsEnabled() || editor.noH264 != noH264 || editor.host(host.ID).transport().DesktopEncoding != desktop.EncodingAuto {
			t.Fatal("switching back should restore the host's graphics settings")
		}
	}
}

func TestDesktopEncodingStaysWithItsProtocol(t *testing.T) {
	for _, tc := range []struct {
		protocol string
		depth    int
		encoding desktop.Encoding
		want     int
	}{
		{"rdp", 32, desktop.EncodingRaw, 0},
		{"rdp", 24, desktop.EncodingBitmap, 24},
		{"rdp", 16, desktop.EncodingBitmap, 16},
		{"vnc", 32, desktop.EncodingBitmap, 0},
	} {
		var h Host
		if !h.applyTransport(savedTransport{Protocol: tc.protocol, ColorDepth: tc.depth, DesktopEncoding: tc.encoding}) || h.PreferredEncoding != desktop.EncodingAuto || h.ColorDepth != tc.want {
			t.Errorf("%+v: got depth %d, encoding %q", tc, h.ColorDepth, h.PreferredEncoding)
		}
	}
	encoding := desktop.EncodingZRLE
	depth := 0
	choices, _ := colorDepthSelection(false, depth, encoding)
	for _, choice := range choices {
		choice.apply(false, &depth, &encoding)
		if choice.bitmap || encoding != desktop.EncodingZRLE {
			t.Fatal("VNC depth changed its independent encoding")
		}
	}
}

// The web session exposes SetQuality for every protocol, but only VNC can
// use it. RDP must reconnect even when the requested depth remains 32.
type qualityRecorder struct {
	desktop.Session
	updates int
}

func (r *qualityRecorder) SetQuality(int, desktop.Encoding) error {
	r.updates++
	return nil
}

func TestRDPBitmapChangeNeedsReconnectEvenWithQualityAdjuster(t *testing.T) {
	for _, protocol := range []hostProtocol{protocolRDP, protocolVNC} {
		var state State
		recorder := new(qualityRecorder)
		session := &Session{ID: 1, HostID: 1, host: Host{Protocol: protocol}, term: new(terminal), phase: sshconn.PhaseConnected, desk: &desktopView{session: recorder}}
		state.setDesktopQuality(session, func(h *Host) {
			if protocol == protocolRDP {
				h.PreferredEncoding = desktop.EncodingBitmap
			} else {
				h.PreferredEncoding = desktop.EncodingZRLE
			}
		})
		if protocol == protocolRDP {
			if recorder.updates != 0 || state.modal != modalSessionLink || state.sessionLink.session != session.ID || session.reusePolicy.desktopEncoding != desktop.EncodingAuto {
				t.Error("RDP should request a reconnect and keep its current transport until confirmed")
			}
		} else if recorder.updates != 1 || state.modal == modalSessionLink || session.reusePolicy.desktopEncoding != desktop.EncodingZRLE {
			t.Error("VNC should apply a new encoding on the current connection")
		}
	}
}
