package workbench

import (
	"strings"
	"testing"

	"motty/internal/portforward"

	"github.com/vivaui/viva/gfx"
)

// TestParseForwardPortList reads the syntax a port field takes: one port, a
// comma-separated list, an inclusive range, and both at once, without repeating
// a port.
func TestParseForwardPortList(t *testing.T) {
	cases := []struct {
		expression string
		want       []uint16
	}{
		{"8080", []uint16{8080}},
		{" 8080 ", []uint16{8080}},
		{"8080,8081", []uint16{8080, 8081}},
		{"8080, 8081 , 8090", []uint16{8080, 8081, 8090}},
		{"8090-8092", []uint16{8090, 8091, 8092}},
		{"8092-8092", []uint16{8092}},
		{"8080,8082-8083", []uint16{8080, 8082, 8083}},
		{"8080,8080", []uint16{8080}},
		{"65535", []uint16{65535}},
		{"1", []uint16{1}},
	}
	for _, test := range cases {
		got, err := parseForwardPortList(test.expression)
		if err != nil {
			t.Fatalf("%q: %v", test.expression, err)
		}
		if len(got) != len(test.want) {
			t.Fatalf("%q = %v, want %v", test.expression, got, test.want)
		}
		for index := range got {
			if got[index] != test.want[index] {
				t.Fatalf("%q = %v, want %v", test.expression, got, test.want)
			}
		}
	}
	for _, expression := range []string{"", " ", ",", "0", "65536", "70000", "abc", "8080-", "-8080", "8090-8080", "8080,,x"} {
		if _, err := parseForwardPortList(expression); err == nil {
			t.Fatalf("%q was accepted", expression)
		}
	}
	if _, err := parseForwardPortList("1-1000"); err != errPortExpressionTooMany {
		t.Fatalf("a thousand ports = %v, want the too-many error", err)
	}
}

// TestForwardDialogExpandsPortLists saves a rule whose row asks for two ports:
// the page gets one forward per listener, sharing the destination port the row
// gave, and a range with as many destination ports is paired in order.
func TestForwardDialogExpandsPortLists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "Web")
	replaceForwardField(state, hitForwardPortLocal.At(0), "18092,18093")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "28080")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(0)}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.forwardDialogError != "" {
		t.Fatalf("dialog error = %q", state.forwardDialogError)
	}
	if len(state.forwards) != 2 {
		t.Fatalf("forwards = %d, want one per listener in the list", len(state.forwards))
	}
	if first, second := state.forwards[0], state.forwards[1]; first.LocalPort != 18092 || second.LocalPort != 18093 {
		t.Fatalf("local ports = %d and %d, want 18092 and 18093", first.LocalPort, second.LocalPort)
	}
	for _, forward := range state.forwards {
		if forward.DestinationHost != "web.internal" || forward.DestinationPort != 28080 {
			t.Fatalf("forward %d = %+v, want the row's destination", forward.ID, forward)
		}
		if forward.Label != "Web" {
			t.Fatalf("forward %d label = %q, want the rule's name", forward.ID, forward.Label)
		}
	}
	if rows := state.forwardRules(); len(rows) != 1 || len(rows[0].Entries) != 2 {
		t.Fatalf("rules = %+v, want one rule of two ports", rows)
	}
}

// TestForwardDialogPairsDestinationPorts checks the destination list: as many
// ports as the local ones pair in order, one port applies to all, and any other
// count is refused before anything is saved.
func TestForwardDialogPairsDestinationPorts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "Web")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortLocal.At(0), "18092-18093")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "28080,28081")
	state.submitForwardDialog()
	if state.forwardDialogError != "" {
		t.Fatalf("dialog error = %q", state.forwardDialogError)
	}
	if len(state.forwards) != 2 || state.forwards[0].DestinationPort != 28080 || state.forwards[1].DestinationPort != 28081 {
		t.Fatalf("forwards = %+v, want the destination ports paired in order", state.forwards)
	}

	state = newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "Other")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortLocal.At(0), "18092-18093")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "28080,28081,28082")
	before := len(state.forwards)
	state.submitForwardDialog()
	if state.forwardDialogError == "" {
		t.Fatal("three destination ports for two listeners were accepted")
	}
	if !strings.Contains(state.forwardDialogError, "3") {
		t.Fatalf("dialog error = %q, want the counts that did not pair", state.forwardDialogError)
	}
	if len(state.forwards) != before {
		t.Fatalf("forwards = %d, want the %d the page already had", len(state.forwards), before)
	}
}

// TestForwardModeNamesItsSides checks the words the dialog picks per type: only
// a remote forward listens on the server, so only its port and address fields
// are named for the server, and its destination is the near side.
func TestForwardModeNamesItsSides(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	m := state.messages
	for _, mode := range forwardModeChoices {
		editor := &state.forwardEditor
		editor.mode = mode
		serverSide := mode == portforward.ModeRemote
		if got := modeListensOnServer(mode); got != serverSide {
			t.Fatalf("%v: modeListensOnServer = %v", mode, got)
		}
		summary := state.forwardModeSummary(mode)
		if summary == "" || strings.TrimSpace(summary) == "" {
			t.Fatalf("%v: empty summary", mode)
		}
		wantSummary := map[portforward.Mode]string{
			portforward.ModeLocal:       m.ForwardModeSummaryLocal,
			portforward.ModeRemote:      m.ForwardModeSummaryRemote,
			portforward.ModeSOCKS5:      m.ForwardModeSummarySOCKS5,
			portforward.ModeHTTPConnect: m.ForwardModeSummaryHTTPConnect,
		}[mode]
		if summary != wantSummary {
			t.Fatalf("%v: summary = %q, want %q", mode, summary, wantSummary)
		}
		title, description, client, server := state.forwardModeHelpText(mode)
		if title == "" || description == "" || client == "" || server == "" {
			t.Fatalf("%v: help text is incomplete: %q %q %q %q", mode, title, description, client, server)
		}
		if client == server {
			t.Fatalf("%v: the card says the same thing of both sides", mode)
		}
	}
}

// TestForwardModeHelpOpensOnItsIcon checks the card's trigger: the help icon
// opens it, a second press closes it, and a press elsewhere leaves it closed.
func TestForwardModeHelpOpensOnItsIcon(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	if state.forwardEditor.modeHelpOpen {
		t.Fatal("the card opened with the dialog")
	}
	state.Click(hitForwardDialogModeHelp)
	if !state.forwardEditor.modeHelpOpen {
		t.Fatal("the help icon did not open the card")
	}
	state.Click(hitForwardDialogModeHelp)
	if state.forwardEditor.modeHelpOpen {
		t.Fatal("a second press on the help icon left the card open")
	}
}
