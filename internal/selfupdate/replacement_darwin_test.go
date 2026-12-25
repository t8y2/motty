package selfupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMacReplacementRequiresNewerTrustedApp(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Motty.app")
	exe := filepath.Join(root, "Contents", "MacOS", "motty")
	install := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, nil, 0755); err != nil {
			t.Fatal(err)
		}
	}
	install()
	original := run
	t.Cleanup(func() { run = original })
	team := "TEAM1234"
	accepted := true
	fields := map[string]string{"CFBundleIdentifier": "dev.motty.app", "CFBundleExecutable": "motty", "CFBundleShortVersionString": "1.0.1"}
	run = func(_ context.Context, _ []string, name string, args ...string) (string, error) {
		switch name {
		case "/usr/bin/codesign":
			if args[0] == "--verify" {
				return "", nil
			}
			return "Authority=Developer ID Application: Motty\nTeamIdentifier=" + team + "\n", nil
		case "/usr/sbin/spctl":
			if accepted {
				return "", nil
			}
			return "", errors.New("rejected")
		case "/usr/bin/plutil":
			return fields[args[1]] + "\n", nil
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return "", nil
	}
	ctx := context.Background()
	u := &Updater{install: Install{Root: root, Exe: exe, Kind: KindMacApp}}
	watch, err := u.WatchMacReplacement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if watch.Changed() {
		t.Fatal("same executable")
	}
	if err := os.Rename(root, root+".old"); err != nil {
		t.Fatal(err)
	}
	if watch.Changed() {
		t.Fatal("missing executable during swap")
	}
	install()
	if !watch.Changed() {
		t.Fatal("missed new executable")
	}
	check := func(ok bool) {
		t.Helper()
		got, verified, err := watch.VerifiedExecutable(ctx, "dev.motty.app", "1.0.0")
		info, statErr := os.Lstat(exe)
		if statErr != nil {
			t.Fatal(statErr)
		}
		if ok && (err != nil || got != exe || !os.SameFile(info, verified)) || !ok && (err == nil || got != "" || verified != nil) {
			t.Fatalf("want accepted=%t, got %q %v", ok, got, err)
		}
	}
	check(true)
	team = "OTHER"
	check(false)
	team = "TEAM1234"
	accepted = false
	check(false)
	accepted = true
	for key, value := range fields {
		fields[key] = "1.0.0"
		check(false)
		fields[key] = value
	}
	check(true)
}
