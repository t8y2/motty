package workbench

import "testing"

func TestSafetySettingsRuleLifecycle(t *testing.T) {
	options := testOptions(t)
	s := newTestState(t, options)
	s.activeSection = sectionSettings
	s.clickSettings(safetyRuleExpand)
	match := func(command string) bool { return s.commandSafetyMatcher.Classify(command).Submits() }
	if !match("rm notes.txt") {
		t.Fatal("builtin not enabled by default")
	}
	s.clickSettings(safetyRuleToggle.At(1))
	if match("rm notes.txt") || !match("git clean -fd") {
		t.Fatal("toggle affected the wrong rule")
	}
	s.clickSettings(safetyRuleToggle.At(1))
	s.clickSettings(safetyRuleEdit.At(1))
	typeInto(s, safetyRuleField.At(2), `^cleanup\b`)
	s.clickSettings(safetyRuleSave)
	if match("rm notes.txt") || !match("cleanup old") {
		t.Fatal("override did not replace original")
	}
	s.clickSettings(safetyRuleRestore.At(1))
	if !match("rm notes.txt") || match("cleanup old") {
		t.Fatal("restore did not recover original")
	}
	s.clickSettings(safetyRuleAdd)
	typeInto(s, safetyRuleField.At(1), "Deployment")
	typeInto(s, safetyRuleField.At(2), "[")
	typeInto(s, safetyRuleField.At(3), "Review deployment")
	s.clickSettings(safetyRuleSave)
	if s.commandSafetyEdit.err == "" || len(s.safetyRuleRows()) != 6 {
		t.Fatal("invalid regex was accepted")
	}
	s.commandSafetyEdit.fields[1].SetText("")
	typeInto(s, safetyRuleField.At(2), `^deploy\b`)
	s.clickSettings(safetyRuleSave)
	if !match("deploy test") {
		t.Fatal("custom rule not active")
	}
	s.clickSettings(safetyRuleToggle.At(7))
	if match("deploy test") {
		t.Fatal("disabled custom rule matched")
	}
	s = newTestState(t, options)
	s.activeSection = sectionSettings
	s.clickSettings(safetyRuleExpand)
	if len(s.safetyRuleRows()) != 7 || match("deploy test") {
		t.Fatal("disabled rule did not survive reload")
	}
	s.clickSettings(safetyRuleEdit.At(7))
	s.commandSafetyEdit.fields[1].SetText("")
	typeInto(s, safetyRuleField.At(2), `^publish\b`)
	s.clickSettings(safetyRuleSave)
	s.clickSettings(safetyRuleToggle.At(7))
	if !match("publish test") || match("deploy test") {
		t.Fatal("custom edit or reenable failed")
	}
	s.clickSettings(safetyRuleDelete.At(7))
	if match("publish test") || len(s.safetyRuleRows()) != 6 {
		t.Fatal("delete failed")
	}
}
