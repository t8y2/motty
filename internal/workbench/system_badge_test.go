package workbench

import (
	"testing"

	"motty/internal/sshconn"
)

func TestDetectedSystemsHaveSelectablePersistentBadges(t *testing.T) {
	for system := sshconn.SystemLinux; system.String() != ""; system++ {
		if hostSystemDisplayName(system) == "" {
			t.Errorf("%s missing from the host icon picker", system)
		}
		icon := hostIconOf(system)
		if saved, ok := parseHostIcon(icon.String()); !ok || saved != icon {
			t.Errorf("%s badge lost after saving the host", system)
		}
		for _, dark := range []bool{false, true} {
			if _, ok := systemBadgeIcon(system, dark); !ok {
				t.Errorf("%s has no badge for dark=%t", system, dark)
			}
		}
	}
}
