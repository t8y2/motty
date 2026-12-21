package rdp

import (
	"errors"
	"fmt"
)

// Client errors
var (
	ErrNoHost                 = errors.New("host is required")
	ErrConnectionFailed       = errors.New("connection failed")
	ErrNegotiationFailed      = errors.New("protocol negotiation failed")
	ErrTLSFailed              = errors.New("TLS handshake failed")
	ErrAuthFailed             = errors.New("authentication failed")
	ErrMCSConnectFailed       = errors.New("MCS connect failed")
	ErrMCSChannelJoinFailed   = errors.New("MCS channel join failed")
	ErrSecurityExchangeFailed = errors.New("security exchange failed")
	ErrLicensingFailed        = errors.New("licensing failed")
	ErrCapabilitiesFailed     = errors.New("capabilities exchange failed")
	ErrFinalizationFailed     = errors.New("connection finalization failed")
	ErrDisconnected           = errors.New("disconnected by server")
	ErrNotConnected           = errors.New("not connected")
	ErrReconnectFailed        = errors.New("reconnect failed")
	ErrMonitorPrimaryCount    = errors.New("exactly one primary monitor required")
	ErrMonitorPrimaryPosition = errors.New("primary monitor must be at position (0,0)")
	ErrCertificateRejected    = errors.New("server certificate not accepted")
	ErrServerRedirect         = errors.New("server redirection")
	// ErrRedirectedAccountRefused is wrapped, with ErrAuthFailed, around the
	// refusal of a password Options.AskRedirectPassword gave: it was that
	// account, not the user's own, that the server refused (Motty addition).
	ErrRedirectedAccountRefused = errors.New("the server refused the account it redirected to")
	// ErrRedirectPasswordRefused is wrapped, with ErrAuthFailed, around the
	// refusal of a password a redirection sent: neither the user's own nor one
	// the user typed, so asking the user again cannot fix it (Motty addition).
	ErrRedirectPasswordRefused = errors.New("the server refused the password its redirection sent")
	// ErrInvalidAlternateShell rejects an alternate shell that cannot be sent
	// in the Client Info PDU: more than 32767 UTF-16 code units or a line break.
	ErrInvalidAlternateShell = errors.New("alternate shell must be a single line of at most 32767 characters")
	// ErrStandardSecurityOnly is the negotiation failure of a server that
	// offers only Standard RDP Security while the client refuses it. It is
	// wrapped with ErrNegotiationFailed.
	ErrStandardSecurityOnly = errors.New("the server only offers standard RDP security, which is not protected against an attacker on the path")
	// ErrClosed ends a reconnection the owner closed the client during.
	ErrClosed = errors.New("client closed")
)

// RedirectedAccountError is the refusal of a password Options.AskRedirectPassword
// gave, naming the account; it is ErrAuthFailed and ErrRedirectedAccountRefused
// (Motty addition).
type RedirectedAccountError struct {
	Domain, Username string
	Err              error
}

func (e *RedirectedAccountError) Error() string {
	return fmt.Sprintf("%v: %v: %s\\%s: %v", ErrAuthFailed, ErrRedirectedAccountRefused, e.Domain, e.Username, e.Err)
}

func (e *RedirectedAccountError) Unwrap() []error {
	return []error{ErrAuthFailed, ErrRedirectedAccountRefused, e.Err}
}
