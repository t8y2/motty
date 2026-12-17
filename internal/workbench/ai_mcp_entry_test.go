package workbench

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"motty/internal/i18n"

	"github.com/vivaui/viva/gfx"
)

func TestMCPEntryFitsExistingConfig(t *testing.T) {
	state := &State{activeSection: sectionSettings}
	state.ai.settings.mcpEnabled = true
	state.ai.mcpAddr, state.ai.mcpToken = "127.0.0.1:17890", "example-token"
	cfg := &state.ai.cfg
	cfg.agentProgram, cfg.agentDataDir = "C:\\Program Files\\motty.exe", "/data/主机 \"A\""
	var clipboard string
	state.options.SetClipboardText = func(text string) error { clipboard = text; return nil }
	for _, client := range aiMCPClients {
		cfg.mcpClient, cfg.agentClient = client, client
		path := "mcpServers"
		switch client {
		case aiMCPClaude, aiMCPCodeBuddy, aiMCPCodex, aiMCPDeepSeek:
			path = ""
		case aiMCPVSCode:
			path = "servers"
		case aiMCPZCode:
			path = "mcp.servers"
		case aiMCPOpenCode:
			path = "mcp"
		}
		for _, tc := range []struct {
			name               string
			copyAll, copyEntry gfx.ID
		}{
			{"motty-hosts", hitAISetAgentCopy, hitAISetAgentCopyEntry},
			{"motty", hitAISetMCPCopy, hitAISetMCPCopyEntry},
		} {
			t.Run(aiMCPClientName(client)+"/"+tc.name, func(t *testing.T) {
				clipboard = ""
				state.aiSettingsClick(tc.copyAll)
				full := clipboard
				if full == "" {
					t.Fatal("empty full configuration")
				}
				clipboard = ""
				state.aiSettingsClick(tc.copyEntry)
				if path == "" {
					if clipboard != "" {
						t.Fatal("offered an entry for a non-JSON client")
					}
					return
				}
				if clipboard == "" || !strings.Contains(full, clipboard) || cfg.copyTarget != tc.copyEntry || cfg.copied != aiCopyDone {
					t.Fatal("entry or copy feedback differs from the selected export")
				}
				var merged map[string]any
				if err := json.Unmarshal([]byte(`{"existing":{},`+clipboard+`}`), &merged); err != nil {
					t.Fatal(err)
				}
				var obj map[string]any
				if err := json.Unmarshal([]byte(full), &obj); err != nil {
					t.Fatal(err)
				}
				for _, key := range strings.Split(path, ".") {
					next, ok := obj[key].(map[string]any)
					if !ok {
						t.Fatalf("missing object %q in %s", key, path)
					}
					obj = next
				}
				if len(merged) != 2 || merged[tc.name] == nil || !reflect.DeepEqual(merged[tc.name], obj[tc.name]) {
					t.Fatalf("entry does not match %s.%s", path, tc.name)
				}
				if tc.name == "motty-hosts" && !strings.Contains(clipboard, "--data-dir") {
					t.Fatal("missing data directory")
				}
			})
		}
	}
}

func TestMCPEntryUsesCurrentHTTPToken(t *testing.T) {
	state := &State{activeSection: sectionSettings}
	state.ai.cfg.mcpClient = aiMCPVSCode
	state.ai.settings.mcpEnabled = true
	state.ai.mcpAddr = "127.0.0.1:17890"
	var clipboard string
	state.options.SetClipboardText = func(text string) error { clipboard = text; return nil }
	state.aiSettingsClick(hitAISetMCPCopyEntry)
	if clipboard != "" {
		t.Fatal("copied while waiting for a token")
	}
	for _, token := range []string{"first", "replacement"} {
		state.ai.mcpToken = token
		state.aiSettingsClick(hitAISetMCPCopyEntry)
		if !strings.Contains(clipboard, "Bearer "+token) || !strings.Contains(clipboard, state.aiMCPURL()) {
			t.Fatal("copied a stale or masked configuration")
		}
	}
	state.options.SetClipboardText = func(string) error { return errors.New("clipboard unavailable") }
	state.aiSettingsClick(hitAISetMCPCopyEntry)
	if state.ai.cfg.copied != aiCopyFailed || state.ai.cfg.copyTarget != hitAISetMCPCopyEntry {
		t.Fatal("missing copy error on the entry button")
	}
}

func TestMCPEntryControls(t *testing.T) {
	state := &State{pal: &darkPalette, theme: darkPalette.theme(), messages: i18n.For(i18n.English)}
	state.ai.mcpAddr, state.ai.mcpToken = "127.0.0.1:17890", "example-token"
	cfg := &state.ai.cfg
	for _, width := range []float32{320, 680} {
		for _, client := range []aiMCPClient{aiMCPZCode, aiMCPCodex} {
			cfg.mcpClient = client
			for _, ready := range []bool{true, false} {
				var canvas gfx.Canvas
				canvas.SetTree(&tree)
				page := settingsPage{state: state, width: width}
				state.windowPage().Draw(&canvas, gfx.Rect{Width: width, Height: 1200}, func() {
					state.paintAIMCPConfig(&page, "off", ready)
				})
				if ready && strings.Contains(strings.Join(cfg.mcpPreviewLines, ""), state.ai.mcpToken) {
					t.Fatal("HTTP preview exposed the token")
				}
				full, entry := gfx.Hit{}, gfx.Hit{}
				for _, h := range canvas.Hits() {
					switch h.ID {
					case hitAISetMCPCopy:
						full = h
					case hitAISetMCPCopyEntry:
						entry = h
					}
				}
				if full.ID.IsZero() || full.Disabled == ready || entry.ID.IsZero() != (client == aiMCPCodex) {
					t.Fatalf("wrong copy actions for client %v at %v (ready=%v)", client, width, ready)
				}
				if client == aiMCPCodex {
					continue
				}
				a, b := full.Bounds, entry.Bounds
				if entry.Disabled == ready || a.X < 0 || b.X < 0 || max(a.X+a.Width, b.X+b.Width) > width || (a.X+a.Width > b.X && a.Y+a.Height > b.Y) {
					t.Fatalf("copy controls at width %v: full=%v entry=%v", width, a, b)
				}
			}
		}
	}
}
