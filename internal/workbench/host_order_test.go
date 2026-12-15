package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func chooseDisplayOrder(t testing.TB, state *State, order string) {
	t.Helper()
	state.Click(hitHostOrder)
	messages := state.messages.HostCatalog
	label := map[string]string{"manual": messages.Manual, "name": messages.Name, "ip": messages.IP}[order]
	clickPageMenuRow(t, state, label)
}

// canvasHasMenuRow reports whether an open page menu shows a row named label.
func canvasHasMenuRow(canvas *gfx.Canvas, label string) bool {
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label {
			return true
		}
	}
	return false
}

// clickPageLabel clicks the page element that has the role and is named label,
// in the event pass of a paint, where the page reads it, and runs what the page
// deferred, as the runtime does after an event pass.
func clickPageLabel(t testing.TB, state *State, role gfx.Role, label string) {
	t.Helper()
	clickPageLabelIn(t, state, state.viewport, role, label)
}

// clickPageLabelIn is clickPageLabel in a window of the given size.
func clickPageLabelIn(t testing.TB, state *State, window gfx.Size, role gfx.Role, label string) {
	t.Helper()

	for _, size := range []gfx.Size{window, {Width: 1000, Height: 6000}} {
		if size.Width == 0 {
			size = gfx.Size{Width: 1400, Height: 900}
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		var target gfx.Hit
		for _, hit := range canvas.Hits() {
			if hit.Role == role && hit.Label == label {
				target = hit
			}
		}
		if target.ID.IsZero() {
			continue
		}
		canvas = gfx.Canvas{}
		canvas.BeginEventPass(target.ID, gfx.ClickInfo{})
		state.Paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		return
	}
	t.Fatalf("no %v named %q is painted", role, label)
}

// chooseMCPClient picks the client the assistant's export block shows, in the
// HTTP block or, with agent, the stdio one.
func chooseMCPClient(t testing.TB, state *State, agent bool, client aiMCPClient) {
	t.Helper()
	m := state.messages.AISettings
	title := m.MCPConfig
	if agent {
		title = m.AgentConfig
	}
	chooseSelectOption(t, state, title, aiMCPClientName(client))
}

// hasLabel reports whether the canvas paints a hit with the role named label.
func hasLabel(canvas *gfx.Canvas, label string, role gfx.Role) bool {
	for _, hit := range canvas.Hits() {
		if hit.Role == role && hit.Label == label {
			return true
		}
	}
	return false
}

// chooseSelectOption opens the page select named selectLabel and picks the option
// named optionLabel, as a user does.
func chooseSelectOption(t testing.TB, state *State, selectLabel, optionLabel string) {
	t.Helper()
	clickPageLabel(t, state, gfx.RoleCombobox, selectLabel)
	clickPageLabel(t, state, gfx.RoleOption, optionLabel)
}

// clickPageMenuRow chooses the row of the open page menu named label: the click
// is delivered in the event pass of a paint, where the page reads it, and what
// the page deferred runs after it, as the runtime does.
func clickPageMenuRow(t testing.TB, state *State, label string) {
	t.Helper()
	size := state.viewport
	if size.Width == 0 {
		size = gfx.Size{Width: 1400, Height: 900}
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	var row gfx.Hit
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label {
			row = hit
		}
	}
	if row.ID.IsZero() {
		t.Fatalf("no menu row %q is painted", label)
	}
	canvas = gfx.Canvas{}
	canvas.BeginEventPass(row.ID, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

func displayHostIDs(state *State) []string {
	var ids []string
	for _, row := range state.hostTreeRows {
		if row.Kind == hostTreeHost {
			ids = append(ids, state.hosts[row.HostIndex].CatalogID)
		}
	}
	return ids
}

func displayOrderState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, freshOptions(t))
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_z", Label: "zulu", Address: "192.168.1.10", Group: "Servers", Port: 22},
		{ID: 2, CatalogID: "host_b", Label: "Alpha", Address: "192.168.1.2", Group: "Servers", Port: 22},
		{ID: 3, CatalogID: "host_a", Label: "Alpha", Address: "2001:db8::10", Group: "Servers", Port: 22},
		{ID: 4, CatalogID: "host_c", Label: "alpha", Address: "2001:db8::2", Group: "Servers", Port: 22},
		{ID: 5, CatalogID: "host_d", Label: "Domain", Address: "z.example.test", Group: "Servers", Port: 22},
		{ID: 6, CatalogID: "host_e", Label: "Domain", Address: "A.example.test", Group: "Servers", Port: 22},
		{ID: 7, CatalogID: "host_f", Label: "Mapped", Address: "::ffff:192.168.1.1", Group: "Servers", Port: 22},
	}
	state.nextHostID = 8
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.hostDataChanged()
	state.save()
	return state
}
