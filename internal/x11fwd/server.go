package x11fwd

import (
	"errors"
	"strings"
)

// ErrNoBuiltin means ServerBuiltin was asked for but the hub has no built-in
// X server.
var ErrNoBuiltin = errors.New("no built-in X server")

// BuiltinDisplayError means external-only forwarding resolved to the built-in
// X server's own TCP listener.
type BuiltinDisplayError struct {
	Address string
}

func (err *BuiltinDisplayError) Error() string {
	return "the X server at " + err.Address + " is Motty's built-in server"
}

// ServerMode chooses which local X server forwarded sessions use.
type ServerMode uint8

const (
	// ServerAuto prefers the computer's own X server when it is reachable and
	// falls back to the built-in one when it is not.
	ServerAuto ServerMode = iota
	// ServerBuiltin always uses the built-in X server.
	ServerBuiltin
	// ServerExternal always uses the computer's own X server and fails when
	// none is reachable.
	ServerExternal
)

func (mode ServerMode) String() string {
	switch mode {
	case ServerBuiltin:
		return "builtin"
	case ServerExternal:
		return "external"
	}
	return "auto"
}

// ParseServerMode reads a stored choice; an empty or unknown value is auto.
func ParseServerMode(value string) ServerMode {
	switch strings.TrimSpace(value) {
	case "builtin":
		return ServerBuiltin
	case "external":
		return ServerExternal
	}
	return ServerAuto
}
