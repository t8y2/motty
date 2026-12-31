package main

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestWrapContentWindowIconAppliesClassAndIconResource(t *testing.T) {
	if got := wrapContentWindowIcon(nil, nil, nil, ""); got != nil {
		t.Fatal("wrapContentWindowIcon(nil) returned non-nil wrapper")
	}

	var received app.Config
	wrapped := wrapContentWindowIcon(
		func(config app.Config, _ *gfx.Canvas) (*app.ContentWindow, error) {
			received = config
			return nil, nil
		},
		func() string { return "dev.motty.test" },
		func(icon app.WindowIcon) app.WindowIcon {
			icon.ResourcePath = `C:\tmp\blue.ico`
			return icon
		},
		"Motty",
	)

	icon := app.WindowIcon{Size: 1, RGBA: []byte{1, 2, 3, 255}}
	if _, err := wrapped(app.Config{Title: "Containers", Icon: icon}, nil); err != nil {
		t.Fatalf("wrapped open failed: %v", err)
	}
	if received.Class != "dev.motty.test" {
		t.Fatalf("Class = %q, want %q", received.Class, "dev.motty.test")
	}
	if received.TaskbarRelaunchName != "Motty" {
		t.Fatalf("grouped content window lost the application's relaunch name: %q", received.TaskbarRelaunchName)
	}
	if received.Icon.ResourcePath != `C:\tmp\blue.ico` {
		t.Fatalf("Icon.ResourcePath = %q, want %q", received.Icon.ResourcePath, `C:\tmp\blue.ico`)
	}

	// Explicit Class is preserved and empty icons are not passed to resolveIcon.
	resolved := false
	wrappedExplicit := wrapContentWindowIcon(
		func(config app.Config, _ *gfx.Canvas) (*app.ContentWindow, error) {
			received = config
			return nil, nil
		},
		func() string { return "dev.motty.default" },
		func(icon app.WindowIcon) app.WindowIcon {
			resolved = true
			return icon
		},
		"Motty",
	)
	if _, err := wrappedExplicit(app.Config{Class: "custom.class"}, nil); err != nil {
		t.Fatalf("wrappedExplicit open failed: %v", err)
	}
	if received.Class != "custom.class" {
		t.Fatalf("explicit Class = %q, want %q", received.Class, "custom.class")
	}
	if received.TaskbarRelaunchName != "" {
		t.Fatalf("a different taskbar group inherited the application's relaunch name: %q", received.TaskbarRelaunchName)
	}
	if resolved {
		t.Fatal("resolveIcon should not run for an empty WindowIcon")
	}
}
