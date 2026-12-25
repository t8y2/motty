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
