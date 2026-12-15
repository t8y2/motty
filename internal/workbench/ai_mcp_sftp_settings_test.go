package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestMCPHostAccessPrecedesHTTPTransferDirectory(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	m := state.messages.AISettings
	choices := []string{m.AgentHostsNone, m.AgentHostsFollow, m.AgentHostsAll}

	var tall gfx.Canvas
	state.Paint(&tall, gfx.Size{Width: 900, Height: 2800})
	var choose gfx.Hit
	for _, hit := range tall.Hits() {
		if hit.ID == hitAISetMCPTransferChoose {
			choose = hit
			break
		}
	}
	if choose.ID != hitAISetMCPTransferChoose {
		t.Fatal("the HTTP transfer directory has no directory picker")
	}
	for _, label := range choices {
		hit, ok := settingsChoiceInHits(tall.Hits(), label, true)
		if !ok || hit.Bounds.Y+hit.Bounds.Height > choose.Bounds.Y {
			t.Fatalf("host access choice %q must be above the optional HTTP transfer directory", label)
		}
	}

	var narrow gfx.Canvas
	state.Paint(&narrow, gfx.Size{Width: 900, Height: 1600})
	for _, label := range choices {
		if _, ok := settingsChoiceInHits(narrow.Hits(), label, true); !ok {
			t.Fatalf("the narrow MCP page clipped host access choice %q", label)
		}
	}
}
