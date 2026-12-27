package trigger

import (
	"encoding/json"
	"testing"
)

func TestActionCompatibilityAndParameterExpansion(t *testing.T) {
	r := compiled(t, "ready")
	if r.Kind() != SendText {
		t.Fatal("old rules no longer send text")
	}
	r.Action = "future-action"
	if err := r.Compile(); err == nil {
		t.Fatal("unknown action was accepted")
	}
	r.Action, r.Enter = RunCommand, true
	if err := r.Compile(); err != nil {
		t.Fatal(err)
	}
	m := Match{Rule: r}
	value, err := m.Expand("echo first\necho next")
	if err != nil || string(value) != "echo first\necho next" {
		t.Fatalf("local command = %q, %v", value, err)
	}
	r.Action = PostNotification
	value, err = m.Expand("first\nnext")
	if err != nil || string(value) != "first\nnext" {
		t.Fatalf("notification = %q, %v", value, err)
	}
}

func TestStopProcessingAppliesToRepeatedPartialEvaluations(t *testing.T) {
	before, stop, after := compiled(t, "ready"), compiled(t, "skip"), compiled(t, "ready")
	before.ID, stop.ID, after.ID = "before", "stop", "after"
	stop.Action = StopProcessing
	for _, r := range []*Rule{before, stop, after} {
		r.Instant = true
	}
	stop.Once, stop.DelayMS = true, 1000 // Stop remains an immediate evaluation gate.
	var w Watcher
	for _, line := range []string{"ready skip", "ready skip more"} {
		w.Observe(line, 1, false, 0, []*Rule{before, stop, after}, all)
	}
	var ids []string
	w.Drain(0, func(m Match) { ids = append(ids, m.Rule.ID) })
	if len(ids) != 1 || ids[0] != "before" {
		t.Fatalf("stop order = %q", ids)
	}
	w.Observe("ready skip", 2, true, 0, []*Rule{after, before, stop}, all)
	ids = nil
	w.Drain(0, func(m Match) { ids = append(ids, m.Rule.ID) })
	if len(ids) != 2 || ids[0] != "after" || ids[1] != "before" {
		t.Fatalf("new order = %q", ids)
	}
}

func TestStopProcessingGatesPartialLinesWithoutInstant(t *testing.T) {
	before, stop, after := compiled(t, "ready"), compiled(t, "skip"), compiled(t, "ready")
	before.ID, stop.ID, after.ID = "before", "stop", "after"
	stop.Action = StopProcessing
	before.Instant, after.Instant = true, true
	var w Watcher
	w.Observe("ready skip", 1, false, 0, []*Rule{before, stop, after}, all)
	var ids []string
	w.Drain(0, func(m Match) { ids = append(ids, m.Rule.ID) })
	if len(ids) != 1 || ids[0] != "before" {
		t.Fatalf("stop order = %q", ids)
	}
}

func TestAllActionsRoundTripITermClasses(t *testing.T) {
	for _, action := range Actions() {
		t.Run(string(action), func(t *testing.T) {
			r := compiled(t, "ready")
			r.Action, r.Enter = action, false
			value := "message"
			switch action {
			case HighlightText, HighlightLine:
				value = "{#fff,#c00}"
			case MakeHyperlink:
				value = "https://example.org/\\1"
			case ReportDirectory:
				value = "/tmp"
			}
			if !action.NeedsParameter() {
				value = ""
			}
			data, err := json.Marshal(ExportRule(r, value))
			if err != nil {
				t.Fatal(err)
			}
			entries, skipped, err := ParseFile(data)
			if err != nil || skipped != 0 || len(entries) != 1 || entries[0].Rule.Kind() != action || entries[0].Text != value {
				t.Fatalf("round trip = %v, %d, %v", entries, skipped, err)
			}
			wantEnabled := action != RunCommand && action != SendText && action != InjectData
			if entries[0].Rule.Enabled != wantEnabled {
				t.Fatalf("unexpected enabled state for imported %s", action)
			}
			if ActionFromITerm(action.ITermClass()) != action {
				t.Fatal("iTerm class mapping is not reversible")
			}
		})
	}
}

func TestColorParametersAndHyperlinkValidation(t *testing.T) {
	for _, action := range []Action{HighlightText, HighlightLine} {
		colors, err := ParseColors(action, "#c00")
		if err != nil {
			t.Fatal(err)
		}
		if action == HighlightText && (colors.Foreground == nil || colors.Background != nil) {
			t.Fatal("text shortcut did not set foreground")
		}
		if action == HighlightLine && (colors.Background == nil || colors.Foreground != nil) {
			t.Fatal("line shortcut did not set background")
		}
	}
	colors, err := ParseColors(HighlightText, "{#fff,#cc0000}")
	if err != nil || colors.ITermParameter() != "{ffffff,cc0000}" {
		t.Fatalf("color pair = %v, %v", colors, err)
	}
	for _, invalid := range []string{"", "{}", "{red,blue,green}", "#zzzzzz"} {
		if _, err := ParseColors(HighlightText, invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	for _, invalid := range []string{"relative/path", "https://example.org/\n"} {
		if ValidHyperlink(invalid) {
			t.Errorf("accepted URL %q", invalid)
		}
	}
}
