package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestQuickConnectHintHostsPageEmptyClickAndExampleFill(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)

	// Consume the initial window-open focus request so subsequent assertions
	// verify that quick-connect actions genuinely request focus on Paint.
	_, _ = paintedTexts(state)

	state.Click(hitConnect)
	if len(state.sessions) != 0 {
		t.Fatalf("empty Connect click opened %d sessions, want 0", len(state.sessions))
	}
	if !state.chrome.quickConnectHintOpen {
		t.Fatal("empty Connect click did not open quick-connect syntax popover")
	}

	canvas, texts := paintedTexts(state)
	if got := canvas.FocusOnce(); got != hitSearch {
		t.Fatalf("FocusOnce after empty Connect click = %v, want %v", got, hitSearch)
	}
	if !state.pendingFocus.IsZero() {
		t.Fatalf("pendingFocus after Paint = %v, want cleared", state.pendingFocus)
	}
	if !contains(texts, state.messages.QuickConnectHint.Title) {
		t.Fatalf("popover title %q not painted; texts=%v", state.messages.QuickConnectHint.Title, texts)
	}
	if _, ok := hitByID(canvas, hitQuickConnectExample.At(0)); !ok {
		t.Fatal("first quick-connect example hit not found in popover")
	}

	state.Click(hitQuickConnectExample.At(0))
	if state.chrome.quickConnectHintOpen {
		t.Fatal("popover remained open after clicking an example")
	}
	if got, want := state.typedQuery(), quickConnectExamples[0].template; got != want {
		t.Fatalf("search text = %q, want %q", got, want)
	}

	canvas, texts = paintedTexts(state)
	if got := canvas.FocusOnce(); got != hitSearch {
		t.Fatalf("FocusOnce after example fill = %v, want %v", got, hitSearch)
	}
	if !state.pendingFocus.IsZero() {
		t.Fatalf("pendingFocus after example fill Paint = %v, want cleared", state.pendingFocus)
	}
	wantConnect := fmt.Sprintf(state.messages.ConnectWithProtocolFmt, "SSH")
	if !contains(texts, wantConnect) {
		t.Fatalf("expected toolbar connect label %q when typing SSH target; texts=%v", wantConnect, texts)
	}
	if hit, ok := hitByID(canvas, hitConnect); !ok || hit.Disabled {
		t.Fatalf("hitConnect ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}
}

func TestQuickConnectHintHostsPageZeroSavedHostsAndSingleLabelHost(t *testing.T) {
	t.Run("zero saved hosts shows quick-connect empty state", func(t *testing.T) {
		state := newTestState(t, freshOptions(t))
		typeSearch(state, "ssh ops@10.0.0.5")

		canvas, texts := paintedTexts(state)
		if !contains(texts, state.messages.QuickConnectHint.EmptyTitle) {
			t.Fatalf("expected quick-connect empty title %q with 0 saved hosts; texts=%v", state.messages.QuickConnectHint.EmptyTitle, texts)
		}
		if contains(texts, state.messages.HostsEmpty) {
			t.Fatalf("HostsEmpty should not shadow temporary-connect empty state; texts=%v", texts)
		}
		if hit, ok := hitByID(canvas, hitConnectEmpty); !ok || hit.Disabled {
			t.Fatalf("hitConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
		}
	})

	t.Run("single-label hostname previews and connects when no saved host matches", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		typeSearch(state, "localhost")

		canvas, texts := paintedTexts(state)
		wantConnect := fmt.Sprintf(state.messages.ConnectWithProtocolFmt, "SSH")
		if !contains(texts, wantConnect) {
			t.Fatalf("expected connect label %q for single-label host; texts=%v", wantConnect, texts)
		}
		if hit, ok := hitByID(canvas, hitConnectEmpty); !ok || hit.Disabled {
			t.Fatalf("hitConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
		}

		state.Click(hitConnectEmpty)
		if len(state.sessions) != 1 || state.sessions[0].host.Address != "localhost" {
			t.Fatalf("sessions after connecting single-label host = %+v, want localhost", state.sessions)
		}
	})
}

func TestQuickConnectHintHostsPageEmptyStateConnectAndRedaction(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)

	typeSearch(state, "ssh://alice:topsecret@10.20.30.40:2222")
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.QuickConnectHint.EmptyTitle) {
		t.Fatalf("expected temporary-connect empty title %q; texts=%v", state.messages.QuickConnectHint.EmptyTitle, texts)
	}
	hit, ok := hitByID(canvas, hitConnectEmpty)
	if !ok || hit.Disabled {
		t.Fatalf("hitConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}
	if strings.Contains(hit.Label, "topsecret") {
		t.Fatalf("empty-state connect button leaked password in %q", hit.Label)
	}
	if !strings.Contains(hit.Label, "10.20.30.40") {
		t.Fatalf("empty-state connect button = %q, want target host included", hit.Label)
	}

	state.Click(hitConnectEmpty)
	if len(state.sessions) != 1 {
		t.Fatalf("sessions after hitConnectEmpty = %d, want 1", len(state.sessions))
	}
	got := state.sessions[0].host
	if got.Protocol != protocolSSH || got.Address != "10.20.30.40" || got.Port != 2222 || got.User != "alice" {
		t.Fatalf("connected host = %+v, want ssh alice@10.20.30.40:2222", got)
	}
}

func TestQuickConnectHintHostsPanelPopoverAndEmptyConnect(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)

	state.hostsPanel.hintOpen = true
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitQuickConnectPanelExample.At(3)); !ok {
		t.Fatal("telnet example hit not found in sidebar quick-connect popover")
	}

	state.Click(hitQuickConnectPanelExample.At(3))
	if state.hostsPanel.hintOpen {
		t.Fatal("sidebar popover stayed open after selecting an example")
	}
	if got, want := state.hostsPanel.search.Text(), quickConnectExamples[3].template; got != want {
		t.Fatalf("sidebar search text = %q, want %q", got, want)
	}
	if state.pendingFocus != hitHostsPanelSearch {
		t.Fatalf("pendingFocus = %v, want %v", state.pendingFocus, hitHostsPanelSearch)
	}

	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, hitHostsPanelQuickConnect); !ok || hit.Disabled {
		t.Fatalf("hitHostsPanelQuickConnect ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}
	if hit, ok := hitByID(&canvas, hitHostsPanelConnectEmpty); !ok || hit.Disabled {
		t.Fatalf("hitHostsPanelConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}

	state.Click(hitHostsPanelConnectEmpty)
	if len(state.sessions) != 2 {
		t.Fatalf("sessions after sidebar empty quick-connect = %d, want 2", len(state.sessions))
	}
	got := state.sessions[1].host
	if got.Protocol != protocolTelnet || got.Address != "192.168.1.10" || got.Port != 23 {
		t.Fatalf("sidebar connected host = %+v, want telnet 192.168.1.10:23", got)
	}
}
