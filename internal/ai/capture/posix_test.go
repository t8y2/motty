package capture

import (
	"strings"
	"testing"

	"motty/internal/shellkind"
)

func TestWrapIsolatesFatalPOSIXOptionsInSubshell(t *testing.T) {
	cases := []string{
		"set -e",
		"set -e\nDEV=/home/q/dev\nAPP=/home/q/app\npython3 -m unittest",
		"set -eu",
		"set -xe",
		"set -euo pipefail",
		"set -eo pipefail",
		"set -u",
		"set -o errexit",
		"set -oerrexit",
		"set -o nounset",
		"set -onounset",
		"set -oe",
		"set -ou",
		"set -o -e",
		"set -opipefail -e",
		"set -xo errexit",
		"set +o -e",
		"set -o pipefail -e",
		"set -o pipefail -o errexit",
		"set -o pipefail -u",
		"set +e -e",
		"set +o errexit -o errexit",
		"set -e; echo ok; set +e",
		"echo ok; set -e; false",
		"cd /tmp && set -e && false",
		"cd /tmp || set -e",
		"echo ok & set -e",
		"if true; then set -e; false; fi",
		"if false; then :; else set -e; false; fi",
		"if false; then :; elif true; then set -e; false; fi",
		"for x in 1; do set -e; false; done",
		"while true; do set -e; false; done",
		"{ set -e; false; }",
		"case x in x) set -e;; esac",
		"case x in (x) set -e;; esac",
		"case x in a) echo 1;; b) set -e;; esac",
		"FOO=1 set -e",
		"builtin set -e",
		"builtin -- set -e",
		"command set -e",
		"command -p set -e",
		"command -- set -e",
		"time set -e",
		"time -p set -e",
		"! set -e",
		">/dev/null set -e",
		"2>&1 set -e",
		`\set -e`,
		`"set" -e`,
		`'set' "-e"`,
		`set "-o" "errexit"`,
		"set \\\n-e",
		"cat <<EOF\nhello\nEOF\nset -e",
		"cat <<< \"hi\"\nset -e",
		"VAR=\"x\" # \"\nset -e",
		"(echo ok) && set -e",
		"echo $((1<<2)) && set -e",
		"echo a#b; set -e",
		"set -e>/dev/null",
		"set -e -- arg1",
		"set -o 2>/dev/null errexit",
		"set -o\nset -e",
		"foo() { set -e; false; }\nfoo",
		"function foo { set -e; false; }\nfoo",
		"function foo() { set -e; false; }\nfoo",
		"echo \"foo$(echo bar)\" && set -e",
		"cat <<EOF; set -e\nhello\nEOF",
		"if (( 1 << 2 )); then set -e; fi",
		"set -e\nx=$(case a in a) echo ok;; esac)\nfalse",
		"x=$(case a in a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case \"$v\" in a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case 'a' in a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case \\a in a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case `echo a` in a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case $(echo a) in a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case ${v} in a) echo ok;; esac)\nset -e\nfalse",
		"in=a\nx=$(case $in in (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case \"a\"in in (a) echo ok;; esac)\nset -e\nfalse",
		"v=a\nx=$(case \"${v}\"in in (a) echo ok;; esac)\nset -e\nfalse",
		"v=a\nx=$(case 'a'in in (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case \\ain in (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case a\"b\" in (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case a in (a) echo ok; \"a\"esac;; esac)\nset -e\nfalse",
		"x=$(case a in (a) echo ok; $esac;; esac)\nset -e\nfalse",
		"x=$(echo ok; $case)\nset -e\nfalse",
		"x=$(case a#b in (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case a \\\nin (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case a\\\nb in (a) echo ok;; esac)\nset -e\nfalse",
		"x=$(case a in (esac) echo ok;; esac)\nset -e\nfalse",
		"x=$(if true; then case \"$v\" in a) echo ok;; esac; fi)\nset -e\nfalse",
		"x=$(case $v in a[) echo \"]\";; esac)\nset -e\nfalse",
		"x=$(case $v in [\\)]) echo ok;; esac)\nset -e\nfalse",
		"x=$(case $v in [a-z]) echo \"]\";; esac)\nset -e\nfalse",
		"x=\"$(case a in a) echo ok;; esac)\"\nset -e\nfalse",
		"x=$(case a in (a|b) echo ok;; *) echo other;; esac)\nset -e\nfalse",
		"x=$(case a in a) case b in b) echo ok;; esac;; esac)\nset -e\nfalse",
		"x=$(case a in a) echo ok; esac)\nset -e\nfalse",
		"x=$(echo ok; case a in a) (echo hi);; esac)\nset -e\nfalse",
		"x=$(case a in \"a)\") echo ok;; esac)\nset -e\nfalse",
		"x=$(case a in esac)\nset -e\nfalse",
		"x=$(echo \"case a in a)\")\nset -e\nfalse",
		"x=$(# case a in a)\necho ok)\nset -e\nfalse",
		"x=$(echo case a in a)\nset -e\nfalse",
		"set -e\necho \"unterminated",
	}
	for _, cmd := range cases {
		t.Run(strings.ReplaceAll(cmd, "\n", "\\n"), func(t *testing.T) {
			if !UsesSubshell(shellkind.POSIX, cmd) {
				t.Fatalf("UsesSubshell(POSIX, %q) = false; want true", cmd)
			}
			if !UsesSubshell(shellkind.Unknown, cmd) {
				t.Fatalf("UsesSubshell(Unknown, %q) = false; want true", cmd)
			}
			got := string(Wrap(cmd, "n1"))
			if !strings.HasPrefix(got, "( ") {
				t.Fatalf("Wrap(%q) = %q; want leading \"( \"", cmd, got)
			}
			if !strings.Contains(got, "\n); printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n") {
				t.Fatalf("Wrap(%q) = %q; want subshell marker trailer", cmd, got)
			}
		})
	}
}

