package localshell

import (
	"slices"
	"strings"
	"testing"
)

func TestParseUserArgsSplitsLikeACommandLine(t *testing.T) {
	for _, test := range []struct {
		line string
		want []string
	}{
		{"", nil},
		{"   \t ", nil},
		{"-NoProfile -NonInteractive", []string{"-NoProfile", "-NonInteractive"}},
		{`-WorkingDirectory "C:\Program Files\x" -NoLogo`, []string{"-WorkingDirectory", `C:\Program Files\x`, "-NoLogo"}},
		{`-File 'my script.ps1'`, []string{"-File", "my script.ps1"}},
		{`--rcfile=~/"my rc"`, []string{"--rcfile=~/my rc"}},
		{`a "" b`, []string{"a", "", "b"}},
		{`"it's"`, []string{"it's"}},
	} {
		got, err := ParseUserArgs(test.line)
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("ParseUserArgs(%q) = %q, %v; want %q", test.line, got, err, test.want)
		}
	}
}

func TestParseUserArgsRefusesWhatItCannotSplit(t *testing.T) {
	for _, line := range []string{`-File "open`, "a\nb", "a\x00b", "a\x1bb", strings.Repeat("a", MaxUserArgsLength+1)} {
		if got, err := ParseUserArgs(line); err == nil {
			t.Errorf("ParseUserArgs(%q) = %q, want an error", line, got)
		}
	}
}

// Motty's PowerShell prompt report is itself a command, so it may only be added
// when the user's arguments leave PowerShell with nothing else to run.
func TestPowerShellStaysInteractiveOnlyForSessionSwitches(t *testing.T) {
	for _, test := range []struct {
		args []string
		want bool
	}{
		{nil, true},
		{[]string{"-NoProfile", "-NonInteractive"}, true},
		{[]string{"-nop", "-NoLogo", "-NoExit"}, true},
		{[]string{"-ExecutionPolicy", "Bypass", "-NoProfile"}, true},
		{[]string{"-WorkingDirectory", "C:/x y"}, true},
		{[]string{"-Command", "echo hi"}, false},
		{[]string{"-c", "echo hi"}, false},
		{[]string{"/command", "echo"}, false},
		{[]string{"-File", "a.ps1"}, false},
		{[]string{"-f", "a.ps1"}, false},
		{[]string{"-EncodedCommand", "AAA"}, false},
		{[]string{"-ec", "AAA"}, false},
		{[]string{"-NoProfile", "-"}, false},
		{[]string{"-NoProfile", "script.ps1"}, false},
	} {
		if got := powerShellStaysInteractive(test.args); got != test.want {
			t.Errorf("powerShellStaysInteractive(%q) = %v, want %v", test.args, got, test.want)
		}
	}
}
