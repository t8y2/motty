package adb

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ForwardDirection says which side of the USB/wireless link listens.
type ForwardDirection uint8

const (
	// ForwardToDevice is `adb forward`: this computer listens on a local TCP
	// port and every connection reaches a TCP port on the device.
	ForwardToDevice ForwardDirection = iota
	// ReverseToHost is `adb reverse`: the device listens on a TCP port and
	// every connection reaches a TCP port on this computer.
	ReverseToHost
)

// forwardTimeout bounds one adb forward/reverse control command.
const (
	forwardTimeout     = 10 * time.Second
	forwardOutputLimit = 64 << 10
)

// ForwardErrorKind classifies why adb refused a forward, so the UI can explain
// it in words instead of echoing adb's own message.
type ForwardErrorKind uint8

const (
	ForwardErrOther ForwardErrorKind = iota
	ForwardErrADBMissing
	ForwardErrDeviceOffline
	ForwardErrDeviceMissing
	ForwardErrUnauthorized
	ForwardErrPortInUse
	ForwardErrUnsupported
)

// ForwardError is a classified adb forward/reverse failure. Message keeps adb's
// own output for the detail line.
type ForwardError struct {
	Kind    ForwardErrorKind
	Message string
	Err     error
}

func (err *ForwardError) Error() string {
	if err.Message != "" {
		return err.Message
	}
	if err.Err != nil {
		return err.Err.Error()
	}
	return "adb forward failed"
}

func (err *ForwardError) Unwrap() error { return err.Err }

// ForwardKind reports the classified kind of err, or ForwardErrOther.
func ForwardKind(err error) ForwardErrorKind {
	var forwardErr *ForwardError
	if errors.As(err, &forwardErr) {
		return forwardErr.Kind
	}
	if errors.Is(err, ErrADBNotFound) {
		return ForwardErrADBMissing
	}
	return ForwardErrOther
}

// classifyForwardOutput maps adb's message to a ForwardErrorKind.
func classifyForwardOutput(output string) ForwardErrorKind {
	text := strings.ToLower(output)
	switch {
	case strings.Contains(text, "unauthorized"):
		return ForwardErrUnauthorized
	case strings.Contains(text, "offline"):
		return ForwardErrDeviceOffline
	case strings.Contains(text, "not found") && strings.Contains(text, "device"),
		strings.Contains(text, "no devices"), strings.Contains(text, "no emulators"):
		return ForwardErrDeviceMissing
	case strings.Contains(text, "cannot rebind existing socket"), strings.Contains(text, "address already in use"),
		strings.Contains(text, "already bound"), strings.Contains(text, "already in use"):
		return ForwardErrPortInUse
	case strings.Contains(text, "unknown command"), strings.Contains(text, "not supported"),
		strings.Contains(text, "more than one device"):
		if strings.Contains(text, "more than one") {
			return ForwardErrDeviceMissing
		}
		return ForwardErrUnsupported
	}
	return ForwardErrOther
}

func validForwardPort(port int) bool { return port > 0 && port <= 65535 }

// ForwardArgs builds the arguments after `adb -s <serial>` that create a
// forward. listen is the port that accepts connections (on this computer for
// ForwardToDevice, on the device for ReverseToHost); target is the port they
// reach on the other side.
func ForwardArgs(direction ForwardDirection, listen, target int) ([]string, error) {
	if !validForwardPort(listen) || !validForwardPort(target) {
		return nil, fmt.Errorf("adb forward: invalid port %d -> %d", listen, target)
	}
	spec := []string{"tcp:" + strconv.Itoa(listen), "tcp:" + strconv.Itoa(target)}
	if direction == ReverseToHost {
		return append([]string{"reverse", "--no-rebind"}, spec...), nil
	}
	// --no-rebind refuses a port another forward of this adb server holds,
	// instead of quietly stealing it.
	return append([]string{"forward", "--no-rebind"}, spec...), nil
}

// RemoveForwardArgs builds the arguments that remove the forward listening on
// listen.
func RemoveForwardArgs(direction ForwardDirection, listen int) ([]string, error) {
	if !validForwardPort(listen) {
		return nil, fmt.Errorf("adb forward: invalid port %d", listen)
	}
	verb := "forward"
	if direction == ReverseToHost {
		verb = "reverse"
	}
	return []string{verb, "--remove", "tcp:" + strconv.Itoa(listen)}, nil
}

