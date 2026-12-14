//go:build darwin || windows || linux

package workbench

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/desktop"
)

func desktopTooltipState(t *testing.T, label string, protocol hostProtocol) (*State, *Session) {
	t.Helper()
	if protocol == protocolRDP {
		host := Host{
			Label: label, Address: "win.example.com", User: "alice",
			Protocol: protocolRDP, DesktopScale: desktopScaleStandard, Clipboard: true,
		}
		state, session, _, _, _ := followStateOf(t, 1, true, gfx.Size{Width: 1400, Height: 900}, host)
		return state, session
	}
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(_ context.Context, _ desktopRequest) (desktop.Session, error) {
		return newFollowingDesktop(1280, 720, false), nil
	}
	addStreamHost(state, Host{Label: label, Address: "vnc.example.com", Protocol: protocolVNC, Clipboard: true})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the desktop picture", func() bool { return session.desk != nil && session.desk.width > 0 })
	return state, session
}

func TestDesktopTabHintIncludesFullTitleAndStatus(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
		label    string
	}{
		{name: "short-rdp", protocol: protocolRDP, label: "ali-应用"},
		{name: "long-rdp", protocol: protocolRDP, label: "win-prod-rdp-gateway-01"},
		{name: "vnc", protocol: protocolVNC, label: "linux-desktop-host-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session := desktopTooltipState(t, tc.label, tc.protocol)
			workspaceID := state.deck.ActiveWorkspace()

			paintHint := func() (string, string) {
				t.Helper()
				// Desktop pane bounds (view.area) update when the pane paints, so
				// paint one settle frame after any layout change before inspecting
				// the steady-state tab hint and status strip.
				var canvas gfx.Canvas
				state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
				canvas = gfx.Canvas{}
				state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
				hit, ok := hitByID(&canvas, hitTabList.At(int(workspaceID)))
				if !ok {
					t.Fatal("desktop tab not painted")
				}
				strip := state.desktopStripLeft(session.desk, session)
				if strip == "" {
					t.Fatal("desktopStripLeft returned empty string")
				}
				return hit.Hint, strip
			}

			for _, orientation := range []tabOrientation{tabsHorizontal, tabsVertical} {
				state.setTabOrientation(orientation)
				hint, strip := paintHint()
				want := sessionHandle(session.ID) + ":" + tc.label + "\n" + session.Address + "\n" + strip
				if hint != want {
					t.Fatalf("orientation %v: hint = %q, want %q", orientation, hint, want)
				}
			}

			// Grouped vertical tabs also show the full name and desktop status.
			state.setVerticalTabsGrouping(true)
			hint, strip := paintHint()
			if want := sessionHandle(session.ID) + ":" + tc.label + "\n" + session.Address + "\n" + strip; hint != want {
				t.Fatalf("grouped vertical tab: hint = %q, want %q", hint, want)
			}

			// Inline rename updates the name shown in the hover hint.
			state.setTabOrientation(tabsHorizontal)
			state.beginTabInline(workspaceID)
			state.tabInline.editor.Insert("renamed-desk")
			state.commitTabInline()
			hint, strip = paintHint()
			if want := sessionHandle(session.ID) + ":renamed-desk\n" + session.Address + "\n" + strip; hint != want {
				t.Fatalf("after rename: hint = %q, want %q", hint, want)
			}

			lockTab(t, state, workspaceID)
			hint, strip = paintHint()
			if want := sessionHandle(session.ID) + ":renamed-desk\n" + session.Address + "\n" + strip + "\n" + state.messages.TabLockedHint; hint != want {
				t.Fatalf("locked desktop tab: hint = %q, want %q", hint, want)
			}
		})
	}
}

func TestDesktopTabHoverTooltipRendersFullTitleAndStatus(t *testing.T) {
	const fullTitle = "win-prod-rdp-gateway-01"
	state, session := desktopTooltipState(t, fullTitle, protocolRDP)
	workspaceID := state.deck.ActiveWorkspace()

	var canvas gfx.Canvas
	view, err := headless.Open(app.Config{
		Title: "Desktop Tab Hover Tooltip", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, TextInput: state.TerminalInput,
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize,
	}, &canvas, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	tabID := hitTabList.At(int(workspaceID))
	tabHit, ok := hitByIDSnapshot(view.Snapshot().Hits, tabID)
	if !ok {
		t.Fatal("desktop tab hit not found")
	}
	// Strip text updates on the headless viewport size; re-read it after Rest.
	strip := state.desktopStripLeft(session.desk, session)
	title := sessionHandle(session.ID) + ":" + fullTitle
	wantHint := title + "\n" + session.Address + "\n" + strip
	if tabHit.Hint != wantHint {
		t.Fatalf("tab hint = %q, want %q", tabHit.Hint, wantHint)
	}

	if err := view.Move(tabHit.Bounds.X+tabHit.Bounds.Width/2, tabHit.Bounds.Y+tabHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.tooltip.Showing() != tabID {
		t.Fatalf("tooltip showing = %v, want %v", state.tooltip.Showing(), tabID)
	}

	var tooltipLines []string
	for _, text := range canvas.Texts() {
		if text.Layer == tooltipLayer {
			tooltipLines = append(tooltipLines, text.Value)
		}
	}
	if !slices.Contains(tooltipLines, title) || !slices.Contains(tooltipLines, session.Address) || !slices.Contains(tooltipLines, strip) {
		t.Fatalf("rendered tooltip lines = %q, want %q, %q and %q (hint=%q)", tooltipLines, title, session.Address, strip, strings.ReplaceAll(tabHit.Hint, "\n", "\\n"))
	}
}
