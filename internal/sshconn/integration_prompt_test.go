package sshconn

import (
	"os/exec"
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
	script := theme + zshIntegration(directoryReportFunction) + "\n" + firstPromptEraseZsh + `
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
