package rdp

import "syscall"

// platformPeerClosed are the errors a peer's reset or abort comes back as on
// this platform besides the portable ones peerClosed checks. Winsock reports
// them as WSAECONNRESET and WSAECONNABORTED ("wsarecv: An existing connection
// was forcibly closed by the remote host"), which are not syscall.ECONNRESET
// and syscall.ECONNABORTED on Windows.
var platformPeerClosed = []error{syscall.WSAECONNRESET, syscall.WSAECONNABORTED}
