package sshconn

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestZshIntegrationSkipsTheThemeLineForTheFirstPrompt covers a prompt theme
// that prints its separator line while PS1 expands, the way Powerlevel10k
// does with PROMPT_ADD_NEWLINE (issue #3533). The line reaches the screen
// before the prompt text, so the erase Motty puts in front of the prompt
// clears the row the theme's line already moved to: half of the first prompt
// stays on screen and a second one appears below it. The integration skips
// that line for the prompt that replaces the first one and lets it back with
// the prompt after it.
func TestZshIntegrationSkipsTheThemeLineForTheFirstPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skipf("zsh unavailable: %v", err)
	}
	// A theme that keeps its separator line in an array of its own and prints
	// it while PS1 expands.
	theme := `
setopt prompt_subst
typeset -ga _p9k_t=('left' 'right' '' $'\n')
typeset -gi _p9k_empty_line_idx=4
_p9k_theme_expand() {
    [[ -n $_p9k_t[_p9k_empty_line_idx] ]] && print -rn -- THEME-LINE
    return 0
}
functions -M _p9k_theme_expand
`
	script := theme + zshIntegration(directoryReportFunction(true)) + "\n" + firstPromptEraseZsh + `
precmd() { PS1='${$((_p9k_theme_expand()))+}PROMPT> ' }
precmd
__motty_report
print -n -- '<<FIRST>>'
print -P -- "$PS1"
print -n -- '<<SECOND>>'
precmd
__motty_report
print -n -- '<<SECOND>>'
print -P -- "$PS1"
print
`
	out, err := exec.Command(zsh, "-f", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("zsh failed: %v\n%s", err, out)
	}
	text := string(out)
	first, second, ok := strings.Cut(text, "<<SECOND>>")
	if !ok {
		t.Fatalf("zsh printed %q", text)
	}
	first = strings.TrimPrefix(first, "<<FIRST>>")
	if strings.Contains(first, "THEME-LINE") {
		t.Errorf("the theme's line reached the prompt that replaces the first one: %q", first)
	}
	if !strings.Contains(second, "THEME-LINE") {
		t.Errorf("the theme's line did not come back with the next prompt: %q", second)
	}
}

// TestBashIntegrationReportsPromptsWithoutZshThemeHelpers guards issue #3552:
// the prompt-theme helpers use Zsh-only parameter syntax (${+name}), which
// Bash rejects with "bad substitution". Bash runs __motty_report on every
// prompt, so a helper left in the Bash path printed that error beside the
// prompt. The first-prompt erase must still be applied and then removed.
func TestBashIntegrationReportsPromptsWithoutZshThemeHelpers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	runtimeDir := t.TempDir()
	script := "_motty_runtime=" + shellQuote(runtimeDir) + "\n" +
		bashHooks(directoryReportFunction(false), false) + "\n" + firstPromptEraseBash + `
__motty_report
printf '<<FIRST>>%s<<MID>>' "$PS1"
__motty_report
printf '<<SECOND>>%s\n' "$PS1"
`
	assertPromptRun(t, bash, script)
}

// TestPtyDirectoryIntegrationReportsPromptsWithoutZshThemeHelpers covers the
// same leak in the shared pty-only hook, which is written to be parsed by both
// Bash and Zsh and decides the shell at run time.
func TestPtyDirectoryIntegrationReportsPromptsWithoutZshThemeHelpers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	line := PtyDirectoryIntegration("issue3552", "")
	if line == "" {
		t.Fatal("PtyDirectoryIntegration returned an empty line")
	}
	script := line + `__motty_oscdir
printf '<<FIRST>>%s<<MID>>' "$PS1"
__motty_oscdir
printf '<<SECOND>>%s\n' "$PS1"
`
	assertPromptRun(t, bash, script)
}

