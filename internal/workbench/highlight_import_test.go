package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/highlight"
)

// importFile points a fresh state's file picker at body and imports it.
func importFile(t *testing.T, body string) *State {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.txt")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, options := newWorld(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	importFromRuleList(state)
	return state
}

// importFromRuleList opens the highlight rules' list from Settings and presses
// its Import button, as the user does.
func importFromRuleList(state *State) {
	if state.modal != modalRuleManager {
		state.Click(hitSettingsHighlightManage)
	}
	state.Click(hitRuleManagerImport)
}

// customHighlights are the user's own rules of the list, in their order.
func customHighlights(state *State) []highlightRule {
	var rules []highlightRule
	for _, rule := range state.highlighting.rules {
		if rule.Preset == "" {
			rules = append(rules, rule)
		}
	}
	return rules
}

// seedCustomHighlights adds rules of the user's until count of them are kept.
func seedCustomHighlights(state *State, count int) {
	for state.customHighlightCount() < count {
		state.addCustomHighlight(highlightRule{Pattern: fmt.Sprintf("seed-%d", state.customHighlightCount()), Color: highlight.Red})
	}
}

// Importing a file of rules appends the ones that parse, skips the rest, and
// reports the counts in a notice: the settings page does not paint state.status
// (#173).
func TestImportHighlightRules(t *testing.T) {
	state := importFile(t, "# the build log\n"+
		"ERROR | red\n"+
		"WARN | yellow | case\n"+
		"no color here\n"+
		"wrong | purple\n")
	if len(customHighlights(state)) != 2 {
		t.Fatalf("rules = %d, want the two that parse", len(customHighlights(state)))
	}
	if customHighlights(state)[0].Pattern != "ERROR" || customHighlights(state)[0].Color.Name() != "red" {
		t.Fatalf("first rule = %+v", customHighlights(state)[0])
	}
	if customHighlights(state)[1].Pattern != "WARN" || !customHighlights(state)[1].CaseSensitive {
		t.Fatalf("second rule = %+v", customHighlights(state)[1])
	}
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("notices = %d, want the import's result", len(state.fileNotices.items))
	}
	notice := state.fileNotices.items[0]
	if !strings.Contains(notice.detail, "2") || notice.kind != components.ToastWarning {
		t.Fatalf("notice = %+v, want two imported and two skipped", notice)
	}
}

// A file whose lines are all unusable says so; it must not claim the list is
// full when the user may still add a rule.
func TestImportingOnlyUnusableLinesDoesNotClaimTheCap(t *testing.T) {
	state := importFile(t, "no color here\nwrong | purple\n")
	if len(customHighlights(state)) != 0 {
		t.Fatalf("rules = %d, want none", len(customHighlights(state)))
	}
	// Nothing in the file could be read, so the warning also says how a rule is
	// written.
	if want := fmt.Sprintf(state.messages.Tools.HighlightImportAllSkippedFmt, 2); !strings.HasPrefix(state.status, want) ||
		!strings.Contains(state.status, state.messages.Tools.HighlightImportFormat) {
		t.Fatalf("status = %q, want %q and the format", state.status, want)
	}
}

// A file with nothing to read is a warning, not silence.
func TestImportingAFileWithoutRulesWarns(t *testing.T) {
	state := importFile(t, "# nothing\n\n")
	if len(customHighlights(state)) != 0 {
		t.Fatalf("rules = %d, want none", len(customHighlights(state)))
	}
	if !strings.HasPrefix(state.status, state.messages.Tools.HighlightImportNothing) || !strings.Contains(state.status, state.messages.Tools.HighlightImportFormat) {
		t.Fatalf("status = %q, want %q and the format", state.status, state.messages.Tools.HighlightImportNothing)
	}
	if notice := state.fileNotices.items[0]; notice.kind != components.ToastWarning {
		t.Fatalf("notice = %+v, want a warning", notice)
	}
}

