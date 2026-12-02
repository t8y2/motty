package workbench

import (
	"path/filepath"
	"testing"
)

func TestLocalTerminalLaunchArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "项目 A=1")
	for _, tc := range []struct {
		args []string
		want LocalTerminalLaunch
	}{
		{[]string{"--local-shell"}, LocalTerminalLaunch{}},
		{[]string{"--dir="}, LocalTerminalLaunch{}},
		{[]string{"--dir", dir}, LocalTerminalLaunch{Directory: dir}},
		{[]string{"--local-shell=powershell", "--dir=" + dir}, LocalTerminalLaunch{Shell: "powershell", Directory: dir}},
		{[]string{"--dir", dir, "--local-shell=PowerShell 7"}, LocalTerminalLaunch{Shell: "PowerShell 7", Directory: dir}},
		{[]string{"--reuse-window", "--dir", dir}, LocalTerminalLaunch{Directory: dir, ReuseWindow: true}},
	} {
		got, ok := ParseLocalTerminalLaunch(tc.args)
		if !ok || got != tc.want {
			t.Errorf("parse %q = %+v, %v, want %+v", tc.args, got, ok, tc.want)
		}
		if forwarded, ok := ParseLocalTerminalLaunch(got.Arguments()); !ok || forwarded != tc.want {
			t.Errorf("forwarded %q = %+v, %v, want %+v", tc.args, forwarded, ok, tc.want)
		}
	}
	for _, args := range [][]string{
		nil, {"project"}, {"ssh://host/?arg=--local-shell"}, {"--dir"}, {"--dir", "--local-shell"},
		{"--local-shell="}, {"--local-shell", "ssh://host"}, {"--local-shell", "--background"},
		{"--local-shell", "--local-shell=bash"}, {"--dir=first", "--dir", "second"},
		{"--reuse-window"}, {"--dir=.", "--reuse-window", "--reuse-window"}, {"--local-shell", "--reuse-window=true"},
	} {
		if got, ok := ParseLocalTerminalLaunch(args); ok {
			t.Errorf("unexpected local launch for %q: %+v", args, got)
		}
	}
}
