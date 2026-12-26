package kvm

import (
	"errors"
	"fmt"
	"strings"
)

// CommandError contains only a fixed operation label and an allowlisted
// diagnostic. Neither the command payload nor remote output is safe to log.
type CommandError struct {
	Operation string
	Exit      int
	Reason    string
	cause     error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("%s (exit=%d): %s", e.Operation, e.Exit, e.Reason)
}
func (e *CommandError) Unwrap() error { return e.cause }

func commandError(op string, out []byte, err error) error {
	e := &CommandError{Operation: op, Exit: -1, Reason: "remote command failed", cause: err}
	var status interface{ ExitStatus() int }
	if errors.As(err, &status) {
		e.Exit = status.ExitStatus()
	}
	s := strings.ToLower(string(out))
	for _, msg := range []string{"permission denied", "authentication failed", "not authorized", "access denied", "permission check failed", "authentication unavailable", "authorization not available", "operation not permitted"} {
		if strings.Contains(s, msg) {
			e.cause = ErrPermission
			e.Reason = msg
			return e
		}
	}
	for _, msg := range []string{"unsupported flags", "mutually exclusive", "doesn't support option", "unknown option", "invalid option", "failed to connect socket", "connection refused", "failed to connect to the hypervisor", "failed to get domain", "domain not found", "not a persistent domain", "no such file or directory", "command not found", "not found", "failed to validate", "invalid argument", "unsupported configuration", "configuration file", "unable to open", "invalid cpu", "xml error", "already exists", "not supported"} {
		if strings.Contains(s, msg) {
			e.Reason = msg
			return e
		}
	}
	if e.Exit == 127 {
		e.Reason = "command not found"
	}
	return e
}