// TestPtyDirectoryIntegrationSkipsTheThemeLineForTheFirstPrompt keeps the
// issue #3533 fix on the shared pty hook too: its Zsh branch defines the
// separator helpers, while the Bash branch defines no-ops for them.
// TestDirectoryHooksReportWhenPromptCommandIsReadonly guards issue #3636: a
// site audit hook can make PROMPT_COMMAND readonly. The pty-only directory
// hook and the manual su child hook both used to assign PROMPT_COMMAND
// unconditionally, so the assignment failed inside the hidden injection
// window and the file panel never followed. They must report from PS1's
// command substitution then, exactly as the uploaded Bash integration does.
func TestDirectoryHooksReportWhenPromptCommandIsReadonly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	cases := []struct {
		name string
		line string
		want string
	}{
		{"pty", PtyDirectoryIntegration("issue3636", ""), "\x1b]777;motty-cwd;issue3636;pty;file://host/\a"},
		{"subshell", SubshellDirectoryIntegration("issue3636"), "\x1b]777;motty-cwd;issue3636;su;file://host/\a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.line == "" {
				t.Fatal("empty directory integration line")
			}
			if len(tc.line) >= 4096 || strings.Count(tc.line, "\n") != 1 {
				t.Fatalf("expected one canonical input line, got %d bytes", len(tc.line))
			}
			script := "PROMPT_COMMAND='audit_hook'; readonly PROMPT_COMMAND\nPS1='user@host:~$ '\n" + tc.line + `
eval "printf '%s' \"$PS1\""
printf '<<NEXT>>'
cd /tmp
eval "printf '%s' \"$PS1\""
`
			var stderr strings.Builder
			cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
			cmd.Dir = "/"
			cmd.Env = append(cmd.Environ(), "HOSTNAME=host")
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("bash failed: %v\nstdout: %q\nstderr: %s", err, out, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("bash wrote to stderr: %q", stderr.String())
			}
			text := string(out)
			first, second, ok := strings.Cut(text, "<<NEXT>>")
			if !ok || !strings.Contains(first, tc.want) || !strings.Contains(first, "user@host:~$ ") {
				t.Fatalf("first prompt did not report through PS1: %q", text)
			}
			if !strings.Contains(first, "\x1b]7777;motty-ready;issue3636\x07\r\x1b[2K") {
				t.Fatalf("hook did not clear the replaced prompt's row: %q", first)
			}
			wantDir := strings.Replace(tc.want, "file://host/", "file://host/tmp", 1)
			if !strings.Contains(second, wantDir) || !strings.Contains(second, "user@host:~$ ") {
				t.Fatalf("second prompt did not report /tmp through PS1: %q", second)
			}
		})
	}
}

func TestPtyDirectoryIntegrationSkipsTheThemeLineForTheFirstPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skipf("zsh unavailable: %v", err)
	}
	theme := `
setopt prompt_subst
typeset -ga _p9k_t=('left' 'right' '' $'\n')
typeset -gi _p9k_empty_line_idx=4
_p9k_theme_expand() {
    [[ -n $_p9k_t[_p9k_empty_line_idx] ]] && print -rn -- THEME-LINE
    return 0
}
functions -M _p9k_theme_expand
`
	line := PtyDirectoryIntegration("issue3533", "")
	if line == "" {
		t.Fatal("PtyDirectoryIntegration returned an empty line")
	}
	script := theme + line + `
precmd() { PS1='${$((_p9k_theme_expand()))+}PROMPT> ' }
precmd
__motty_oscdir
print -n -- '<<FIRST>>'
print -P -- "$PS1"
precmd
__motty_oscdir
print -n -- '<<SECOND>>'
print -P -- "$PS1"
print
`
	out, err := exec.Command(zsh, "-f", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("zsh failed: %v\n%s", err, out)
	}
	text := string(out)
	_, rest, ok := strings.Cut(text, "<<FIRST>>")
	if !ok {
		t.Fatalf("zsh printed %q", text)
	}
	first, second, ok := strings.Cut(rest, "<<SECOND>>")
	if !ok {
		t.Fatalf("zsh printed %q", text)
	}
	if strings.Contains(first, "THEME-LINE") {
		t.Errorf("the theme's line reached the prompt that replaces the first one: %q", first)
	}
	if !strings.Contains(second, "THEME-LINE") {
		t.Errorf("the theme's line did not come back with the next prompt: %q", second)
	}
}

