package commandsafety

import (
	"motty/internal/ai/risk"
	"strings"
	"testing"
)

func TestMkfsVariantsRequirePhrase(t *testing.T) {
	for _, command := range []string{"mkfs.ext4 /dev/sdb1", "mkfs.xfs /dev/sdb1", "mkfs.vfat /dev/sdb1"} {
		t.Run(command, func(t *testing.T) {
			got := Classify(command, 2).Findings
			if len(got) != 1 || got[0].Rule != "device" || got[0].Required == "" {
				t.Fatalf("expected device confirmation phrase, got %+v", got)
			}
		})
	}
}

func TestIncompleteAnalysisRequiresReview(t *testing.T) {
	nested := "rm -rf /"
	for range 11 {
		nested = `bash -c ` + nested
	}
	var batch strings.Builder
	for i := 0; i < 1300; i++ {
		batch.WriteString("echo ok; ")
	}
	batch.WriteString("rm -rf /")
	for _, command := range []string{
		"echo " + strings.Repeat("a", 8200) + "; rm -rf /",
		nested,
		`$run`,
		"echo 'unterminated",
		strings.Repeat("echo ok; ", 1100),
		batch.String(),
	} {
		review := CompileRules(nil).Classify(command)
		found := false
		for _, f := range review.Findings {
			if f.Rule == "unreviewable" {
				found = true
			}
		}
		if !found {
			t.Fatalf("incomplete command had no fallback: %.90q, findings=%+v", command, review.Findings)
		}
	}
	if got := CompileRules(nil).Classify("echo " + strings.Repeat("a", 8190)).Findings; len(got) == 0 || got[0].Rule != "unreviewable" {
		t.Fatal("oversized command was accepted")
	}
}

func TestCustomRulesIgnoreLineIndent(t *testing.T) {
	for _, command := range []string{" rm -rf /tmp/x", "\trm -rf /tmp/x"} {
		t.Run(command, func(t *testing.T) {
			builtin := CompileRules([]Rule{{Builtin: "rm", Pattern: `^rm\b`}}).Classify(command)
			found := false
			for _, f := range builtin.Findings {
				if f.Rule == "rm" {
					found = true
				}
			}
			if !found {
				t.Fatalf("built-in override did not match: %+v", builtin.Findings)
			}
			custom := CompileRules([]Rule{{Name: "remove", Pattern: `^rm\b`}}).Classify(command)
			if len(custom.Findings) != 2 {
				t.Fatalf("custom rule did not match: %+v", custom.Findings)
			}
		})
	}
}

func TestCompleteCommandsDoNotRequireUnreviewableConfirmation(t *testing.T) {
	for _, command := range []string{"sudo -n ls", "env FOO=1 ls", "command -v git", "echo $(date)", `bash -c "ls"`, "watch ls", "sudo ls"} {
		t.Run(command, func(t *testing.T) {
			for index, rule := range []Rules{CompileRules(nil), CompileRules([]Rule{{Name: "watch", Pattern: `^watch\b`}})} {
				if index == 0 {
					var visited []string
					if !risk.WalkCommands(command, func(name string, _ []string) { visited = append(visited, name) }) || len(visited) == 0 {
						t.Fatalf("normal command analysis cannot be incomplete: %v %v", visited, rule.Classify(command).Findings)
					}
				}
				review := rule.Classify(command)
				if command == "watch ls" && len(rule.overrides)+len(rule.custom) > 0 {
					if len(review.Findings) != 1 || review.Findings[0].Rule != "custom" {
						t.Fatal("custom rule did not match")
					}
				} else if review.Submits() {
					t.Fatalf("safe command required confirmation: %v", review.Findings)
				}
			}
		})
	}
}

func TestWalkCommandsVisitsSudo(t *testing.T) {
	visited := false
	if !risk.WalkCommands("sudo ls", func(name string, _ []string) { visited = visited || name == "sudo" }) || !visited {
		t.Fatalf("sudo analysis: visited=%v findings=%+v", visited, CompileRules(nil).Classify("sudo ls").Findings)
	}
}

func TestBuiltinReadOnlyAndDestructiveForms(t *testing.T) {
	for _, tc := range []struct {
		command, rule string
		phrase        bool
	}{
		{"dd if=x of=/dev/null", "", false},
		{"dd if=x of=/dev/sdb1", "dd", true},
		{"git grep -f patterns.txt", "", false},
		{"git -C repo clean -fd", "git-clean", false},
		{"git reset --hard", "git-reset", false},
		{"rm --version", "", false},
		{"rm -rf", "", false},
		{"rm -- -file", "rm", false},
		{"rm -rf $TARGET", "rm", false},
		{"mke2fs /dev/sdb1", "device", true},
		{"mkdosfs /dev/sdb1", "device", true},
		{"mkntfs /dev/sdb1", "device", true},
		{"mkswap /dev/sdb1", "device", true},
	} {
		t.Run(tc.command, func(t *testing.T) {
			got := Classify(tc.command, 2).Findings
			if tc.rule == "" && len(got) == 0 {
				return
			}
			if len(got) != 1 || got[0].Rule != tc.rule || (got[0].Required != "") != tc.phrase {
				t.Fatalf("unexpected findings: %+v", got)
			}
		})
	}
}