func TestWrapKeepsSafeCommandsInBraceGroup(t *testing.T) {
	cases := []string{
		"",
		"echo hi",
		"cd /tmp && export FOO=1",
		"echo set -e",
		`echo "set -e"`,
		"echo 'set -e'",
		`grep -n "set -e" script.sh`,
		`sed -i 's/set -e/set +e/' deploy.sh`,
		"# set -e",
		"echo ok # set -e",
		"cat <<EOF\nset -e\nfalse\nEOF",
		"cat <<'EOF'\n#!/usr/bin/env bash\nset -euo pipefail\nEOF",
		"cat <<-EOF\n\tset -e\n\tEOF",
		"cat <<EOF1 <<EOF2\nalpha\nEOF1\nset -e\nEOF2",
		"bash -c 'set -e; false'",
		"sh -eu -c 'false'",
		`python3 -c "print('set -e')"`,
		"( set -e; false )",
		"( set -e\nfalse\n)",
		`echo "$(set -e; false)"`,
		"echo \"`set -e; false`\"",
		"command -v set -e",
		"command -V set -e",
		"command -pv set -e",
		"set",
		"set -o",
		"set -o pipefail",
		"set -o vi",
		"set -x",
		"set +e",
		"set +u",
		"set +eu",
		"set +oe",
		"set +o errexit",
		"set +o nounset",
		"set +o errexit -o pipefail",
		"set -- -e",
		"set -- -o errexit",
		"set - -e",
		`case x in "set -e") echo hi;; esac`,
		"case x in a) (set -e);; esac",
		"case x in esac",
		"echo ok && (set -e; false)",
		"env set -e",
		"foo() { echo hi; }",
		`echo "a$(echo b)"`,
		"cat <<'EOF' > /tmp/s.sh\nset -e\nEOF\nbash /tmp/s.sh",
		"printf '%s\\n' 'set -e' > /tmp/s.sh",
		"echo \"unterminated",
	}
	for _, cmd := range cases {
		t.Run(strings.ReplaceAll(cmd, "\n", "\\n"), func(t *testing.T) {
			if UsesSubshell(shellkind.POSIX, cmd) {
				t.Fatalf("UsesSubshell(POSIX, %q) = true; want false", cmd)
			}
			got := string(Wrap(cmd, "n1"))
			if !strings.HasPrefix(got, "{ ") {
				t.Fatalf("Wrap(%q) = %q; want leading \"{ \"", cmd, got)
			}
			if !strings.Contains(got, "\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n") {
				t.Fatalf("Wrap(%q) = %q; want brace-group marker trailer", cmd, got)
			}
		})
	}
}

func TestUsesSubshellSkipsNonPOSIXShells(t *testing.T) {
	for _, kind := range []shellkind.Kind{shellkind.PowerShell, shellkind.Console, shellkind.Cmd, shellkind.Fish, shellkind.Nushell} {
		if UsesSubshell(kind, "set -e\nfalse") {
			t.Errorf("UsesSubshell(%v) = true; want false", kind)
		}
	}
}

func TestSubshellWrapperDisplayAndChunking(t *testing.T) {
	const command = "set -e\necho hi"
	sent := Wrap(command, testNonce)
	lines := splitEcho(sent)
	var zsh strings.Builder
	for i, line := range lines {
		if i == 0 {
			zsh.WriteString("(\b")
		} else {
			zsh.WriteString("\r\x1b[0m\x1b[Jsubsh> \x1b[K\x1b[?2004h")
			if i == len(lines)-1 {
				zsh.WriteString(")\b")
			}
		}
		zsh.Write(line)
		zsh.WriteString("\x1b[?2004l\r\r\n")
	}
	stream := []byte(zsh.String() + "hi\r\n\r\n" + marker(1) + "\r\nPROMPT% ")
	for _, size := range []int{1, 2, 5, 13, len(stream)} {
		tp := NewTap(testNonce, 1000)
		tp.SetEcho(sent)
		tp.SetDisplay(command)
		var shown []byte
		done := false
		for pending := stream; len(pending) > 0; {
			n := min(size, len(pending))
			d, dn := tp.Feed(pending[:n])
			shown = append(shown, d...)
			done = done || dn
			pending = pending[n:]
		}
		if !done {
			t.Fatalf("size %d: capture did not finish", size)
		}
		want := "set -e\r\necho hi\r\nhi\r\nPROMPT% "
		if string(shown) != want {
			t.Fatalf("size %d: shown = %q; want %q", size, shown, want)
		}
		for _, leak := range []string{"GOPAI_", "printf", ");", "subsh>"} {
			if strings.Contains(string(shown), leak) {
				t.Fatalf("size %d: wrapper leaked %q into %q", size, leak, shown)
			}
		}
		if r := tp.Result(); r.Output != "hi" || r.ExitCode != 1 {
			t.Fatalf("size %d: result = %+v; want output hi code 1", size, r)
		}
	}
}
