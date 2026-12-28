package workbench

import (
	"context"
	"encoding/json"
	"testing"

	"motty/internal/desktop"
)

type preferenceDesktop struct {
	*followingDesktop
	protocol string
}

func (remote *preferenceDesktop) Info() desktop.Info {
	return desktop.Info{Protocol: remote.protocol}
}

func preferenceDialer(requests chan<- desktopRequest, protocol string) func(context.Context, desktopRequest) (desktop.Session, error) {
	return func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		requests <- request
		return &preferenceDesktop{followingDesktop: newFollowingDesktop(64, 48, false), protocol: protocol}, nil
	}
}

func savedPreferenceSession(t *testing.T, path string) (savedState, savedSession) {
	t.Helper()
	saved, _, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Sessions) != 1 {
		t.Fatalf("saved sessions = %d, want 1", len(saved.Sessions))
	}
	return saved, saved.Sessions[0]
}

// Inspect the store after each control action, before closing the window or
// making another save. Reopening and redialing then exercise the same choices.
func TestDesktopPreferenceControlsSaveAndReconnect(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mode          string
		protocol      string
		savedHost     bool
		allowReadOnly bool
	}{
		{name: "proxmox-vnc", mode: "vnc", protocol: "VNC", allowReadOnly: true},
		{name: "proxmox-auto-vnc", mode: "auto", protocol: "VNC", allowReadOnly: true},
		{name: "proxmox-auto-spice", mode: "auto", protocol: "SPICE"},
		{name: "proxmox-spice", mode: "spice", protocol: "SPICE"},
		{name: "temporary-vnc", protocol: "VNC", allowReadOnly: true},
		{name: "saved-vnc", protocol: "VNC", savedHost: true, allowReadOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.options.Invalidate = func() {}
			state.connectionReconnect = reconnectOff
			requests := make(chan desktopRequest, 2)
			state.dialDesktop = preferenceDialer(requests, tc.protocol)

			host := Host{Label: "Desktop", Address: "desktop.example", Protocol: protocolVNC, Clipboard: true}
			if tc.mode != "" {
				state.proxmoxServers = []proxmoxServer{{ID: "cluster", Name: "Lab", URL: "https://lab.example"}}
				host = proxmoxHost(proxmoxTarget{server: "cluster", id: 101, mode: tc.mode}, "Guest")
			} else if tc.savedHost {
				host = addStreamHost(state, host)
			}
			session := state.newHostSession(host)
			if session == nil {
				t.Fatal("desktop tab did not open")
			}
			waitUntil(t, state, "initial desktop", func() bool { return session.desk != nil })
			<-requests
			_, initial := savedPreferenceSession(t, options.StatePath)
			if !initial.Clipboard {
				t.Fatal("initial clipboard preference was not saved")
			}

			for _, shared := range []bool{false, true, false} {
				state.clickDesktop(hitDesktopClipboard)
				if session.host.Clipboard != shared || session.desk.clipboard != shared {
					t.Fatalf("clipboard switch: host=%v view=%v, want %v", session.host.Clipboard, session.desk.clipboard, shared)
				}
				_, saved := savedPreferenceSession(t, options.StatePath)
				if saved.Clipboard != shared {
					t.Fatalf("clipboard switch did not save immediately: got %v, want %v", saved.Clipboard, shared)
				}
			}
			if tc.allowReadOnly {
				state.clickDesktop(hitDesktopReadOnly)
				if !session.host.ReadOnly || !session.desk.readOnly || session.desk.clipboard {
					t.Fatalf("read-only switch: host=%v view=%v clipboard=%v", session.host.ReadOnly, session.desk.readOnly, session.desk.clipboard)
				}
				saved, entry := savedPreferenceSession(t, options.StatePath)
				if !entry.ReadOnly || entry.Clipboard {
					t.Fatalf("read-only switch did not save immediately: readOnly=%v clipboard=%v", entry.ReadOnly, entry.Clipboard)
				}
				if tc.savedHost {
					found := false
					for _, item := range saved.Hosts {
						if item.ID == host.CatalogID {
							found = item.ReadOnly && !item.Clipboard
						}
					}
					if !found {
						t.Fatal("saved VNC host did not retain its preferences")
					}
				}
			}

			previousView := session.desk
			if err := previousView.session.Close(); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, state, "disconnected desktop", func() bool { return previousView.ended && state.canReconnect(session) })
			state.clickDesktop(hitDesktopReconnect)
			waitUntil(t, state, "same-tab reconnect", func() bool { return session.desk != nil && session.desk != previousView })
			request := <-requests
			if request.Host.Clipboard || request.Host.ReadOnly != tc.allowReadOnly || session.desk.clipboard || session.desk.readOnly != tc.allowReadOnly {
				t.Fatalf("same-tab reconnect: request=(clipboard=%v readOnly=%v) view=(clipboard=%v readOnly=%v)", request.Host.Clipboard, request.Host.ReadOnly, session.desk.clipboard, session.desk.readOnly)
			}

			// The JSON form must preserve the session independently of in-memory state.
			saved, _ := savedPreferenceSession(t, options.StatePath)
			data, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			var decoded savedState
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			jsonHost, ok := state.restoreSessionHost(decoded.Sessions[0])
			if !ok || jsonHost.Clipboard || jsonHost.ReadOnly != tc.allowReadOnly {
				t.Fatalf("JSON-restored host: ok=%v clipboard=%v readOnly=%v", ok, jsonHost.Clipboard, jsonHost.ReadOnly)
			}

			restored := newTestState(t, options)
			restored.options.Invalidate = func() {}
			restored.connectionReconnect = reconnectOff
			restoredRequests := make(chan desktopRequest, 1)
			restored.dialDesktop = preferenceDialer(restoredRequests, tc.protocol)
			if len(restored.sessions) != 1 {
				t.Fatalf("restored sessions = %d, want 1", len(restored.sessions))
			}
			reopened := &restored.sessions[0]
			if reopened.host.Clipboard || reopened.host.ReadOnly != tc.allowReadOnly {
				t.Fatalf("restored host: clipboard=%v readOnly=%v", reopened.host.Clipboard, reopened.host.ReadOnly)
			}
			restored.reconnect(reopened)
			waitUntil(t, restored, "reconnected desktop", func() bool { return reopened.desk != nil })
			restoredRequest := <-restoredRequests
			if restoredRequest.Host.Clipboard || restoredRequest.Host.ReadOnly != tc.allowReadOnly || reopened.desk.clipboard || reopened.desk.readOnly != tc.allowReadOnly || reopened.reusePolicy.clipboard {
				t.Fatalf("reconnect: request=(clipboard=%v readOnly=%v) view=(clipboard=%v readOnly=%v) reuse=%v", restoredRequest.Host.Clipboard, restoredRequest.Host.ReadOnly, reopened.desk.clipboard, reopened.desk.readOnly, reopened.reusePolicy.clipboard)
			}
			if tc.allowReadOnly {
				restored.clickDesktop(hitDesktopReadOnly)
				if reopened.host.ReadOnly || reopened.desk.readOnly || reopened.desk.clipboard {
					t.Fatal("turning read-only off did not retain the disabled clipboard preference")
				}
				_, entry := savedPreferenceSession(t, options.StatePath)
				if entry.ReadOnly || entry.Clipboard {
					t.Fatalf("turning read-only off was not saved: readOnly=%v clipboard=%v", entry.ReadOnly, entry.Clipboard)
				}
			}
		})
	}
}

