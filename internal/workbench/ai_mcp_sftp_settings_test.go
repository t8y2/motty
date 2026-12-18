package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestMCPTransferDirectorySitsWithinHTTPSettings(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)

	var tall gfx.Canvas
	state.Paint(&tall, gfx.Size{Width: 900, Height: 2800})
	token, tokenFound := hitByID(&tall, hitAISetMCPReset)
	choose, chooseFound := hitByID(&tall, hitAISetMCPTransferChoose)
	config, configFound := hitByID(&tall, hitAISetMCPCopy)
	if !tokenFound || !chooseFound || !configFound {
		t.Fatalf("expected token, transfer directory, and HTTP client configuration controls; found %t, %t, %t", tokenFound, chooseFound, configFound)
	}
	// The client's configuration comes first, as the way to connect one; the
	// directory is one of the HTTP service's details, after its token.
	if config.Bounds.Y >= token.Bounds.Y || choose.Bounds.Y <= token.Bounds.Y {
		t.Fatalf("expected the client configuration, then the HTTP token, then the transfer directory (y: config=%v token=%v directory=%v)",
			config.Bounds.Y, token.Bounds.Y, choose.Bounds.Y)
	}
}

func TestMCPHostAccessRemainsReachableInNarrowSettings(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	m := state.messages.AISettings
	choices := []string{m.AgentHostsNone, m.AgentHostsFollow, m.AgentHostsAll}

	size := gfx.Size{Width: 760, Height: 760}
	for offset := float32(0); offset <= 2400; offset += 200 {
		state.settingsScroll = offset
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		visible := true
		for _, label := range choices {
			hit, ok := settingsChoiceInHits(canvas.Hits(), label, true)
			visible = visible && ok && hit.Bounds.Y >= 0 && hit.Bounds.Y+hit.Bounds.Height <= size.Height &&
				hit.Bounds.X >= 0 && hit.Bounds.X+hit.Bounds.Width <= size.Width
		}
		if visible {
			return
		}
	}
	t.Fatal("scrolling the narrow settings page cannot reveal all three host access choices")
}
