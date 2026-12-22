package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func requireMCPTransferSetting(t *testing.T, state *State, key, want string) {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.Setting(key)
	if err != nil || !ok || got != want {
		t.Fatalf("setting %s = %q, found=%t, err=%v; want %q", key, got, ok, err, want)
	}
}

func TestMCPTransferPathFormsPreserveHomeRelativeSettings(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		name := "stdio"
		if desktop {
			name = "http"
		}
		t.Run(name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.Click(hitSettings)
			state.selectSettingsCategory(settingsMCP)
			original := t.TempDir()
			key, enter, edit := agentTransferRootsSetting, hitAISetAgentTransferEnter, hitAISetAgentTransferEdit[1]
			if desktop {
				key, enter, edit = desktopTransferRootSetting, hitAISetMCPTransferEdit, hitAISetMCPTransferEdit
				if !state.aiPut(key, original) {
					t.Fatal(state.ai.cfg.notice)
				}
			} else if !state.putAgentTransferRoots([]string{original}) {
				t.Fatal(state.ai.cfg.notice)
			}
			state.Click(enter)
			if state.modal != modalForm {
				t.Fatal("enter path did not open a form")
			}
			// The user's existing home directory is enough for validation; the test
			// never creates files there or changes the process's home directory.
			const directory = "~/."
			state.form.set(0, "  "+directory+"  ")
			state.Click(hitFormSubmit)
			if state.modal != modalNone {
				t.Fatalf("save did not close the form: %s", state.form.dialogError)
			}
			want := directory
			if desktop {
				if state.ai.settings.mcpTransferRoot != directory {
					t.Fatalf("HTTP transfer root = %q", state.ai.settings.mcpTransferRoot)
				}
			} else {
				roots := []string{original, directory}
				if !slices.Equal(state.ai.agentTransferRoots, roots) {
					t.Fatalf("stdio transfer roots = %q, want %q", state.ai.agentTransferRoots, roots)
				}
				encoded, err := json.Marshal(roots)
				if err != nil {
					t.Fatal(err)
				}
				want = string(encoded)
			}
			requireMCPTransferSetting(t, state, key, want)
			state.Click(edit)
			if state.modal != modalForm || state.form.value(0) != directory {
				t.Fatalf("edit did not preserve the entered path: modal=%v value=%q", state.modal, state.form.value(0))
			}
			file := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(file, nil, 0600); err != nil {
				t.Fatal(err)
			}
			for _, invalid := range []string{"relative/path", "~unknown/path", filepath.Join(t.TempDir(), "missing"), file, ""} {
				state.form.set(0, invalid)
				state.Click(hitFormSubmit)
				if state.modal != modalForm || state.form.dialogError == "" {
					t.Fatalf("invalid path %q did not retain the form with an error", invalid)
				}
				requireMCPTransferSetting(t, state, key, want)
			}
		})
	}
}

func TestMCPAgentTransferDuplicateEditRetainsFormAndSetting(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	roots := []string{t.TempDir(), t.TempDir()}
	if !state.putAgentTransferRoots(roots) {
		t.Fatal(state.ai.cfg.notice)
	}
	state.Click(hitAISetAgentTransferEdit[0])
	state.form.set(0, roots[1])
	state.Click(hitFormSubmit)
	if state.modal != modalForm || state.form.dialogError != state.messages.AISettings.TransferPathDuplicate {
		t.Fatalf("duplicate edit: modal=%v error=%q", state.modal, state.form.dialogError)
	}
	if !slices.Equal(state.ai.agentTransferRoots, roots) {
		t.Fatalf("duplicate edit changed roots: %q", state.ai.agentTransferRoots)
	}
	encoded, err := json.Marshal(roots)
	if err != nil {
		t.Fatal(err)
	}
	requireMCPTransferSetting(t, state, agentTransferRootsSetting, string(encoded))
	// Correcting the rejected input replaces only the edited entry.
	roots[0] = t.TempDir()
	state.form.set(0, roots[0])
	state.Click(hitFormSubmit)
	if state.modal != modalNone || !slices.Equal(state.ai.agentTransferRoots, roots) {
		t.Fatalf("corrected edit: modal=%v roots=%q error=%q", state.modal, state.ai.agentTransferRoots, state.form.dialogError)
	}
	encoded, err = json.Marshal(roots)
	if err != nil {
		t.Fatal(err)
	}
	requireMCPTransferSetting(t, state, agentTransferRootsSetting, string(encoded))
}