// What the file holds beyond the room left under the cap is skipped and
// counted, and the rules already kept are not touched.
func TestImportingFillsOnlyTheRoomLeftUnderTheCap(t *testing.T) {
	_, options := newWorld(t)
	path := filepath.Join(t.TempDir(), "rules.txt")
	if err := os.WriteFile(path, []byte("FULL | red\nALSO | blue\nMORE | green\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	seedCustomHighlights(state, maxCustomHighlightRules-1)
	importFromRuleList(state)
	custom := customHighlights(state)
	if got := len(custom); got != maxCustomHighlightRules {
		t.Fatalf("rules = %d, want the cap of %d", got, maxCustomHighlightRules)
	}
	if last := custom[len(custom)-1]; last.Pattern != "FULL" {
		t.Fatalf("the room left took %+v, want the file's first rule", last)
	}
	notice := state.fileNotices.items[0]
	if !strings.Contains(notice.detail, "1") || !strings.Contains(notice.detail, "2") {
		t.Fatalf("notice = %+v, want one imported and two skipped", notice)
	}
}

// A file a Windows editor wrote opens with a byte-order mark; the first rule
// must still match what the terminal prints.
func TestImportingAFileWithAByteOrderMarkKeepsTheFirstRuleClean(t *testing.T) {
	state := importFile(t, "\ufeffZZTOP | red\n")
	if len(customHighlights(state)) != 1 || customHighlights(state)[0].Pattern != "ZZTOP" {
		t.Fatalf("rules = %+v, want ZZTOP without the mark", customHighlights(state))
	}
}

// A file larger than the bound is refused instead of being read whole on the
// interface thread.
func TestImportingAnOversizedFileIsRefused(t *testing.T) {
	state := importFile(t, strings.Repeat("# a line\n", maxHighlightImportBytes/9+1))
	if len(customHighlights(state)) != 0 {
		t.Fatalf("rules = %d, want none", len(customHighlights(state)))
	}
	if state.status != state.messages.Tools.HighlightImportTooLarge {
		t.Fatalf("status = %q, want the file-too-large warning", state.status)
	}
}

func TestImportHighlightRulesSkipsExactDuplicatesBeforeCapacity(t *testing.T) {
	// A second rule that finds the same text the same way never colors it, the
	// first one does: another color does not make it distinct.
	state := importFile(t, "ERROR | red\nERROR | red\nERROR | blue\nERROR | red | case\nERROR | red | regex\n")
	if got := len(customHighlights(state)); got != 3 {
		t.Fatalf("rules = %d, want three distinct matches", got)
	}
	importFromRuleList(state)
	if got := len(customHighlights(state)); got != 3 {
		t.Fatalf("repeat import grew rules to %d", got)
	}
	if want := fmt.Sprintf(state.messages.Tools.HighlightImportAllSkippedFmt, 5); state.status != want {
		t.Fatalf("status = %q, want duplicate count %q", state.status, want)
	}
}

func TestImportHighlightRulesScansPastDuplicateForRemainingCapacity(t *testing.T) {
	state := importFile(t, "EXISTING | red\nNEW | blue\n")
	state.highlighting.rules = slices.DeleteFunc(state.highlighting.rules, func(rule highlightRule) bool { return rule.Pattern == "NEW" })
	seedCustomHighlights(state, maxCustomHighlightRules-1)
	importFromRuleList(state)
	if custom := customHighlights(state); custom[len(custom)-1].Pattern != "NEW" {
		got := custom[len(custom)-1].Pattern
		t.Fatalf("last available slot contains %q, want NEW", got)
	}
	importFromRuleList(state)
	if state.status == state.messages.Tools.HighlightErrorTooMany {
		t.Fatal("a full list reported capacity exhaustion for duplicate-only input")
	}
}

// A file that writes colors as #rrggbb keeps them as they were written, which is
// what makes importing another terminal's keyword scheme faithful.
func TestImportingRulesWithExplicitColorsKeepsThem(t *testing.T) {
	state := importFile(t, "ERROR | #FF5555\nWARN | #50fa7b | regex\n")
	if len(customHighlights(state)) != 2 {
		t.Fatalf("rules = %+v, want the two that parse", customHighlights(state))
	}
	if got, want := customHighlights(state)[0].Color, highlight.RGB(0xff, 0x55, 0x55); got != want {
		t.Errorf("first color = %v, want %v", got, want)
	}
	if got, want := customHighlights(state)[1].Color, highlight.RGB(0x50, 0xfa, 0x7b); got != want {
		t.Errorf("second color = %v, want %v", got, want)
	}
}
