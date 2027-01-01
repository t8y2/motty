package adb

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"unicode"
)

var (
	ErrInvalidPairingCode = errors.New("invalid ADB pairing code")
	ErrPairFailed         = errors.New("adb could not pair the wireless device")
	ErrPairTimedOut       = errors.New("adb pairing timed out")
)

const (
	mdnsPairingServiceType = "_adb-tls-pairing._tcp"
	mdnsConnectServiceType = "_adb-tls-connect._tcp"
)

// MDNSService is one row of `adb mdns services` output.
type MDNSService struct {
	Name        string
	ServiceType string
	Address     string
	IsPairing   bool
	IsConnect   bool
}

// ParseMDNSServices parses `adb mdns services` output into discovered wireless
// ADB services, distinguishing pairing services (`_adb-tls-pairing._tcp.`) from
// ready-to-connect services (`_adb-tls-connect._tcp.`).
func ParseMDNSServices(output string) []MDNSService {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	services := make([]MDNSService, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "* daemon") || strings.HasPrefix(trimmed, "List of ") || strings.HasPrefix(trimmed, "adb:") {
			continue
		}
		name, serviceType, address, ok := splitMDNSLine(trimmed)
		if !ok || !IsNetworkSelector(address) {
			continue
		}
		normalizedType := strings.TrimSuffix(serviceType, ".")
		isPairing := normalizedType == mdnsPairingServiceType
		isConnect := normalizedType == mdnsConnectServiceType
		if !isPairing && !isConnect {
			continue
		}
		key := normalizedType + "\x00" + address
		if seen[key] {
			continue
		}
		seen[key] = true
		services = append(services, MDNSService{
			Name:        name,
			ServiceType: serviceType,
			Address:     address,
			IsPairing:   isPairing,
			IsConnect:   isConnect,
		})
	}
	return services
}

func splitMDNSLine(line string) (name, serviceType, address string, ok bool) {
	if strings.Contains(line, "\t") {
		parts := strings.Split(line, "\t")
		filtered := make([]string, 0, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part != "" {
				filtered = append(filtered, part)
			}
		}
		if len(filtered) >= 3 {
			return filtered[0], filtered[1], filtered[2], true
		}
	}
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return "", "", "", false
	}
	return fields[0], fields[1], fields[2], true
}

// MDNSServices lists wireless ADB services discovered over mDNS by the local
// adb server.
func (client Client) MDNSServices(ctx context.Context) ([]MDNSService, error) {
	executable, err := client.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "mdns", "services")
	configureCommand(command)
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("run adb mdns services: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return ParseMDNSServices(string(output)), nil
}

// NormalizePairingCode validates a 6-digit wireless debugging pairing code,
// stripping surrounding or embedded whitespace and hyphens.
func NormalizePairingCode(code string) (string, bool) {
	var builder strings.Builder
	builder.Grow(6)
	for _, r := range code {
		if unicode.IsSpace(r) || r == '-' {
			continue
		}
		if r < '0' || r > '9' || builder.Len() == 6 {
			return "", false
		}
		builder.WriteRune(r)
	}
	normalized := builder.String()
	if len(normalized) != 6 {
		return "", false
	}
	return normalized, true
}

// Pair pairs the local adb server with a wireless debugging device at address
// (`host:port`) using its 6-digit pairing code.
func (client Client) Pair(ctx context.Context, address, code string) error {
	normalizedAddress, ok := NormalizeSelector(address)
	if !ok || !IsNetworkSelector(normalizedAddress) {
		return ErrInvalidSelector
	}
	normalizedCode, ok := NormalizePairingCode(code)
	if !ok {
		return ErrInvalidPairingCode
	}
	executable, err := client.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout*2)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "pair", normalizedAddress)
	command.Stdin = strings.NewReader(normalizedCode + "\n")
	configureCommand(command)
	output, err := command.CombinedOutput()
	result := strings.ReplaceAll(string(output), "Enter pairing code: ", "")
	trimmed := strings.TrimSpace(strings.ReplaceAll(result, normalizedCode, "[redacted]"))
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrPairTimedOut, ctxErr)
		}
		return ctxErr
	}
	if err != nil {
		if trimmed == "" {
			return fmt.Errorf("%w: %v", ErrPairFailed, err)
		}
		return fmt.Errorf("%w: %s", ErrPairFailed, trimmed)
	}
	// adb pair has exited successfully; only its success line says the device
	// accepted the code. Some versions exit 0 after printing "Failed: ...".
	for line := range strings.SplitSeq(trimmed, "\n") {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "successfully paired to ") {
			return nil
		}
	}
	if trimmed == "" {
		return fmt.Errorf("%w: adb printed no pairing result", ErrPairFailed)
	}
	return fmt.Errorf("%w: %s", ErrPairFailed, trimmed)
}
