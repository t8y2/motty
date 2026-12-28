package workbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"motty/internal/desktop"
)

func TestRDPDeepLinkCarriesResolution(t *testing.T) {
	tests := []struct {
		link      string
		want      desktopSize
		wantShell string
		wantVia   bool
	}{
		{"rdp://alice@bastion.example?width=1920&height=1080", desktopSize{1920, 1080}, "", false},
		{"rdp://alice@bastion.example:3390/?height=1080&width=1920", desktopSize{1920, 1080}, "", false},
		{"rdp+ssh://alice@bastion.example/?width=1920&height=1080", desktopSize{1920, 1080}, "", true},
		{"rdp://alice@bastion.example?resolution=1920x1080", desktopSize{1920, 1080}, "", false},
		{"rdp://alice@bastion.example?resolution=1366x768", desktopSize{1366, 768}, "", false},
		{"rdp://alice@bastion.example?width=1921&height=1080", desktopSize{1920, 1080}, "", false},
		{"rdp://alice@bastion.example?shell=user+OTP%3A123&width=1920&height=1080", desktopSize{1920, 1080}, "user OTP:123", false},
	}
	for _, tt := range tests {
		parsed, err := parseConnection(tt.link)
		if err != nil {
			t.Fatalf("parseConnection(%q): %v", tt.link, err)
		}
		if parsed.protocol != protocolRDP || parsed.desktopSize != tt.want || parsed.alternateShell != tt.wantShell || parsed.viaSSH != tt.wantVia {
			t.Errorf("parseConnection(%q) = protocol %v size %+v shell %q viaSSH %v, want RDP %+v %q viaSSH %v",
				tt.link, parsed.protocol, parsed.desktopSize, parsed.alternateShell, parsed.viaSSH, tt.want, tt.wantShell, tt.wantVia)
		}
	}
}

func TestDesktopLinksRefuseBadResolutionQueries(t *testing.T) {
	for _, link := range []string{
		"rdp://alice@host?width=1920",
		"rdp://alice@host?height=1080",
		"rdp://alice@host?width=&height=1080",
		"rdp://alice@host?width=abc&height=1080",
		"rdp://alice@host?width=0&height=1080",
		"rdp://alice@host?width=1920&height=100000",
		"rdp://alice@host?width=1920&width=1280&height=1080",
		"rdp://alice@host?width=1920&height=1080&height=720",
		"rdp://alice@host?resolution=",
		"rdp://alice@host?resolution=1920",
		"rdp://alice@host?resolution=1920x",
		"rdp://alice@host?resolution=1920x100000",
		"rdp://alice@host?resolution=1920x1080&resolution=1280x720",
		"rdp://alice@host?width=1920&height=1080&resolution=1920x1080",
		"rdp://alice@host?width=1920&height=1080&foo=1",
		"rdp://alice@host?resolution=1920x1080&shell=",
		"vnc://host?width=1920&height=1080",
		"vnc://host?resolution=1920x1080",
		"spice://host?width=1920&height=1080",
	} {
		if parsed, err := parseConnection(link); err == nil {
			t.Errorf("parseConnection(%q) = %+v, want an error", link, parsed)
		}
	}
}

func TestRDPDeepLinkResolutionReachesConnection(t *testing.T) {
	for _, tt := range []struct {
		name string
		link string
		want desktopSize
	}{
		{"link overrides saved host for that connection", "rdp://alice@win.example.com/?resolution=1920x1080", desktopSize{1920, 1080}},
		{"saved host resolution without link resolution", "rdp://alice@win.example.com/", desktopSize{1280, 720}},
		{"temporary host uses the link resolution", "rdp://alice@temp.example.com/?width=1600&height=900", desktopSize{1600, 900}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.options.Invalidate = func() {}
			state.connectionReconnect = reconnectOff
			added := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, DesktopWidth: 1280, DesktopHeight: 720})
			requests := make(chan desktopRequest, 1)
			state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
				requests <- request
				return nil, errors.New("stop")
			}
			parsed, err := parseConnection(tt.link)
			if err != nil {
				t.Fatalf("parseConnection(%q): %v", tt.link, err)
			}
			state.connectParsed(parsed)
			select {
			case request := <-requests:
				got := desktopSize{request.Host.DesktopWidth, request.Host.DesktopHeight}
				if got != tt.want {
					t.Errorf("connection desktop size = %+v, want %+v", got, tt.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the desktop connection was not opened")
			}
			for _, host := range state.hosts {
				if host.ID == added.ID && (host.DesktopWidth != 1280 || host.DesktopHeight != 720) {
					t.Errorf("saved host desktop size = %dx%d, want it unchanged", host.DesktopWidth, host.DesktopHeight)
				}
			}
		})
	}
}

func TestCommandPalettePrefillsResolution(t *testing.T) {
	for _, tt := range []struct {
		link       string
		want       desktopSize
		wantCustom string
	}{
		{"rdp://alice@win.example.com:3390?width=1920&height=1080", desktopSize{1920, 1080}, ""},
		{"rdp://alice@win.example.com?resolution=1366x768", desktopSize{1366, 768}, "1366 × 768"},
	} {
		state := newTestState(t, testOptions(t))
		state.openNewHostFromTarget(tt.link)
		if state.modal != modalNewHost {
			t.Fatalf("modal = %v, want the host dialog", state.modal)
		}
		wantChoice := tt.want
		if tt.wantCustom != "" {
			wantChoice = customDesktopSize
		}
		if state.editor.resolution != wantChoice {
			t.Errorf("prefilled resolution = %+v, want %+v", state.editor.resolution, wantChoice)
		}
		if got := state.editor.resolutionCustom.String(); got != tt.wantCustom {
			t.Errorf("prefilled custom resolution = %q, want %q", got, tt.wantCustom)
		}
		if got := state.editor.validate(state.hosts, 0, state.messages); got != "" {
			t.Fatalf("prefilled resolution was rejected: %q", got)
		}
		host := state.editor.host(0)
		if got := (desktopSize{host.DesktopWidth, host.DesktopHeight}); got != tt.want {
			t.Errorf("built host desktop size = %+v, want %+v", got, tt.want)
		}
	}
}
