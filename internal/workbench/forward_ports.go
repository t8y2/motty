package workbench

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"motty/internal/i18n"
	"motty/internal/portforward"
)

// maxForwardPortsPerRule is the most listeners one dialog row may ask for. A
// range is shorthand for the rows a person would have added one by one, so the
// limit only keeps a typo like 1-65535 from filling the page.
const maxForwardPortsPerRule = 256

// Errors a port expression reports. They are mapped to the page's wording where
// the dialog is validated, so the parser stays free of translations.
var (
	errPortExpressionEmpty   = errors.New("port expression is empty")
	errPortExpressionSyntax  = errors.New("port expression is not a port, a list of ports or a range")
	errPortExpressionRange   = errors.New("port range ends before it starts")
	errPortExpressionTooMany = errors.New("port expression asks for too many ports")
)

// forwardEntry is one listener a rule opens: what the dialog's rows describe
// once a row that asks for several ports is expanded.
type forwardEntry struct {
	LocalPort       uint16
	DestinationHost string
	DestinationPort uint16
}

func (entry forwardEntry) key() string {
	return forwardEntryKey(entry.LocalPort, entry.DestinationHost, entry.DestinationPort)
}

// parseForwardPortList reads what a port field offers: one port, ports separated
// by commas, an inclusive range, or both ("8080,8081,9000-9002"). Repeats are
// dropped, which is what a listener list wants.
func parseForwardPortList(expression string) ([]uint16, error) {
	return parseForwardPorts(expression, true)
}

// parseForwardPortSequence reads a list of destination ports. Repeats stay, in
// the order they were written: local 8080-8082 with destination 80,80,443 pairs
// the two 80s with the first two listeners rather than collapsing to two
// destinations and failing the pairing.
func parseForwardPortSequence(expression string) ([]uint16, error) {
	return parseForwardPorts(expression, false)
}

func parseForwardPorts(expression string, unique bool) ([]uint16, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return nil, errPortExpressionEmpty
	}
	ports := make([]uint16, 0, 4)
	seen := make(map[uint16]bool, 4)
	add := func(port uint16) error {
		if unique && seen[port] {
			return nil
		}
		seen[port] = true
		ports = append(ports, port)
		if len(ports) > maxForwardPortsPerRule {
			return errPortExpressionTooMany
		}
		return nil
	}
	for _, part := range strings.Split(expression, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lowText, highText, isRange := strings.Cut(part, "-")
		low, err := parseForwardPort(lowText)
		if err != nil {
			return nil, err
		}
		if !isRange {
			if err := add(low); err != nil {
				return nil, err
			}
			continue
		}
		high, err := parseForwardPort(highText)
		if err != nil {
			return nil, err
		}
		if high < low {
			return nil, errPortExpressionRange
		}
		for port := int(low); port <= int(high); port++ {
			if err := add(uint16(port)); err != nil {
				return nil, err
			}
		}
	}
	if len(ports) == 0 {
		return nil, errPortExpressionEmpty
	}
	return ports, nil
}

// parseForwardPort reads one 1-65535 port written with digits.
func parseForwardPort(text string) (uint16, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, errPortExpressionSyntax
	}
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return 0, errPortExpressionSyntax
		}
	}
	value, err := strconv.Atoi(text)
	if err != nil || value < 1 || value > 65535 {
		return 0, errPortExpressionSyntax
	}
	return uint16(value), nil
}

// entries expands the dialog's rows into the listeners the rule opens. A row's
// local ports may be a list or a range; its destination ports may be one value,
// applied to every local port, or as many values, paired in order.
func (editor *forwardEditor) entries(messages i18n.Messages) ([]forwardEntry, string) {
	entries, _, problem := editor.entriesWithRows(messages)
	return entries, problem
}

// entriesWithRows expands the rows and names, for each listener, the row that
// asked for it, so saving an edit can keep the record that row was opened from.
func (editor *forwardEditor) entriesWithRows(messages i18n.Messages) ([]forwardEntry, []int, string) {
	entries := make([]forwardEntry, 0, len(editor.ports))
	rows := make([]int, 0, len(editor.ports))
	appendEntry := func(entry forwardEntry, row int) {
		entries = append(entries, entry)
		rows = append(rows, row)
	}
	seen := make(map[uint16]bool, len(editor.ports))
	for index := range editor.ports {
		row := editor.ports[index]
		localPorts, err := parseForwardPortList(row.value(forwardPortFieldLocal))
		if err != nil {
			if errors.Is(err, errPortExpressionTooMany) {
				return nil, nil, fmt.Sprintf(messages.ErrForwardPortTooManyFmt, maxForwardPortsPerRule)
			}
			return nil, nil, messages.ErrForwardPortInvalid
		}
		for _, localPort := range localPorts {
			if seen[localPort] {
				return nil, nil, fmt.Sprintf(messages.ErrForwardPortDuplicateFmt, localPort)
			}
			seen[localPort] = true
		}
		if editor.usesClientDestination() {
			for _, localPort := range localPorts {
				appendEntry(forwardEntry{LocalPort: localPort}, index)
			}
			continue
		}
		destinationPorts, err := parseForwardPortSequence(row.value(forwardPortFieldDestinationPort))
		if err != nil {
			return nil, nil, messages.ErrForwardPortInvalid
		}
		switch len(destinationPorts) {
		case 1:
			for _, localPort := range localPorts {
				appendEntry(forwardEntry{LocalPort: localPort, DestinationHost: row.value(forwardPortFieldDestination), DestinationPort: destinationPorts[0]}, index)
			}
		case len(localPorts):
			for position, localPort := range localPorts {
				appendEntry(forwardEntry{LocalPort: localPort, DestinationHost: row.value(forwardPortFieldDestination), DestinationPort: destinationPorts[position]}, index)
			}
		default:
			return nil, nil, fmt.Sprintf(messages.ErrForwardPortPairFmt, len(localPorts), len(destinationPorts))
		}
	}
	return entries, rows, ""
}

// destinationHostValid reports whether every row that reaches a server names a
// destination host.
func (editor *forwardEditor) destinationHostValid() bool {
	if !modeUsesClientDestination(editor.mode) {
		for index := range editor.ports {
			if !portforward.ValidDestinationHost(editor.ports[index].value(forwardPortFieldDestination)) {
				return false
			}
		}
	}
	return true
}
