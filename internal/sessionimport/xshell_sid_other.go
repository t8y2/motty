//go:build !windows

package sessionimport

// CurrentWindowsUserSID returns empty strings off Windows, where the Windows
// username and SID used to save Xshell sessions have to be entered manually.
func CurrentWindowsUserSID() (username, sid string) {
	return "", ""
}
