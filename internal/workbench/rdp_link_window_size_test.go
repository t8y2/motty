package workbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

func TestRDPDeepLinkCarriesWindowSize(t *testing.T) {
	for _, tt := range []struct {
		link string
		want desktopSize
	}{
		{"rdp://alice@bastion.example?size=1920x1080", desktopSize{1920, 1080}},
		{"rdp://alice@bastion.example:3390/?size=1366x768&shell=user+OTP%3A123456", desktopSize{1366, 768}},
		{"rdp+ssh://alice@bastion.example/?size=1600x900", desktopSize{1600, 900}},
		{"rdp://alice@bastion.example?size=1365x768", desktopSize{1365, 768}},
		{"rdp://alice@bastion.example?size=720x465", desktopSize{720, 465}},
	} {
		parsed, err := parseConnection(tt.link)
		if err != nil {
			t.Fatalf("parseConnection(%q): %v", tt.link, err)
		}
		if parsed.protocol != protocolRDP || parsed.windowSize != tt.want || parsed.desktopSize != (desktopSize{}) {
			t.Errorf("parseConnection(%q) = protocol %v window %+v desktop %+v, want RDP window %+v with automatic desktop",
				tt.link, parsed.protocol, parsed.windowSize, parsed.desktopSize, tt.want)
		}
	}
}

func TestDesktopLinksRefuseBadWindowSizeQueries(t *testing.T) {
	for _, link := range []string{
		"rdp://alice@host?size=",
		"rdp://alice@host?size=1920",
		"rdp://alice@host?size=1920x",
		"rdp://alice@host?size=abcx1080",
		"rdp://alice@host?size=200x200",
		"rdp://alice@host?size=719x465",
		"rdp://alice@host?size=720x464",
		"rdp://alice@host?size=1920x100000",
		"rdp://alice@host?size=1920x1080&size=1280x720",
		"rdp://alice@host?size=1920x1080&resolution=1920x1080",
		"rdp://alice@host?size=1920x1080&width=1920&height=1080",
		"rdp://alice@host?size=1920x1080&foo=1",
		"vnc://host?size=1920x1080",
		"vnc://host?resolution=1920x1080",
	} {
		if parsed, err := parseConnection(link); err == nil {
			t.Errorf("parseConnection(%q) = %+v, want an error", link, parsed)
		}
	}
}

func TestLaunchWindowSize(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want gfx.Size
		ok   bool
	}{
		{[]string{"rdp://alice@bastion.example?size=1920x1080"}, gfx.Size{Width: 1920, Height: 1080}, true},
		{[]string{"-url", "rdp+ssh://alice@bastion.example:3390?size=1366x768"}, gfx.Size{Width: 1366, Height: 768}, true},
		{[]string{"rdp://alice@bastion.example?resolution=1920x1080"}, gfx.Size{}, false},
		{[]string{"ssh://alice@host"}, gfx.Size{}, false},
		{[]string{"--reuse-window"}, gfx.Size{}, false},
	} {
		got, ok := LaunchWindowSize(tt.args)
		if got != tt.want || ok != tt.ok {
			t.Errorf("LaunchWindowSize(%q) = %v, %v; want %v, %v", tt.args, got, ok, tt.want, tt.ok)
		}
	}
}

func TestSizedLinkOpensNewWindow(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	closeShells(t, state)
	raised := 0
	state.options.Raise = func() { raised++ }
	var gotSize gfx.Size
	var opened *State
	state.options.OpenSizedWindow = func(size gfx.Size, adopt func(*State)) error {
		gotSize = size
		opened = newTestState(t, testOptions(t))
		opened.options.Invalidate = func() {}
		adopt(opened)
		return nil
	}
	state.Launch([]string{"rdp://alice@bastion.example:3389?shell=user+OTP%3A123456&size=1366x768"})
	state.Wake()
	if gotSize != (gfx.Size{Width: 1366, Height: 768}) {
		t.Fatalf("opened window size = %v, want 1366x768", gotSize)
	}
	if opened == nil {
		t.Fatal("no sized window was opened")
	}
	if opened.modal != modalOpenLink {
		t.Fatalf("new window dialog = %v, want the link confirmation", opened.modal)
	}
	if opened.launchTarget.alternateShell != "user OTP:123456" || opened.launchTarget.host != "bastion.example" {
		t.Errorf("new window target = %+v, want the link's host and shell", opened.launchTarget)
	}
	if opened.launchTarget.windowSize != (desktopSize{}) {
		t.Errorf("new window target still asks for size %+v", opened.launchTarget.windowSize)
	}
	if state.modal != modalNone {
		t.Errorf("the receiving window showed the link dialog (modal %v)", state.modal)
	}
	if raised != 0 {
		t.Errorf("the receiving window was raised %d times, want the sized window to open on its own", raised)
	}
}