// Read-only suppresses sharing temporarily; it must not erase an enabled
// clipboard preference that should resume when read-only is turned off.
func TestVNCReadOnlyKeepsEnabledClipboardAcrossRestore(t *testing.T) {
	for _, kind := range []string{"proxmox", "temporary", "saved"} {
		t.Run(kind, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.connectionReconnect = reconnectOff
			requests := make(chan desktopRequest, 1)
			state.dialDesktop = preferenceDialer(requests, "VNC")
			host := Host{Label: "Desktop", Address: "desktop.example", Protocol: protocolVNC, Clipboard: true}
			switch kind {
			case "proxmox":
				state.proxmoxServers = []proxmoxServer{{ID: "cluster", Name: "Lab", URL: "https://lab.example"}}
				host = proxmoxHost(proxmoxTarget{server: "cluster", id: 101, mode: "vnc"}, "Guest")
			case "saved":
				host = addStreamHost(state, host)
			}
			session := state.newHostSession(host)
			if session == nil {
				t.Fatal("desktop tab did not open")
			}
			waitUntil(t, state, "initial desktop", func() bool { return session.desk != nil })
			<-requests
			state.clickDesktop(hitDesktopReadOnly)
			_, entry := savedPreferenceSession(t, options.StatePath)
			if !entry.ReadOnly || !entry.Clipboard || session.desk.clipboard {
				t.Fatalf("read-only save: readOnly=%v preference=%v view=%v", entry.ReadOnly, entry.Clipboard, session.desk.clipboard)
			}

			restored := newTestState(t, options)
			restored.connectionReconnect = reconnectOff
			restoredRequests := make(chan desktopRequest, 1)
			restored.dialDesktop = preferenceDialer(restoredRequests, "VNC")
			if len(restored.sessions) != 1 {
				t.Fatalf("restored sessions = %d, want 1", len(restored.sessions))
			}
			reopened := &restored.sessions[0]
			restored.reconnect(reopened)
			waitUntil(t, restored, "read-only desktop", func() bool { return reopened.desk != nil })
			request := <-restoredRequests
			if !request.Host.ReadOnly || !request.Host.Clipboard || !reopened.desk.readOnly || reopened.desk.clipboard || reopened.reusePolicy.clipboard {
				t.Fatalf("read-only reconnect: request=(readOnly=%v clipboard=%v) view=(readOnly=%v clipboard=%v) reuse=%v", request.Host.ReadOnly, request.Host.Clipboard, reopened.desk.readOnly, reopened.desk.clipboard, reopened.reusePolicy.clipboard)
			}
			restored.clickDesktop(hitDesktopReadOnly)
			if reopened.host.ReadOnly || !reopened.host.Clipboard || reopened.desk.readOnly || !reopened.desk.clipboard || !reopened.reusePolicy.clipboard {
				t.Fatal("leaving read-only did not resume the enabled clipboard preference")
			}
			_, entry = savedPreferenceSession(t, options.StatePath)
			if entry.ReadOnly || !entry.Clipboard {
				t.Fatalf("leaving read-only was not saved: readOnly=%v clipboard=%v", entry.ReadOnly, entry.Clipboard)
			}
		})
	}
}