// ForwardEntry is one row of `adb forward --list` / `adb reverse --list`.
type ForwardEntry struct {
	Serial string
	Listen int
	Target int
}

// ParseForwardList parses `<serial> tcp:<listen> tcp:<target>` rows (forward)
// and `<transport> tcp:<listen> tcp:<target>` rows (reverse). Rows with other
// socket kinds are ignored.
func ParseForwardList(output string) []ForwardEntry {
	var entries []ForwardEntry
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		listen, okListen := parseTCPSpec(fields[1])
		target, okTarget := parseTCPSpec(fields[2])
		if !okListen || !okTarget {
			continue
		}
		entries = append(entries, ForwardEntry{Serial: fields[0], Listen: listen, Target: target})
	}
	return entries
}

func parseTCPSpec(spec string) (int, bool) {
	value, ok := strings.CutPrefix(spec, "tcp:")
	if !ok {
		return 0, false
	}
	port, err := strconv.Atoi(value)
	return port, err == nil && validForwardPort(port)
}

func (client Client) runForwardCommand(ctx context.Context, executable, serial string, args []string) (string, error) {
	selector, ok := NormalizeSelector(serial)
	if !ok {
		return "", &ForwardError{Kind: ForwardErrDeviceMissing, Err: ErrInvalidSelector}
	}
	if executable == "" {
		var err error
		if executable, err = client.Executable(); err != nil {
			return "", &ForwardError{Kind: ForwardErrADBMissing, Err: err}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, append([]string{"-s", selector}, args...)...)
	configureCommand(cmd)
	cmd.WaitDelay = 2 * time.Second
	out := &limitedBuffer{limit: forwardOutputLimit + 1}
	cmd.Stdout, cmd.Stderr = out, out
	runErr := cmd.Run()
	output := strings.TrimSpace(out.String())
	if runErr != nil {
		if ctx.Err() != nil {
			return output, ctx.Err()
		}
		var execErr *exec.Error
		if errors.As(runErr, &execErr) {
			return output, &ForwardError{Kind: ForwardErrADBMissing, Err: runErr}
		}
		message := output
		if message == "" {
			message = runErr.Error()
		}
		return output, &ForwardError{Kind: classifyForwardOutput(message), Message: message, Err: runErr}
	}
	if out.buf.Len() > forwardOutputLimit {
		return "", errors.New("adb forward: output exceeds limit")
	}
	// Some adb versions print an error and still exit 0.
	if strings.HasPrefix(strings.ToLower(output), "error:") || strings.HasPrefix(strings.ToLower(output), "adb: error") {
		return output, &ForwardError{Kind: classifyForwardOutput(output), Message: output}
	}
	return output, nil
}

// Forward creates one adb forward or reverse on the device named by serial.
func (client Client) Forward(ctx context.Context, executable, serial string, direction ForwardDirection, listen, target int) error {
	args, err := ForwardArgs(direction, listen, target)
	if err != nil {
		return err
	}
	_, err = client.runForwardCommand(ctx, executable, serial, args)
	return err
}

// RemoveForward removes the forward or reverse listening on listen. A forward
// that is already gone (the device disconnected, say) is not an error.
func (client Client) RemoveForward(ctx context.Context, executable, serial string, direction ForwardDirection, listen int) error {
	args, err := RemoveForwardArgs(direction, listen)
	if err != nil {
		return err
	}
	output, err := client.runForwardCommand(ctx, executable, serial, args)
	if err != nil && strings.Contains(strings.ToLower(output), "not found") && !strings.Contains(strings.ToLower(output), "device") {
		return nil
	}
	return err
}

// ListForwards lists the forwards (or reverses) adb holds for serial.
func (client Client) ListForwards(ctx context.Context, executable, serial string, direction ForwardDirection) ([]ForwardEntry, error) {
	verb := "forward"
	if direction == ReverseToHost {
		verb = "reverse"
	}
	output, err := client.runForwardCommand(ctx, executable, serial, []string{verb, "--list"})
	if err != nil {
		return nil, err
	}
	entries := ParseForwardList(output)
	if direction == ForwardToDevice {
		// `adb forward --list` lists every device's forwards.
		kept := entries[:0]
		for _, entry := range entries {
			if entry.Serial == strings.TrimSpace(serial) {
				kept = append(kept, entry)
			}
		}
		entries = kept
	}
	return entries, nil
}
