package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
	"motty/internal/desktop"
)

func TestRDPDeepLinkCarriesAlternateShell(t *testing.T) {
	tests := []struct {
		link    string
		want    string
		wantVia bool
	}{
		{"rdp://alice@bastion.example?shell=user+OTP%3A123456", "user OTP:123456", false},
		{"rdp://alice@bastion.example:3390/?shell=cmd.exe", "cmd.exe", false},
		{"rdp+ssh://alice@bastion.example/?shell=sso%20OTP%3Aabc%2Bdef", "sso OTP:abc+def", true},
	}
	for _, tt := range tests {
		parsed, err := parseConnection(tt.link)
		if err != nil {
			t.Fatalf("parseConnection(%q): %v", tt.link, err)
		}
		if parsed.protocol != protocolRDP || parsed.alternateShell != tt.want || parsed.viaSSH != tt.wantVia {
			t.Errorf("parseConnection(%q) = protocol %v shell %q viaSSH %v, want RDP %q viaSSH %v",
				tt.link, parsed.protocol, parsed.alternateShell, parsed.viaSSH, tt.want, tt.wantVia)
		}
	}
}

func TestDesktopLinksRefuseBadAlternateShellQueries(t *testing.T) {
	tooLong := strings.Repeat("a", 32768)
	for _, link := range []string{
		"rdp://alice@host?foo=1",
		"rdp://alice@host?shell=a&shell=b",
		"rdp://alice@host?shell=",
		"rdp://alice@host?shell=cmd%0A/t",
		"rdp://alice@host?shell=" + tooLong,
		"rdp://alice@host?shell=%ZZ",
		"vnc://host?shell=cmd.exe",
		"rdp+ssh://alice@host?workdir=C:%5C",
	} {
		if parsed, err := parseConnection(link); err == nil {
			t.Errorf("parseConnection(%q) = %+v, want an error", link, parsed)
		}
	}
}

func TestRDPAlternateShellSurvivesSaving(t *testing.T) {
	want := Host{Protocol: protocolRDP, AlternateShell: "sso-user OTP:123456"}
	var got Host
	if !got.applyTransport(want.transport()) || got.AlternateShell != want.AlternateShell {
		t.Fatalf("alternate shell after saving = %q, want %q", got.AlternateShell, want.AlternateShell)
	}
	if (Host{Protocol: protocolVNC, AlternateShell: "cmd.exe"}).transport().AlternateShell != "" {
		t.Error("a VNC host saved an alternate shell")
	}
	first := savedHost{ID: "rdp", savedTransport: savedTransport{Protocol: "rdp", AlternateShell: "one"}}
	second := first
	second.AlternateShell = "two"
	if sameSavedHost(first, second) {
		t.Error("changing only the alternate shell was not seen as a host change")
	}
}

func TestRDPHostFormEditsAlternateShell(t *testing.T) {
	state := newTestState(t, testOptions(t))
	editor := &state.editor
	editor.reset()
	editor.setProtocol(protocolRDP)
	editor.address.Insert("win.example.com")
	editor.user.Insert("alice")
	editor.alternateShell.Insert("  cmd.exe /c echo sso  ")
	if got := editor.validate(state.hosts, 0, state.messages); got != "" {
		t.Fatalf("valid alternate shell was rejected: %q", got)
	}
	host := editor.host(0)
	if host.AlternateShell != "cmd.exe /c echo sso" {
		t.Fatalf("saved alternate shell = %q, want trimmed value", host.AlternateShell)
	}
	editor.alternateShell = text.Editor{}
	editor.alternateShell.Insert(strings.Repeat("a", 32768))
	if got := editor.validate(state.hosts, 0, state.messages); got != state.messages.Desktop.ErrAlternateShell {
		t.Fatalf("overlong alternate shell error = %q, want %q", got, state.messages.Desktop.ErrAlternateShell)
	}
	editor.load(host)
	if got := editor.alternateShell.String(); got != host.AlternateShell {
		t.Fatalf("reloaded alternate shell = %q, want %q", got, host.AlternateShell)
	}

	other := &state.editor
	other.reset()
	other.setProtocol(protocolVNC)
	other.address.Insert("vnc.example.com")
	other.alternateShell.Insert("cmd.exe")
	if built := other.host(0); built.AlternateShell != "" {
		t.Fatalf("a VNC host kept alternate shell %q", built.AlternateShell)
	}
}

func TestRDPDeepLinkAlternateShellReachesConnection(t *testing.T) {
	for _, tt := range []struct {
		name string
		link string
		want string
	}{
		{"link overrides saved host for that connection", "rdp://alice@win.example.com/?shell=user+OTP%3A123456", "user OTP:123456"},
		{"saved host value without link shell", "rdp://alice@win.example.com/", "saved.exe"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.options.Invalidate = func() {}
			state.connectionReconnect = reconnectOff
			added := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, AlternateShell: "saved.exe"})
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
				if request.Host.AlternateShell != tt.want {
					t.Errorf("connection alternate shell = %q, want %q", request.Host.AlternateShell, tt.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the desktop connection was not opened")
			}
			for _, host := range state.hosts {
				if host.ID == added.ID && host.AlternateShell != "saved.exe" {
					t.Errorf("saved host alternate shell = %q, want it unchanged", host.AlternateShell)
				}
			}
		})
	}
}

func TestCommandPalettePrefillsAlternateShell(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openNewHostFromTarget("rdp://alice@win.example.com:3390?shell=cmd.exe")
	if state.modal != modalNewHost {
		t.Fatalf("modal = %v, want the host dialog", state.modal)
	}
	if got := state.editor.alternateShell.String(); got != "cmd.exe" {
		t.Errorf("prefilled alternate shell = %q, want cmd.exe", got)
	}
	if got := state.editor.protocol; got != protocolRDP {
		t.Errorf("prefilled protocol = %v, want RDP", got)
	}
}

func TestRedactLaunchTextHidesAlternateShell(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"rdp://alice@host?shell=user%20OTP%3A123456", "rdp://alice@host?shell=***"},
		{"rdp+ssh://alice:pw@host:3390?shell=cmd.exe", "rdp+ssh://alice:***@host:3390?shell=***"},
		{"rdp://host:3389/?shell=a&Shell=b", "rdp://host:3389/?shell=***&Shell=***"},
		{"rdp://host/?shell=a", "rdp://host/?shell=***"},
	} {
		if got := redactLaunchText(tt.in); got != tt.want {
			t.Errorf("redactLaunchText(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
