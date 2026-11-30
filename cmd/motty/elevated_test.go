//go:build darwin || windows || linux

package main

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/workbench"
)

// The elevated copy is another program instance: it must neither take the user's
// claim nor hand its launch to the user's copy, which would open it with the
// user's rights, and two elevated launches must still meet each other.
func TestElevatedCopyKeepsItsOwnClaimApartFromTheUsersCopy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("TMPDIR", dir)
	dataDir := filepath.Join(dir, "data")

	users := make(chan []string, 1)
	primary, userClaim, err := claimLaunchAs(dataDir, false, nil, func(args []string) { users <- args })
	if err != nil || !primary {
		t.Fatalf("the user's copy: primary=%v err=%v", primary, err)
	}
	defer userClaim.Close()

	request := workbench.ElevatedTerminalArgs("cmd.exe")
	received := make(chan []string, 1)
	primary, elevatedClaim, err := claimLaunchAs(dataDir, true, request, func(args []string) { received <- args })
	if err != nil || !primary {
		t.Fatalf("the elevated copy found the user's claim: primary=%v err=%v", primary, err)
	}
	defer elevatedClaim.Close()
	select {
	case args := <-users:
		t.Fatalf("the elevated launch reached the user's copy: %q", args)
	default:
	}

	// A second elevated launch is handed to the first one.
	primary, _, err = claimLaunchAs(dataDir, true, request, func([]string) {})
	if err != nil || primary {
		t.Fatalf("a second elevated launch: primary=%v err=%v", primary, err)
	}
	select {
	case args := <-received:
		if !slices.Equal(args, request) {
			t.Fatalf("the running elevated copy was handed %q, want %q", args, request)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the running elevated copy never received the second launch")
	}
}

func TestElevatedStartIsOfferedOnlyWhereTheSystemHasAConsentPrompt(t *testing.T) {
	starter := elevatedStarter()
	if app.Supports(app.CapabilityElevatedLaunch) && !app.Elevated() {
		if starter == nil {
			t.Fatal("a system with a consent prompt offers no elevated start")
		}
		return
	}
	if starter != nil {
		t.Fatal("an elevated start is offered where it cannot be made or is not needed")
	}
}