func TestProxmoxDesktopPreferenceJSONCompatibility(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.proxmoxServers = []proxmoxServer{{ID: "cluster"}}
	for _, tc := range []struct {
		name      string
		entry     string
		clipboard bool
		readOnly  bool
	}{
		{name: "older session", entry: `{"pve_server":"cluster","pve_vm":101,"pve_mode":"vnc"}`, clipboard: true},
		{name: "vnc disabled", entry: `{"pve_server":"cluster","pve_vm":101,"pve_mode":"vnc","protocol":"vnc","read_only":true}`, readOnly: true},
		{name: "vnc enabled", entry: `{"pve_server":"cluster","pve_vm":101,"pve_mode":"vnc","protocol":"vnc","clipboard":true}`, clipboard: true},
		{name: "auto disabled", entry: `{"pve_server":"cluster","pve_vm":101,"pve_mode":"auto","protocol":"vnc"}`},
		{name: "spice disabled", entry: `{"pve_server":"cluster","pve_vm":101,"pve_mode":"spice","protocol":"spice","read_only":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entry savedSession
			if err := json.Unmarshal([]byte(tc.entry), &entry); err != nil {
				t.Fatal(err)
			}
			host, ok := state.restoreSessionHost(entry)
			if !ok || host.Clipboard != tc.clipboard || host.ReadOnly != tc.readOnly {
				t.Fatalf("restored: ok=%v clipboard=%v readOnly=%v, want %v/%v", ok, host.Clipboard, host.ReadOnly, tc.clipboard, tc.readOnly)
			}
		})
	}
}
