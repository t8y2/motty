package workbench

import (
	"strings"
	"testing"
	"time"
)

// The batch dialog sets X11 forwarding and the idle keepalive only on the hosts
// whose protocol has them: a Telnet host takes the keepalive but not X11, and
// is listed as failed when X11 is checked. Unchecked fields keep each host's own
// value, and the saved hosts survive a restart.
func TestHostsBatchEditAppliesX11AndIdleKeepAlive(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	production, staging, router := state.hosts[0].ID, state.hosts[1].ID, state.hosts[2].ID
	state.hosts[1].ForwardX11 = true
	state.hosts[2].Protocol, state.hosts[2].Port = protocolTelnet, 23
	state.hosts[2].finish()

	state.openHostsPanelBatchEdit([]uint32{production, staging, router})
	canvas, _ := paintedTexts(state)
	for _, field := range []int{batchForwardX11, batchIdleKeepAlive, batchIdleInput} {
		if _, ok := hitByID(canvas, hitFormFieldCheck.At(field)); !ok {
			t.Fatalf("the batch dialog has no checkbox for field %d", field)
		}
	}
	state.Click(hitFormFieldCheck.At(batchIdleKeepAlive))
	state.Click(hitFormFieldCheck.At(batchIdleInput))
	form := &state.form
	form.batch.forwardX11 = false
	form.batch.idleKeepAlive, form.batch.idleInput = idleKeepAliveFiveMinutes, idleInputCR
	if problem := state.applyHostsPanelBatchEdit([]uint32{production, staging, router}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{production, staging, router} {
		host, _ := state.hostByID(id)
		if host.IdleKeepAlive != 5*time.Minute || host.IdleInput != idleInputCR {
			t.Fatalf("%s keepalive = %v %v", host.Label, host.IdleKeepAlive, host.IdleInput)
		}
	}
	if host, _ := state.hostByID(staging); !host.ForwardX11 {
		t.Fatal("an unchecked X11 field turned forwarding off")
	}

	state.openHostsPanelBatchEdit([]uint32{production, staging, router})
	form = &state.form
	form.selectedFields[batchForwardX11] = true
	if problem := state.applyHostsPanelBatchEdit([]uint32{production, staging, router}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{production, staging} {
		if host, _ := state.hostByID(id); !host.ForwardX11 || host.IdleKeepAlive != 5*time.Minute {
			t.Fatalf("%s X11 = %v keepalive = %v", host.Label, host.ForwardX11, host.IdleKeepAlive)
		}
	}
	if host, _ := state.hostByID(router); host.ForwardX11 {
		t.Fatal("X11 forwarding was set on a Telnet host")
	}
	if !strings.Contains(state.status, "Router") {
		t.Fatalf("the result did not list the Telnet host: %q", state.status)
	}

	restarted := newTestState(t, options)
	if host, _ := restarted.hostByID(production); !host.ForwardX11 || host.IdleKeepAlive != 5*time.Minute || host.IdleInput != idleInputCR {
		t.Fatalf("after restart X11 = %v keepalive = %v %v", host.ForwardX11, host.IdleKeepAlive, host.IdleInput)
	}
}

// A batch edit restores the idle keepalive's defaults: off clears the interval,
// and the protocol default drops a send mode the host chose for itself, a
// custom input included, so each host again sends what its protocol does.
func TestHostsBatchEditRestoresIdleKeepAliveDefaults(t *testing.T) {
	state := newTestState(t, testOptions(t))
	production, staging := state.hosts[0].ID, state.hosts[1].ID
	state.hosts[0].IdleKeepAlive, state.hosts[0].IdleInput = time.Minute, idleInputCR
	state.hosts[1].IdleKeepAlive, state.hosts[1].IdleInput, state.hosts[1].IdleInputCustom = 90*time.Second, idleInputCustom, `\x05`

	state.openHostsPanelBatchEdit([]uint32{production, staging})
	_, texts := paintedTexts(state)
	if !hasText(texts, state.messages.HostsPanel.IdleInputProtocolDefault) {
		t.Fatalf("the send mode does not offer the protocol default: %q", texts)
	}
	form := &state.form
	form.selectedFields[batchIdleKeepAlive], form.selectedFields[batchIdleInput] = true, true
	form.batch.idleKeepAlive = idleKeepAliveOff
	if problem := state.applyHostsPanelBatchEdit([]uint32{production, staging}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{production, staging} {
		host, _ := state.hostByID(id)
		if host.IdleKeepAlive != 0 || host.IdleInput != idleInputProtocolDefault || host.IdleInputCustom != "" {
			t.Fatalf("%s keepalive = %v %v %q", host.Label, host.IdleKeepAlive, host.IdleInput, host.IdleInputCustom)
		}
		if host.idleInput() != idleInputNUL {
			t.Fatalf("%s sends %v, want its protocol's NUL", host.Label, host.idleInput())
		}
	}
}

// A mosh or Eternal Terminal session has no SSH server to forward X11 through,
// so such a host is reported as not having the field, like a Telnet host,
// rather than with the host form's own transport error.
func TestHostsBatchEditReportsX11UnavailableOverMoshAndET(t *testing.T) {
	state := newTestState(t, testOptions(t))
	production, staging := state.hosts[0].ID, state.hosts[1].ID
	state.hosts[0].Terminal, state.hosts[1].Terminal = terminalMosh, terminalET
	state.openHostsPanelBatchEdit([]uint32{production, staging})
	form := &state.form
	form.selectedFields[batchForwardX11] = true
	if problem := state.applyHostsPanelBatchEdit([]uint32{production, staging}, form); problem != "" {
		t.Fatal(problem)
	}
	unavailable := state.messages.HostsPanel.UnsupportedField
	for _, id := range []uint32{production, staging} {
		host, _ := state.hostByID(id)
		if host.ForwardX11 {
			t.Fatalf("X11 forwarding was set on %s", host.Label)
		}
		if !strings.Contains(state.status, host.Label+" · "+state.messages.Tools.X11Forward+" · "+unavailable) {
			t.Fatalf("the result does not report X11 unavailable on %s: %q", host.Label, state.status)
		}
	}
}
