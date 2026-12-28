package workbench

import (
	"runtime"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

// The MCP page shows one client configuration at a time, chosen by how the
// client connects, and lists the sections in the order external access is
// set up.
func TestMCPPageShowsOneWayInAtATime(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1200, Height: 3600})
		return &canvas
	}
	canvas := paint()
	checkUpgradeHint := func(visible bool) {
		t.Helper()
		if canvasTextContains(canvas, "v0.5.5") != visible {
			t.Fatalf("expected legacy stdio upgrade instructions visible=%t", visible)
		}
		typeInto(state, hitSettingsSearch, "v0.5.5")
		state.settingsSearching()
		results := state.settings.results[:state.settings.count]
		found := false
		for _, result := range results {
			if result.category == settingsMCP && result.anchor == state.messages.AISettings.MCPSecConnectVia {
				found = true
			}
		}
		if found != visible {
			t.Fatalf("upgrade instructions visible=%t, search results %v", visible, results)
		}
		state.clearSettingsSearch()
	}
	checkUpgradeHint(false)
	if _, ok := hitByID(canvas, hitAISetMCPCopy); !ok {
		t.Fatal("the HTTP client configuration is not shown first")
	}
	if _, ok := hitByID(canvas, hitAISetAgentCopy); ok {
		t.Fatal("both client configurations are shown at once")
	}
	if _, ok := hitByID(canvas, hitAISetAgentCommand); ok {
		t.Fatal("the stdio command path is shown beside the HTTP configuration")
	}
	m := state.messages.AISettings
	clickSettingsChoiceInRow(t, state, m.MCPSecConnectVia, state.mcpViaLabel(mcpViaStdio))
	canvas = paint()
	checkUpgradeHint(runtime.GOOS == "darwin")
	if _, ok := hitByID(canvas, hitAISetAgentCopy); !ok {
		t.Fatal("choosing stdio did not show its configuration")
	}
	if _, ok := hitByID(canvas, hitAISetAgentCommand); !ok {
		t.Fatal("choosing stdio did not show its command path")
	}
	if _, ok := hitByID(canvas, hitAISetMCPCopy); ok {
		t.Fatal("the HTTP configuration stayed beside stdio's")
	}
	// The sections in order.
	var ys []float32
	for _, title := range []string{m.MCPSecConnect, m.MCPSecPermissions, m.MCPSecScope, m.MCPSecService, m.MCPSecActivity} {
		found := false
		for _, text := range canvas.Texts() {
			if text.Value == title {
				ys, found = append(ys, text.Bounds.Y), true
				break
			}
		}
		if !found {
			t.Fatalf("no %q section", title)
		}
	}
	for i := 1; i < len(ys); i++ {
		if ys[i] <= ys[i-1] {
			t.Fatalf("sections out of order: %v", ys)
		}
	}
}
