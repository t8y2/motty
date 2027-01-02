// Package device holds the descriptor and selector rules shared by the device
// transports Motty drives: Android's adb and OpenHarmony's hdc.
package device

import (
	"net"
	"strconv"
	"strings"
	"unicode"
)

// Device is one connected device. State is the state the tool reported, such
// as "device", "offline" or "unauthorized".
type Device struct {
	Serial string
	State  string
	Model  string
}

// Label names a device without hiding the serial that a host stores.
func (device Device) Label() string {
	label := device.Serial
	if device.Model != "" {
		label += " (" + strings.ReplaceAll(device.Model, "_", " ") + ")"
	}
	if device.State != "" && device.State != "device" {
		label += " (" + device.State + ")"
	}
	return label
}

// NormalizeSelector validates a device serial or host:port selector. A
// selector is passed as one argument, never through a shell.
func NormalizeSelector(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 256 || strings.HasPrefix(value, "-") {
		return "", false
	}
	for _, char := range value {
		if unicode.IsControl(char) || unicode.IsSpace(char) {
			return "", false
		}
	}
	return value, true
}

// IsNetworkSelector reports a host:port selector, which the device tool must
// connect to before it appears in the device list.
func IsNetworkSelector(selector string) bool {
	host, port, err := net.SplitHostPort(selector)
	if err != nil || host == "" {
		return false
	}
	number, err := strconv.Atoi(port)
	return err == nil && number > 0 && number <= 65535
}

// WriteMode says how a device file stream opens its destination.
type WriteMode uint8

const (
	// WriteTruncate creates the file or replaces its contents.
	WriteTruncate WriteMode = iota
	// WriteExclusive creates the file and fails when it already exists.
	WriteExclusive
	// WriteAppend creates the file or appends to it.
	WriteAppend
)
