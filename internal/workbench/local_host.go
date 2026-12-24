package workbench

import (
	"strings"
)

// A local host is a saved shell on this computer: an SSH-like host entry whose
// destination is a shell program (Address, empty for the settings' default),
// started in LocalDirectory when one is set, and typed LoginCommand once the
// shell is ready. Everything that needs a server refuses it, as for a local
// terminal, and its files panel browses this computer.

// validLocalHostEndpoint reports whether host names a usable local shell
// session. Other protocols have their own endpoint checks.
func validLocalHostEndpoint(host Host) bool {
	switch {
	case host.isWSL():
		return validWSLEndpoint(host)
	case host.Protocol == protocolLocal:
		return validEndpoint(protocolLocal, host.Address) &&
			validLocalHostDirectory(host.LocalDirectory) &&
			validSingleLineCommand(host.LoginCommand)
	}
	return true
}

// validLocalHostProgram reports whether address can name a local host's shell
// program: empty follows the default shell, an absolute program path names a
// shell of its own. A path absolute on another platform is accepted here: a
// synchronized record is kept and fails on connection where it cannot run,
// rather than being dropped as damaged.
func validLocalHostProgram(address string) bool {
	return address == "" || validLocalHostPath(address)
}

// validLocalHostDirectory reports whether directory is a usable startup folder:
// empty uses the shell's home folder.
func validLocalHostDirectory(directory string) bool {
	return directory == "" || validLocalHostPath(directory)
}

// validLocalHostPath reports whether path is an absolute Unix or Windows path
// without control characters, whichever platform this binary runs on.
func validLocalHostPath(path string) bool {
	if path == "" || len(path) > 2048 {
		return false
	}
	if strings.IndexFunc(path, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return false
	}
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\\`) {
		return true
	}
	return len(path) >= 3 && isASCIILetter(path[0]) && path[1] == ':' &&
		(path[2] == '\\' || path[2] == '/')
}

func isASCIILetter(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// localShellBaseName is the file name of a shell program, reading both path
// separators so a record from another platform still shows a name.
func localShellBaseName(program string) string {
	if cut := strings.LastIndexAny(program, `/\`); cut >= 0 {
		return program[cut+1:]
	}
	return program
}

func (host Host) isLocalShell() bool { return host.Protocol == protocolLocal }

// localHostStartupDirectory is where a saved local host starts: the session's
// remembered folder while it still exists, else the host's configured folder.
// localStartupDirectory drops a folder that is gone, leaving the shell's home.
func localHostStartupDirectory(host Host, sessionDirectory, shell string) string {
	if dir := localStartupDirectory(sessionDirectory, shell); dir != "" {
		return dir
	}
	return localStartupDirectory(host.LocalDirectory, shell)
}