func TestSizedLinkStaysInWindowOpenedForIt(t *testing.T) {
	_, options := newWorld(t)
	options.Invalidate = func() {}
	options.SizedForLink = true
	options.OpenSizedWindow = func(gfx.Size, func(*State)) error {
		t.Fatal("a link opened a second window for a window opened at its size")
		return nil
	}
	state := newTestState(t, options)
	closeShells(t, state)
	state.connectionReconnect = reconnectOff
	state.Resize(gfx.Size{Width: 1920, Height: 1080})
	requests := make(chan desktopRequest, 1)
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		requests <- request
		return nil, errors.New("stop")
	}
	state.Launch([]string{"rdp://alice@bastion.example:3389?shell=user+OTP%3A123456&size=1920x1080"})
	state.Wake()
	if state.modal != modalOpenLink {
		t.Fatalf("modal = %v, want the link dialog in this window", state.modal)
	}
	if state.launchTarget.desktopSize != (desktopSize{}) || state.launchTarget.alternateShell != "user OTP:123456" {
		t.Fatalf("launch target = %+v, want the shell with automatic desktop", state.launchTarget)
	}
	state.clickLaunchDialog(hitLaunchConnect)
	select {
	case request := <-requests:
		if request.Host.DesktopWidth != 0 || request.Host.DesktopHeight != 0 {
			t.Errorf("size link became fixed desktop %dx%d, want automatic", request.Host.DesktopWidth, request.Host.DesktopHeight)
		}
		if len(state.sessions) != 1 {
			t.Fatalf("sessions = %d, want the one opened by the link", len(state.sessions))
		}
		want := state.desktopTargetFor(&state.sessions[0], state.sessions[0].host.Chromeless)
		if request.Width != want.width || request.Height != want.height {
			t.Errorf("connection target = %dx%d, want the pane target %dx%d", request.Width, request.Height, want.width, want.height)
		}
		if request.Width != 1920 || request.Height >= 1080 || request.Height <= 0 {
			t.Errorf("connection target = %dx%d, want the pane of a 1920x1080 window", request.Width, request.Height)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the desktop connection was not opened")
	}
}

func TestTypedSizedLinkConnectsInSizedWindow(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	closeShells(t, state)
	var gotSize gfx.Size
	var child *State
	childRequests := make(chan desktopRequest, 1)
	state.options.OpenSizedWindow = func(size gfx.Size, adopt func(*State)) error {
		gotSize = size
		_, childOptions := newWorld(t)
		child = newTestState(t, childOptions)
		child.options.Invalidate = func() {}
		child.connectionReconnect = reconnectOff
		child.Resize(gfx.Size{Width: 1600, Height: 900})
		child.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
			childRequests <- request
			return nil, errors.New("stop")
		}
		adopt(child)
		return nil
	}
	parsed, err := parseConnection("rdp://alice@bastion.example?size=1600x900")
	if err != nil {
		t.Fatalf("parseConnection: %v", err)
	}
	state.connectParsed(parsed)
	if gotSize != (gfx.Size{Width: 1600, Height: 900}) {
		t.Fatalf("opened window size = %v, want 1600x900", gotSize)
	}
	if child == nil {
		t.Fatal("no window was opened")
	}
	if len(state.sessions) != 0 {
		t.Errorf("the original window opened %d sessions, want the sized window to hold it", len(state.sessions))
	}
	child.Wake()
	select {
	case request := <-childRequests:
		if request.Host.DesktopWidth != 0 || request.Host.DesktopHeight != 0 {
			t.Errorf("size link became fixed desktop %dx%d, want automatic", request.Host.DesktopWidth, request.Host.DesktopHeight)
		}
		if request.Width <= 0 || request.Height <= 0 || request.Height >= 900 {
			t.Errorf("connection target = %dx%d, want the pane under the 1600x900 window", request.Width, request.Height)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sized window did not connect")
	}
}
