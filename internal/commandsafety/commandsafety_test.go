package commandsafety

import "testing"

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
