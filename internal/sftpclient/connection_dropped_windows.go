package sftpclient

import "syscall"

// platformConnectionDropped are the errors a reset or aborted connection comes
// back as on this platform besides the portable ones brokenFTP checks. Winsock
// reports them as WSAECONNRESET and WSAECONNABORTED, which are not
// syscall.ECONNRESET and syscall.ECONNABORTED on Windows, and whose text is
// translated into the system's language.
var platformConnectionDropped = []error{syscall.WSAECONNRESET, syscall.WSAECONNABORTED}
