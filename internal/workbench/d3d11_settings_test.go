package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestD3D11LowMemoryUploadsForNewWindows(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		opts := freshOptions(t)
		opts.D3D11Renderer = true
		opts.Group = NewGroup()
		opts.OpenContentWindow = application.OpenContentWindow
		opts.Invalidate = func() {}
		first := newTestState(t, opts)
		if first.WindowConfig(app.Config{}).D3D11LowMemoryUploads {
			t.Fatal("a new profile enabled low-memory uploads by default")
		}
		opts.WindowID = 2
		peer := newTestState(t, opts)
		driver := paneDriver(t, first, gfx.Size{Width: 1200, Height: 1000})
		clickPaintedHit(t, driver, hitWindowSettings)
		clickPaintedHit(t, driver, hitSettingsCategoryList.At(int(settingsGeneral)))
		clickPaintedHit(t, driver, hitSettingsAdvancedGroup.At(int(settingsAdvGeneral)))
		clickPaintedHit(t, driver, hitD3D11LowMemoryUploads)

		// Open a child from a window that was already open when the setting changed.
		peer.notes.list = []savedNote{{ID: "note", Title: "Note"}}
		peer.openNoteWindow("note")
		if len(host.windows) != 1 || !host.windows[0].config.D3D11LowMemoryUploads {
			t.Fatal("the native note window did not use the setting changed in another window")
		}
		peer.restoreSettingsDefaults(settingsAppearance)
		if !first.WindowConfig(app.Config{}).D3D11LowMemoryUploads {
			t.Fatal("restoring appearance defaults changed a general setting")
		}
		peer.restoreSettingsDefaults(settingsGeneral)
		if first.WindowConfig(app.Config{}).D3D11LowMemoryUploads {
			t.Fatal("restoring general defaults left low-memory uploads on")
		}
		if len(host.windows) != 1 || host.windows[0].done || !host.windows[0].config.D3D11LowMemoryUploads {
			t.Fatal("changing the setting replaced the open note window or its renderer configuration")
		}

		clickPaintedHit(t, driver, hitD3D11LowMemoryUploads)
		peer.Close()
		first.Close()
		opts.Group, opts.WindowID = NewGroup(), 1
		restarted := newTestState(t, opts)
		if !restarted.WindowConfig(app.Config{}).D3D11LowMemoryUploads {
			t.Fatal("the first window after restarting did not use the saved setting")
		}
	})
}

func TestD3D11SettingVisibility(t *testing.T) {
	for _, tc := range []struct {
		name  string
		d3d11 bool
	}{{"Windows", true}, {"other renderers", false}} {
		t.Run(tc.name, func(t *testing.T) {
			opts := freshOptions(t)
			opts.D3D11Renderer = tc.d3d11
			opts.StartAtLogin = &LoginStart{Enabled: func() (bool, error) { return false, nil }}
			opts.SetTrayIcon = func(bool) {}
			s := newTestState(t, opts)
			s.restoreLocal(savedState{D3D11LowMemoryUploads: true})
			if got := s.WindowConfig(app.Config{}).D3D11LowMemoryUploads; got != tc.d3d11 {
				t.Errorf("window with a saved preference uses low-memory uploads = %t, want %t", got, tc.d3d11)
			}
			s.setActiveSection(sectionSettings)
			s.selectSettingsCategory(settingsGeneral)
			s.settings.advOpen[settingsAdvGeneral] = true
			var canvas gfx.Canvas
			s.Paint(&canvas, gfx.Size{Width: 1200, Height: 1800})
			toggle, shown := hitByID(&canvas, hitD3D11LowMemoryUploads)
			if shown {
				login, hasLogin := hitByID(&canvas, hitSettingsLoginToggle)
				tray, hasTray := hitByID(&canvas, hitSettingsTrayIconToggle)
				if !hasLogin || !hasTray || login.Bounds.Y >= tray.Bounds.Y || tray.Bounds.Y >= toggle.Bounds.Y {
					t.Fatal("the D3D11 toggle should sit in the advanced group below start at login and the tray icon")
				}
			}
			searchSettings(t, s, "GPU")
			found := slices.ContainsFunc(s.settings.results[:s.settings.count], func(entry settingsEntry) bool {
				return entry.category == settingsGeneral && entry.label == s.messages.SettingsD3D11Memory
			})
			if shown != tc.d3d11 || found != tc.d3d11 {
				t.Fatalf("general row shown = %t, listed in search = %t, want %t", shown, found, tc.d3d11)
			}
		})
	}
}
