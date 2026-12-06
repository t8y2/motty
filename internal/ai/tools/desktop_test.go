package tools

import "testing"

func TestDesktopKeysReadAsPeopleWriteThem(t *testing.T) {
	for spec, want := range map[string]string{
		"Enter":             "Enter",
		"esc":               "Escape",
		"ctrl+c":            "Ctrl+c",
		"Ctrl+Shift+Escape": "Ctrl+Shift+Escape",
		"Shift+Ctrl+Esc":    "Ctrl+Shift+Escape",
		"Cmd+Q":             "Meta+q",
		"Win+R":             "Meta+r",
		"Alt+F4":            "Alt+F4",
		"Meta":              "Meta",
		"Ctrl++":            "Ctrl++",
		"Space":             "Space",
	} {
		key, err := ParseDesktopKey(spec)
		if err != nil {
			t.Fatalf("%q: %v", spec, err)
		}
		if got := key.String(); got != want && !(want == "Space" && key.Rune == ' ') {
			t.Fatalf("%q reads as %q, want %q", spec, got, want)
		}
	}
	for _, spec := range []string{"", "Hyper+X", "F13", "Ctrl+Ctrl", "Enter\n"} {
		if _, err := ParseDesktopKey(spec); err == nil {
			t.Fatalf("%q was accepted", spec)
		}
	}
}

func TestSystemChordsAreToldFromOrdinaryKeys(t *testing.T) {
	for _, spec := range []string{"Ctrl+Alt+Delete", "Ctrl+Alt+Del", "Alt+F4", "Ctrl+Shift+Esc", "Win+L", "Win+R", "Cmd+Q", "Ctrl+Alt+F2", "Cmd+Option+Esc"} {
		key, err := ParseDesktopKey(spec)
		if err != nil {
			t.Fatal(err)
		}
		if DesktopKeyRisk(key) == "" {
			t.Fatalf("%s is not a system chord", spec)
		}
	}
	for _, spec := range []string{"Ctrl+C", "Enter", "Alt+Tab", "F4", "Meta", "Ctrl+L"} {
		key, _ := ParseDesktopKey(spec)
		if reason := DesktopKeyRisk(key); reason != "" {
			t.Fatalf("%s is taken for a system chord: %s", spec, reason)
		}
	}
}

func TestDesktopStepsAreDecodedStrictly(t *testing.T) {
	args, err := DecodeDesktopAct([]byte(`{"actions":[{"type":"click","x":1000,"y":0,"count":2,"modifiers":["ctrl"]},{"type":"drag","x":1,"y":2,"to_x":3,"to_y":4},{"type":"scroll","x":5,"y":5,"dy":-3},{"type":"type","text":"a\nb"},{"type":"wait","ms":10}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(args.Actions) != 5 || !args.Screenshot || args.SettleMS != DefaultDesktopSettleMS {
		t.Fatalf("decoded %+v", args)
	}
	if click := args.Actions[0]; click.Kind != DesktopClick || click.X != 1000 || click.Count != 2 || click.Mods != DesktopControl {
		t.Fatalf("click %+v", click)
	}
	many := `{"actions":[` + `{"type":"wait","ms":1}`
	for range MaxDesktopActions {
		many += `,{"type":"wait","ms":1}`
	}
	many += `]}`
	for _, raw := range []string{
		`{"actions":[]}`,
		many,
		`{"actions":[{"type":"click","x":10,"y":10,"text":"x"}]}`, // a field of another type
		`{"actions":[{"type":"click","x":1001,"y":10}]}`,
		`{"actions":[{"type":"click","x":10}]}`,
		`{"actions":[{"type":"scroll","x":10,"y":10}]}`,
		`{"actions":[{"type":"key","key":"Ctrl+Nope"}]}`,
		`{"actions":[{"type":"wave"}]}`,
	} {
		if _, err := DecodeDesktopAct([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := DecodeDesktopScreenshot([]byte(`{"region":{"x":900,"y":0,"width":200,"height":10}}`)); err == nil {
		t.Fatal("a region past the right edge was accepted")
	}
}

func TestDesktopToolsAreOfferedWhereThereIsAWindow(t *testing.T) {
	if !hasTool(All(), NameDesktopAct) || !hasTool(InApp(), NameDesktopScreenshot) {
		t.Fatal("the window's catalogs lack the desktop tools")
	}
	if headless := Headless(HeadlessOptions{Commands: true, WriteFiles: true, LocalFiles: true}); hasTool(headless, NameDesktopAct) || hasTool(headless, NameDesktopScreenshot) {
		t.Fatal("a server without windows offers the desktop tools")
	}
}
