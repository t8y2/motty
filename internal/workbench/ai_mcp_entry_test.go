package workbench

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"motty/internal/i18n"

	"github.com/vivaui/viva/text"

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
			for _, scenario := range []struct {
				preview bool
				copy    bool
			}{{preview: true, copy: true}, {preview: true}, {}} {
				var canvas gfx.Canvas
				canvas.SetTree(&tree)
				page := settingsPage{state: state, width: width}
				state.windowPage().Draw(&canvas, gfx.Rect{Width: width, Height: 1200}, func() {
					state.paintAIMCPConfig(&page, "off", scenario.preview, scenario.copy)
				})
				if scenario.preview && len(cfg.mcpPreviewLines) == 0 {
					t.Fatal("ready HTTP endpoint did not paint a configuration preview")
				}
				if scenario.preview && strings.Contains(strings.Join(cfg.mcpPreviewLines, ""), state.ai.mcpToken) {
					t.Fatal("HTTP preview exposed the token")
				}
				if scenario.preview && !scenario.copy && !strings.Contains(strings.Join(cfg.mcpPreviewLines, ""), "NAMED_CLIENT_TOKEN") {
					t.Fatal("HTTP template preview did not show the named-client token placeholder")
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
				if full.ID.IsZero() || full.Disabled == scenario.preview || entry.ID.IsZero() != (client == aiMCPCodex) {
					t.Fatalf("wrong copy actions for client %v at %v (copyReady=%v)", client, width, scenario.copy)
				}
				if client == aiMCPCodex {
					continue
				}
				a, b := full.Bounds, entry.Bounds
				if entry.Disabled == scenario.preview || a.X < 0 || b.X < 0 || max(a.X+a.Width, b.X+b.Width) > width || (a.X+a.Width > b.X && a.Y+a.Height > b.Y) {
					t.Fatalf("copy controls at width %v: full=%v entry=%v", width, a, b)
				}
			}
		}
	}
}

func TestMCPRemoteHostSelectorPaintsAsCombobox(t *testing.T) {
	state := &State{pal: &darkPalette, theme: darkPalette.theme(), messages: i18n.For(i18n.English)}
	state.ai.settings.mcpEnabled = true
	state.ai.settings.mcpListenHost = "0.0.0.0"
	state.ai.mcpAddr = "127.0.0.1:17890"
	state.ai.mcpRemoteAddr = "192.168.1.10:17890"
	state.ai.mcpToken = "test-token"
	state.ai.mcpRemoteHostChoicesBind = "0.0.0.0"
	state.ai.mcpRemoteHosts = []string{"10.0.0.12", "192.168.1.10"}
	var canvas gfx.Canvas
	canvas.SetTree(&tree)
	state.windowPage().Draw(&canvas, gfx.Rect{Width: 1400, Height: 120}, func() {
		state.declareAIMCPRemoteHostSelect()
	})
	if _, ok := hitByID(&canvas, hitAISetMCPRemoteHost); !ok {
		t.Fatal("remote host combobox hit is missing")
	}
}

func TestAgentCommandPathSetting(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	cfg := &state.ai.cfg
	cfg.agentProgram, cfg.agentDataDir = "/Applications/Motty.app/Contents/MacOS/motty", "/data"
	cfg.agentPreviewConfig = ""
	if got := state.aiAgentPreview(); !strings.Contains(got, cfg.agentProgram) {
		t.Fatalf("empty command path did not use the running Motty: %s", got)
	}
	custom := "/opt/Motty App/motty"
	state.aiSettingsClick(hitAISetAgentCommand)
	if !cfg.agentCmdEditing {
		t.Fatal("pressing the command path did not start editing")
	}
	cfg.agentCmdInput.Insert(custom)
	if res, handled := state.aiSettingsKey(gfx.KeyEvent{Target: hitAISetAgentCommand, Key: gfx.KeyEnter}); !handled || !res.Handled {
		t.Fatal("Enter did not commit the command path")
	}
	if got := state.ai.settings.agentCommand; got != custom {
		t.Fatalf("stored command path %q, want %q", got, custom)
	}
	if got := state.aiAgentPreview(); !strings.Contains(got, custom) || strings.Contains(got, cfg.agentProgram) {
		t.Fatalf("preview did not follow the command path: %s", got)
	}
	if stored, ok, err := state.ai.store.Setting(agentCommandSetting); err != nil || !ok || stored != custom {
		t.Fatalf("setting not persisted: %q, %v, %v", stored, ok, err)
	}
	state.aiSettingsClick(hitAISetAgentCommand)
	cfg.agentCmdInput.SetSelection(text.Range{Start: 0, End: cfg.agentCmdInput.RuneCount()})
	cfg.agentCmdInput.Insert("")
	state.aiCommitAgentCommand()
	if got := state.aiAgentPreview(); !strings.Contains(got, cfg.agentProgram) || strings.Contains(got, custom) {
		t.Fatalf("clearing the command path did not restore the running Motty: %s", got)
	}
}