// TestPtyDirectoryIntegrationHoldsZshPromptSPForTheFirstPrompt guards issue
// #4555: nested subshells (such as `sudo -i` into root zsh with a multi-line
// theme) use the pty directory hook. Without the one-prompt PROMPT_SP hold
// from issue #960, zsh prints PROMPT_EOL_MARK and wraps a row of spaces before
// redrawing the prompt, leaving the first prompt duplicated above it.
func TestPtyDirectoryIntegrationHoldsZshPromptSPForTheFirstPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skipf("zsh unavailable: %v", err)
	}
	for _, tc := range []struct {
		name               string
		line               string
		initialSP          string
		wantAfter          string
		reinject           bool
		reinjectAfterFirst bool
	}{
		{name: "pty-on", line: PtyDirectoryIntegration("issue4555", ""), initialSP: "setopt prompt_sp", wantAfter: "on"},
		{name: "subshell-on", line: SubshellDirectoryIntegration("issue4555"), initialSP: "setopt prompt_sp", wantAfter: "on"},
		{name: "subshell-off", line: SubshellDirectoryIntegration("issue4555"), initialSP: "unsetopt prompt_sp", wantAfter: "off"},
		{name: "subshell-reinject-preserves-on", line: SubshellDirectoryIntegration("issue4555"), initialSP: "setopt prompt_sp", wantAfter: "on", reinject: true},
		{name: "subshell-reinject-after-first-preserves-on", line: SubshellDirectoryIntegration("issue4555"), initialSP: "setopt prompt_sp", wantAfter: "on", reinjectAfterFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.line == "" {
				t.Fatal("integration returned an empty line")
			}
			secondInject := ""
			if tc.reinject {
				secondInject = tc.line
			}
			midInject := ""
			if tc.reinjectAfterFirst {
				midInject = tc.line + "__motty_oscdir\n"
			}
			script := tc.initialSP + "\n" + tc.line + secondInject + `
[[ -o prompt_sp ]] && print 'AFTER_INJECT=on' || print 'AFTER_INJECT=off'
__motty_oscdir
[[ -o prompt_sp ]] && print 'DURING_FIRST=on' || print 'DURING_FIRST=off'
` + midInject + `__motty_oscdir
[[ -o prompt_sp ]] && print 'AFTER_SECOND=on' || print 'AFTER_SECOND=off'
`
			var stderr strings.Builder
			cmd := exec.Command(zsh, "-f", "-c", script)
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("zsh failed: %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("zsh wrote to stderr: %q", stderr.String())
			}
			text := string(out)
			if !strings.Contains(text, "AFTER_INJECT=off") {
				t.Errorf("PROMPT_SP was not turned off right after injection: %q", text)
			}
			if !strings.Contains(text, "DURING_FIRST=off") {
				t.Errorf("PROMPT_SP turned back on too early (during replacement prompt): %q", text)
			}
			if want := "AFTER_SECOND=" + tc.wantAfter; !strings.Contains(text, want) {
				t.Errorf("want %q after second prompt, got %q", want, text)
			}
		})
	}
}

func TestPtyDirectoryIntegrationCanonicalLineBudget(t *testing.T) {
	token := strings.Repeat("a", 26)
	dir350 := "/" + strings.Repeat("d", 349)
	line := PtyDirectoryIntegration(token, dir350)
	if line == "" {
		t.Fatal("PtyDirectoryIntegration dropped a 350-byte startup directory")
	}
	// Linux's canonical input buffer holds up to 4096 bytes including the
	// trailing newline delimiter.
	if len(line) > 4096 || strings.Count(line, "\n") != 1 {
		t.Fatalf("assembled line = %d bytes (limit <= 4096), newlines = %d", len(line), strings.Count(line, "\n"))
	}
	if !strings.Contains(line, "cd -- "+shellQuote(dir350)) {
		t.Fatalf("assembled line omitted startup directory cd command")
	}
	if !strings.Contains(line, "motty-ready;"+token) {
		t.Fatalf("assembled line omitted ready marker")
	}
	// Non-canonical line editors (such as Zsh ZLE) accept lines longer than
	// MAX_CANON; long startup directories must keep both the cd and hook rather
	// than being discarded.
	dir700 := "/" + strings.Repeat("d", 699)
	longLine := PtyDirectoryIntegration(token, dir700)
	if longLine == "" {
		t.Fatal("PtyDirectoryIntegration discarded a 700-byte startup directory")
	}
	if !strings.Contains(longLine, "cd -- "+shellQuote(dir700)) {
		t.Fatalf("long assembled line omitted startup directory cd command")
	}
	if !strings.Contains(longLine, "motty-ready;"+token) {
		t.Fatalf("long assembled line omitted ready marker")
	}
}

func TestPtyDirectoryIntegrationKeepsSetAFromExportingHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	line := PtyDirectoryIntegration("issue4686", "")
	script := "set -a\n" + line + `__motty_oscdir
__motty_oscdir
case $- in *a*) echo "ALLEXPORT=on" ;; *) echo "ALLEXPORT=off" ;; esac
for v in PROMPT_COMMAND PS1 _motty_first_prompt_erase _motty_a _motty_hist_on; do
    if declare -p "$v" 2>/dev/null | grep -q 'declare -x'; then
        echo "EXPORTED=$v"
    fi
done
`
	var stderr strings.Builder
	cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("bash failed: %v\nstdout: %q\nstderr: %s", err, out, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("bash wrote to stderr: %q", stderr.String())
	}
	text := string(out)
	if !strings.Contains(text, "ALLEXPORT=on") {
		t.Fatalf("set -a was not restored: %q", text)
	}
	if strings.Contains(text, "EXPORTED=") {
		t.Fatalf("pty hook exported variables under set -a: %q", text)
	}
}

