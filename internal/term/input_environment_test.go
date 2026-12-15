package term

import "testing"

func TestInputEnvironmentRequiresOwnedTokenAndValidatedFields(t *testing.T) {
	for _, test := range []struct {
		name, report string
		want         int
	}{
		{"valid", "motty-input;owner;other;C.UTF-8", 1},
		{"utf8", "motty-input;owner;utf8;", 1},
		{"unknown", "motty-input;owner;unknown;", 1},
		{"foreign", "motty-input;other;other;C.UTF-8", 0},
		{"missing-token", "motty-input;;other;C.UTF-8", 0},
		{"invalid-charset", "motty-input;owner;C;C.UTF-8", 0},
		{"unsafe-locale", "motty-input;owner;other;C.UTF-8$(id)", 0},
		{"extra-field", "motty-input;owner;other;C.UTF-8;extra", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			screen := New(80, 24, 0)
			screen.SetPromptToken("owner")
			calls := 0
			screen.SetInputEnvironment(func(environment InputEnvironment) {
				calls++
				if test.name == "valid" && (environment.Charset != "other" || environment.Locale != "C.UTF-8") {
					t.Fatalf("wrong environment: %+v", environment)
				}
			})
			for _, b := range []byte("\x1b]777;" + test.report + "\x07") {
				screen.Write([]byte{b})
			}
			if calls != test.want || screen.RowText(0) != "" {
				t.Fatalf("calls=%d want=%d; report leaked to screen %q", calls, test.want, screen.RowText(0))
			}
		})
	}
	screen := New(80, 24, 0)
	screen.SetInputEnvironment(func(InputEnvironment) { t.Fatal("unowned terminal trusted environment") })
	screen.Write([]byte("\x1b]777;motty-input;;other;C.UTF-8\x07"))
}

func TestShellSuggestionColorRequiresOwnedTokenAndValidatedValue(t *testing.T) {
	feed := func(screen *Terminal, report string) {
		t.Helper()
		for _, b := range []byte("\x1b]777;" + report + "\x07") {
			screen.Write([]byte{b})
		}
	}
	screen := New(80, 24, 0)
	screen.SetPromptToken("owner")
	feed(screen, "motty-suggestion;owner;#d3aa8d")
	if got, want := screen.ShellSuggestionColor(), RGB(0xd3, 0xaa, 0x8d); got != want {
		t.Fatalf("rgb color = %#v, want %#v", got, want)
	}
	for _, tc := range []struct {
		name, report string
		want         Color
	}{
		{"uppercase hex", "motty-suggestion;owner;#D3AA8D", RGB(0xd3, 0xaa, 0x8d)},
		{"one digit palette", "motty-suggestion;owner;8", Indexed(8)},
		{"two digit palette", "motty-suggestion;owner;42", Indexed(42)},
		{"three digit palette", "motty-suggestion;owner;240", Indexed(240)},
		{"empty clears", "motty-suggestion;owner;", 0},
		{"foreign token ignored", "motty-suggestion;foreign;#112233", RGB(0xd3, 0xaa, 0x8d)},
		{"token with no color", "motty-suggestion;owner", RGB(0xd3, 0xaa, 0x8d)},
		{"bad hex clears", "motty-suggestion;owner;#xyzxyz", 0},
		{"short hex clears", "motty-suggestion;owner;#abc", 0},
		{"out of range palette clears", "motty-suggestion;owner;256", 0},
		{"too long palette clears", "motty-suggestion;owner;0008", 0},
		{"letters clear", "motty-suggestion;owner;red", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := New(80, 24, 0)
			screen.SetPromptToken("owner")
			feed(screen, "motty-suggestion;owner;#d3aa8d")
			feed(screen, tc.report)
			if got := screen.ShellSuggestionColor(); got != tc.want {
				t.Fatalf("color = %#v, want %#v", got, tc.want)
			}
			if screen.RowText(0) != "" {
				t.Fatalf("report leaked to screen %q", screen.RowText(0))
			}
		})
	}
	// A new prompt token clears a color reported by the previous shell.
	screen = New(80, 24, 0)
	screen.SetPromptToken("owner")
	feed(screen, "motty-suggestion;owner;#d3aa8d")
	screen.SetPromptToken("other")
	if got := screen.ShellSuggestionColor(); got != 0 {
		t.Fatalf("color after token change = %#v, want 0", got)
	}
	// An unowned terminal ignores the report entirely.
	screen = New(80, 24, 0)
	screen.SetPromptToken("owner")
	feed(screen, "motty-suggestion;;#d3aa8d")
	if got := screen.ShellSuggestionColor(); got != 0 {
		t.Fatalf("unowned report set color %#v", got)
	}
}
