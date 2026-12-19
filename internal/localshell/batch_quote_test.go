package localshell

import "testing"

func TestBatchCommandLineQuotesForCmd(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interpreter string
		script      string
		programArgs []string
		userArgs    []string
		want        string
	}{
		{
			name:        "plain script and switches",
			interpreter: `C:\Windows\System32\cmd.exe`,
			script:      `C:\msys64\msys2_shell.cmd`,
			userArgs:    []string{"-defterm", "-here", "-ucrt64", "-shell", "zsh"},
			want:        `C:\Windows\System32\cmd.exe /d /v:off /s /c "C:\msys64\msys2_shell.cmd ^"-defterm^" ^"-here^" ^"-ucrt64^" ^"-shell^" ^"zsh^""`,
		},
		{
			name:        "path and argument with spaces",
			interpreter: `"C:\Program Files\cmd.exe"`,
			script:      `C:\Program Files\Git\bin\bash.cmd`,
			programArgs: []string{"--login"},
			userArgs:    []string{"two words"},
			want:        `"C:\Program Files\cmd.exe" /d /v:off /s /c "C:\Program^ Files\Git\bin\bash.cmd ^"--login^" ^"two^ words^""`,
		},
		{
			name:        "cmd syntax in arguments",
			interpreter: "cmd.exe",
			script:      `C:\tools\run.cmd`,
			userArgs:    []string{`a&b`, `(x)`, `100%`, `say "hi"`, "one\ttwo"},
			want:        `cmd.exe /d /v:off /s /c "C:\tools\run.cmd ^"a^&b^" ^"^(x^)^" ^"100^%^" ^"say^ \^"hi\^"^" ^"one^	two^""`,
		},
		{
			name:        "trailing backslashes and backslashes before a quote",
			interpreter: "cmd.exe",
			script:      `C:\tools\run.cmd`,
			userArgs:    []string{`C:\dir\`, `say \"hi\"`},
			want:        `cmd.exe /d /v:off /s /c "C:\tools\run.cmd ^"C:\dir\\^" ^"say^ \\\^"hi\\\^"^""`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := batchCommandLine(tc.interpreter, tc.script, tc.programArgs, tc.userArgs); got != tc.want {
				t.Fatalf("batchCommandLine =\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}
