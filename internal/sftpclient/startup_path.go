package sftpclient

import "strings"

// StartupHomeSuffix recognizes a home-directory marker at the start of a startup
// folder (~, $HOME, ${HOME}, %USERPROFILE%, $env:USERPROFILE) and returns the
// rest of the path relative to the home directory.
func StartupHomeSuffix(directory string) (string, bool) {
	end := strings.IndexAny(directory, `/\`)
	if end < 0 {
		end = len(directory)
	}
	prefix := directory[:end]
	windowsVariable := strings.EqualFold(prefix, "%USERPROFILE%") || strings.EqualFold(prefix, "$env:USERPROFILE")
	if !windowsVariable && prefix != "~" && prefix != "$HOME" && prefix != "${HOME}" {
		return "", false
	}
	if end == len(directory) {
		return "", true
	}
	suffix := directory[end+1:]
	if windowsVariable || directory[end] == '\\' {
		suffix = strings.ReplaceAll(suffix, `\`, "/")
	}
	return suffix, true
}