func TestPtyDirectoryIntegrationZshErrExitKeepsShellAlive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skipf("zsh unavailable: %v", err)
	}
	for _, tc := range []struct {
		name string
		line string
	}{
		{name: "pty", line: PtyDirectoryIntegration("issue4555", "")},
		{name: "subshell", line: SubshellDirectoryIntegration("issue4555")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Run with ERR_EXIT enabled and no Powerlevel10k state; both
			// __motty_th (first prompt) and __motty_tr (second prompt) must
			// return 0 so the shell stays alive.
			script := "setopt ERR_EXIT\n" + tc.line + `
__motty_oscdir
__motty_oscdir
print 'STILL_ALIVE=1'
`
			var stderr strings.Builder
			cmd := exec.Command(zsh, "-f", "-c", script)
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("zsh with ERR_EXIT exited: %v\nstdout: %q\nstderr: %s", err, out, stderr.String())
			}
			if !strings.Contains(string(out), "STILL_ALIVE=1") {
				t.Fatalf("shell did not reach end of script: %q", out)
			}
		})
	}
}

// assertPromptRun runs script in bash and checks that two prompts are reported
// without a shell error, that the first prompt carries the replacement erase,
// and that the second one no longer does.
func assertPromptRun(t *testing.T, bash, script string) {
	t.Helper()
	var stderr strings.Builder
	cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("bash failed: %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("bash wrote to stderr: %q", stderr.String())
	}
	text := string(out)
	_, first, ok := strings.Cut(text, "<<FIRST>>")
	if !ok {
		t.Fatalf("bash printed %q", text)
	}
	first, second, ok := strings.Cut(first, "<<MID>>")
	if !ok {
		t.Fatalf("bash printed %q", text)
	}
	if !strings.Contains(first, "motty-first-prompt") {
		t.Errorf("the first prompt did not carry the replacement erase: %q", first)
	}
	_, second, ok = strings.Cut(second, "<<SECOND>>")
	if !ok {
		t.Fatalf("bash printed %q", text)
	}
	if strings.Contains(second, "motty-first-prompt") {
		t.Errorf("the replacement erase stayed on the second prompt: %q", second)
	}
}

func TestSubshellDirectoryIntegration(t *testing.T) {
	for _, invalid := range []string{"", "a;b", "one\nmore"} {
		if SubshellDirectoryIntegration(invalid) != "" {
			t.Fatal("accepted invalid session token")
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	for _, name := range []string{"bash", "zsh"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skip(err)
			}
			line := SubshellDirectoryIntegration("issue1961")
			if len(line) >= 4096 || strings.Count(line, "\n") != 1 {
				t.Fatalf("expected one canonical input line, got %d bytes", len(line))
			}
			cmd := exec.Command(shell, "-f", "-c", line+"__motty_oscdir\n")
			cmd.Dir = "/"
			cmd.Env = append(cmd.Environ(), "HOSTNAME=host")
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "\x1b]777;motty-cwd;issue1961;su;file://host/\a") || strings.Contains(string(out), "\x1b]7;") {
				t.Fatalf("directory report: %v %q", err, out)
			}
		})
	}
}

func TestWSLIntegrationChangesToTranslatedDriveDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	root := t.TempDir()
	mount := filepath.Join(root, "custom mount", "project")
	if err := os.MkdirAll(mount, 0o755); err != nil {
		t.Fatal(err)
	}
	// Stand in for wslpath, which runs inside the same distribution as the shell.
	stub := `#!/bin/sh
[ "$1" = -u ] && [ "$2" = 'C:\some project' ] || exit 1
printf '%s\n' ` + shellQuote(mount) + "\n"
	if err := os.WriteFile(filepath.Join(root, "wslpath"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	script := wslReportFunction + `
__motty_wsl_cd 'C:\some project' || exit 2
printf '%s\n' "$PWD"
if __motty_wsl_cd 'D:\unavailable'; then exit 3; fi
printf '%s\n' "$PWD"
`
	command := exec.Command(bash, "-c", script)
	command.Dir = root
	command.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("change directory: %v\n%s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 2 || lines[0] != lines[1] {
		t.Fatalf("working directories changed after failed translation: %q", output)
	}
	got, err := os.Stat(lines[0])
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(mount)
	if err != nil || !os.SameFile(got, want) {
		t.Fatalf("working directory = %q, want %q", lines[0], mount)
	}
}
