//go:build windows

package sessionimport

import (
	"os/user"
	"strings"
)

// CurrentWindowsUserSID returns the current Windows account name (without its
// domain prefix, matching Xshell and .NET's Environment.UserName) and SID
// string so the Xshell unlock form can prefill them on Windows.
func CurrentWindowsUserSID() (username, sid string) {
	current, err := user.Current()
	if err != nil {
		return "", ""
	}
	name := current.Username
	if idx := strings.LastIndexByte(name, '\\'); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSpace(name), strings.TrimSpace(current.Uid)
}
