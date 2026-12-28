package workbench

import (
	"strings"
	"testing"

	"motty/internal/desktop"
)

func TestProxmoxDisplayPreferencesSurviveReconnect(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		screen uint32
		region desktop.Rect
	}{
		{mode: "vnc", screen: 2},
		{mode: "vnc", region: desktop.Rect{X: 4, Y: 6, Width: 32, Height: 24}},
		{mode: "spice"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			_, options := newWorld(t)
			s := newTestState(t, options)
			s.proxmoxServers = []proxmoxServer{{ID: "cluster", Name: "Lab", URL: "https://lab.example"}}
			target := proxmoxTarget{"cluster", 101, tc.mode}
			host := proxmoxHost(target, "Guest")
			host.Clipboard = false
			if tc.mode == "vnc" {
				host.ShowLocalPointer, host.ReadOnly = true, true
				host.ColorDepth, host.PreferredEncoding = 16, desktop.EncodingZRLE
				host.DesktopScreen, host.DesktopRegion = tc.screen, tc.region
			}
			requests := make(chan desktopRequest, 1)
			s.dialDesktop = preferenceDialer(requests, strings.ToUpper(tc.mode))
			tab := s.newHostSession(host)
			waitUntil(t, s, "desktop", func() bool { return tab.desk != nil })
			<-requests
			s.setDesktopChromeless(tab, true)

			restored := newTestState(t, options)
			if len(restored.sessions) != 1 {
				t.Fatalf("restored %d tabs", len(restored.sessions))
			}
			restored.dialDesktop = s.dialDesktop
			reopened := &restored.sessions[0]
			restored.reconnect(reopened)
			waitUntil(t, restored, "reconnected desktop", func() bool { return reopened.desk != nil })
			got := (<-requests).Host
			if !reopened.desk.chromeless || got.Clipboard || got.ReadOnly != host.ReadOnly || got.pve != target ||
				got.ShowLocalPointer != host.ShowLocalPointer || got.ColorDepth != host.ColorDepth ||
				got.PreferredEncoding != host.PreferredEncoding || got.DesktopScreen != tc.screen || got.DesktopRegion != tc.region {
				t.Fatal("desktop preferences changed on reconnect")
			}
		})
	}
}

func TestProxmoxRestoreKeepsConsoleRoute(t *testing.T) {
	entry := savedSession{PVEServer: "cluster", PVEVM: 101, PVEMode: "spice", Address: "other.example"}
	entry.Protocol, entry.ViaSSH, entry.ProxyProfile = "vnc", true, "other"
	entry.ReadOnly, entry.ShowLocalPointer, entry.ColorDepth = true, true, 16
	host := restoreProxmoxHost(entry)
	if host.Protocol != protocolSPICE || !host.SpiceTLS || host.ViaSSH || host.ProxyProfile != "" || host.Address == entry.Address ||
		host.ReadOnly || host.ShowLocalPointer || host.ColorDepth != 0 || host.Clipboard {
		t.Fatal("saved transport overrode SPICE console settings")
	}
	entry.PVEMode, entry.ColorDepth = "vnc", 77
	entry.DesktopScreen = 3
	entry.DesktopRegion = &savedDesktopRegion{Width: 12, Height: 12}
	host = restoreProxmoxHost(entry)
	if host.ViaSSH || host.ProxyProfile != "" || !host.ReadOnly || host.Clipboard || host.ColorDepth != 0 || host.DesktopScreen != 3 || !host.DesktopRegion.Empty() {
		t.Fatal("VNC route or display validation changed")
	}
}
