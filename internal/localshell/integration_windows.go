//go:build windows

package localshell

import (
	"encoding/base64"
	"encoding/binary"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
)

// Windows Terminal's OSC 9;9 carries a native path without URI escaping. Wrap
// the existing prompt, only for recognized interactive shells. Never write a
// startup command into a running terminal or modify a profile on disk.
// inheritedPrompt is the CMD prompt the shell's environment already has.
func integrateWindowsShell(config Config, program, inheritedPrompt string) Config {
	token := config.DirectoryToken
	if token == "" || len(token) > 128 || len(config.Args) != 0 || strings.IndexFunc(token, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) >= 0 {
		return config
	}
	switch strings.ToLower(filepath.Base(program)) {
	case "pwsh.exe", "powershell.exe":
		if !powerShellStaysInteractive(config.UserArgs) {
			return config // the user's arguments run something else; the report would replace it
		}
		script := strings.ReplaceAll(powerShellDirectoryIntegration, "__MOTTY_TOKEN__", token)
		if config.PrivateHistory {
			script += powerShellPrivateHistory
		} else {
			script += powerShellHistoryFilter
		}
		// No -NoLogo: the shell's own version banner is part of starting it, as
		// in Windows Terminal, and the integration runs after it.
		// The user's switches come first, so the integration is the command
		// PowerShell is left with.
		config.Args = append(slices.Clone(config.UserArgs), "-NoExit", "-EncodedCommand", encodePowerShellCommand(script))
		config.UserArgs = nil
		config.Integrated = true
	case "cmd.exe":
		prompt := inheritedPrompt
		for _, entry := range config.Env {
			if key, value, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, "PROMPT") {
				prompt = value
			}
		}
		if prompt == "" {
			prompt = "$P$G"
		}
		// Pass an environment value, never a /K command: special path/prompt
		// characters must not become executable CMD syntax.
		prefix := "$e]133;A;motty=" + token + "$e\\$e]9;9;$P$e\\"
		config.Env = append(append([]string(nil), config.Env...), "PROMPT="+prefix+prompt+"$e]133;B;motty="+token+"$e\\")
		config.Integrated = true
	}
	return config
}

func encodePowerShellCommand(script string) string {
	units := utf16.Encode([]rune(script))
	encoded := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(encoded[i*2:], unit)
	}
	return base64.StdEncoding.EncodeToString(encoded)
}

const powerShellDirectoryIntegration = `
if ($ExecutionContext.SessionState.LanguageMode -eq 'FullLanguage') {
    $global:__MottyOriginalPrompt = $function:prompt
    function global:prompt {
        $failed = -not $global:?
        # Preserve the previous failure state for custom prompts. Ignore avoids
        # adding a synthetic entry to $Error; LASTEXITCODE is never assigned.
        if ($failed) { Write-Error 'motty-prompt-status' -ErrorAction Ignore }
        $original = $global:__MottyOriginalPrompt.Invoke()
        $esc = [char]27
        $report = "$esc]133;A;motty=__MOTTY_TOKEN__$([char]7)"
        if ($pwd.Provider.Name -eq 'FileSystem') {
            $report += "$esc]9;9;$($pwd.ProviderPath)$([char]7)"
        }
        return "$report$original$esc]133;B;motty=__MOTTY_TOKEN__$([char]7)"
    }
}
`

// powerShellPrivateHistory stops the assistant terminal's PSReadLine from
// adding commands to or saving the user's history file.
const powerShellPrivateHistory = `
try {
    Set-PSReadLineOption -HistorySaveStyle SaveNothing -ErrorAction Stop
    Set-PSReadLineOption -AddToHistoryHandler { param($line) return $false } -ErrorAction Stop
} catch { }
`

// powerShellHistoryFilter keeps the assistant's wrapper line out of PSReadLine
// history while preserving an existing user history handler.
const powerShellHistoryFilter = `
try {
    $global:__MottyHistoryHandler = (Get-PSReadLineOption).AddToHistoryHandler
    Set-PSReadLineOption -AddToHistoryHandler { param($line)
        if ($line -like '*__motty_ok*') { return $false }
        if ($global:__MottyHistoryHandler) { return & $global:__MottyHistoryHandler $line }
        return $true
    } -ErrorAction Stop
} catch { }
`
