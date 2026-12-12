//go:build darwin || linux || windows

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/i18n"
)

func TestCLIModelDiscoveryPickerThroughNativeInput(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.English, i18n.TraditionalChinese} {
		t.Run(language.String(), func(t *testing.T) {
			w := newSettingsWorld(t, newLister())
			s := w.state
			s.setLanguage(language)
			s.setAppearance(appearanceLight)
			db, _ := s.aiStore()
			if err := db.SaveProvider(store.Provider{ID: "cli", Name: "Codex CLI", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			s.ai.cfg.selected = "cli"
			fetch := &aiFetch{providerID: "cli", cancel: func() {}}
			s.ai.cfg.fetch = fetch
			s.aiFetchDone(fetch, []llm.ModelInfo{{ID: "default"}, {ID: "vendor/chat-one"}, {ID: "vendor/chat-two"}}, nil, "")
			s.settings.jump = s.messages.AISettings.ModelsTitle
			view, err := headless.Open(s.WindowConfig(app.Config{Title: "CLI model catalog", Width: 1280, Height: 960, Tree: Tree(), Paint: s.Paint, OnKey: s.Key, OnPointer: s.Pointer, OnScroll: s.Scroll, OnResize: s.Resize}), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			view.Rest()
			found := false
			for _, hit := range view.Snapshot().Hits {
				if hit.ID == hitAISetModelUse.At(2) && !hit.Block && !hit.Disabled {
					if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
						t.Fatal(err)
					}
					found = true
					break
				}
			}
			if !found {
				t.Fatal("discovered model's Use button is unreachable")
			}
			view.Rest()
			if !s.aiIsDefault("cli", "vendor/chat-two") {
				t.Fatal("native input did not select the discovered model")
			}
			if dir := os.Getenv("MOTTY_CLI_MODELS_SCREENSHOTS"); dir != "" {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := view.Screenshot(filepath.Join(dir, fmt.Sprintf("cli-models-%s.png", language))); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
