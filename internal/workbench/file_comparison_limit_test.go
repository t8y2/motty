//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func TestComparisonLimitLanguageAndRecovery(t *testing.T) {
	state, d, _ := localConflictDocument(t, "server\n")
	state.setLanguage(i18n.English)
	d.local = false
	d.comparison = fileComparison{
		active: true, baseline: "server\n", computedSet: true, computedValue: "mine\n",
		result: components.DiffCodeLines("server\n", "mine\n"),
	}
	old := state.messages.FileWindow.CompareLimit
	d.editor = *text.NewEditor(strings.Repeat("x\n", fileDiffMaxLines+1))
	d.scheduleDiff()
	state.setLanguage(i18n.Russian)
	d.notices.dismissTitle(d.name)
	limit := state.messages.FileWindow.CompareLimit

	// Only inspect the persistent paragraph, not the comparison status bar.
	check := func(cfg app.Config, comparison bool, want string) {
		t.Helper()
		cfg.Width, cfg.Height = 1120, 760
		view, err := headless.Open(cfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { view.Close() })
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		content := &d.ui.contentBox
		if comparison {
			content = &d.comparison.ui.contentBox
		}
		y := content.Rect().Y
		var header strings.Builder
		for _, run := range view.Snapshot().Texts {
			if run.Bounds.Y < y {
				header.WriteString(run.Value)
			}
		}
		got := header.String()
		if got == "" || strings.Contains(got, old) || strings.Contains(got, limit) != (want == limit) || !strings.Contains(got, want) {
			t.Errorf("comparison=%v: expected warning %q, got header %q", comparison, want, got)
		}
	}
	check(d.comparisonConfig(), true, limit)
	check(d.config(), false, limit)
	d.editor = *text.NewEditor("mine\n")
	d.scheduleDiff()
	check(d.comparisonConfig(), true, "")
	check(d.config(), false, "")

	const other = "write failed"
	d.problem = other
	d.editor = *text.NewEditor(strings.Repeat("x\n", fileDiffMaxLines+1))
	d.scheduleDiff()
	d.worker = new(sftpclient.Worker) // Retry must stop before reading the server.
	d.refreshComparison()
	d.worker = nil
	if !d.comparison.oversized || d.problem != other {
		t.Fatal("oversized retry replaced an unrelated document error")
	}
	d.notices.dismissTitle(d.name)
	check(d.comparisonConfig(), true, other)
	d.editor = *text.NewEditor("mine\n")
	d.scheduleDiff()
	check(d.config(), false, other)
}
