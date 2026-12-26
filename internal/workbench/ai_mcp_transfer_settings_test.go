package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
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

func transferTestDownloads(t *testing.T) string {
	t.Helper()
	downloads := filepath.Join(transferTestHome(t), "Downloads")
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	return downloads
}

func TestMCPTransferPathFormsPreserveHomeRelativeSettings(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		name := "stdio"
		if desktop {
			name = "http"
		}
		t.Run(name, func(t *testing.T) {
			transferTestDownloads(t)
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
			const directory = "~/Downloads"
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
	downloads := transferTestDownloads(t)
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	roots := []string{t.TempDir(), downloads}
	if !state.putAgentTransferRoots(roots) {
		t.Fatal(state.ai.cfg.notice)
	}
	state.Click(hitAISetAgentTransferEdit[0])
	state.form.set(0, "~/Downloads/")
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
	if state.modal != modalNone || !slices.Equal(state.ai.agentTransferRoots, roots) || state.ai.cfg.notice != "" {
		t.Fatalf("corrected edit: modal=%v roots=%q notice=%q", state.modal, state.ai.agentTransferRoots, state.ai.cfg.notice)
	}
	encoded, err = json.Marshal(roots)
	if err != nil {
		t.Fatal(err)
	}
	requireMCPTransferSetting(t, state, agentTransferRootsSetting, string(encoded))
}

func TestMCPAgentTransferAliasesAcrossEntryAndPicker(t *testing.T) {
	downloads := transferTestDownloads(t)
	options := testOptions(t)
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return downloads, nil }
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	state.Click(hitAISetAgentTransferAdd)

	// Changing the spelling of the row being edited must still persist it.
	state.Click(hitAISetAgentTransferEdit[0])
	state.form.set(0, "~/Downloads")
	state.Click(hitFormSubmit)
	const want = `["~/Downloads"]`
	requireMCPTransferSetting(t, state, agentTransferRootsSetting, want)
	state.Click(hitAISetAgentTransferAdd)
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].detail != state.messages.AISettings.TransferPathDuplicate {
		t.Fatalf("duplicate picker notices = %+v", state.fileNotices.items)
	}
	requireMCPTransferSetting(t, state, agentTransferRootsSetting, want)

	state.Click(hitAISetAgentTransferEnter)
	duplicates := []string{"~/Downloads", "~/Downloads/", downloads}
	link := filepath.Join(t.TempDir(), "downloads-link")
	if err := os.Symlink(downloads, link); err == nil {
		duplicates = append(duplicates, link)
	}
	for _, duplicate := range duplicates {
		state.form.set(0, duplicate)
		state.Click(hitFormSubmit)
		if state.modal != modalForm || state.form.dialogError != state.messages.AISettings.TransferPathDuplicate {
			t.Fatalf("adding %q: modal=%v error=%q", duplicate, state.modal, state.form.dialogError)
		}
		requireMCPTransferSetting(t, state, agentTransferRootsSetting, want)
	}
}

func TestMCPAgentTransferRemoveRevokesSavedAliases(t *testing.T) {
	home := transferTestHome(t)
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	other := t.TempDir()
	if !state.putAgentTransferRoots([]string{"~", other, home}) {
		t.Fatal(state.ai.cfg.notice)
	}
	state.Click(hitAISetAgentTransferRemove[0])
	if !slices.Equal(state.ai.agentTransferRoots, []string{other}) {
		t.Fatalf("after removing the home directory, roots = %q", state.ai.agentTransferRoots)
	}
}
