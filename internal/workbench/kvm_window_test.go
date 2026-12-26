package workbench

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/kvm"
)

func TestKVMRequestTimeouts(t *testing.T) {
	if got := kvmPowerTimeout(kvm.Shutdown); got != 20*time.Second {
		t.Fatalf("shutdown timeout = %v", got)
	}
	if got := kvmPowerTimeout(kvm.Reboot); got < time.Minute {
		t.Fatalf("reboot timeout = %v", got)
	}
}

func TestKVMHasDedicatedServerIcon(t *testing.T) {
	if iconKVM == iconDesktop {
		t.Fatal("KVM must not reuse the desktop monitor icon")
	}
	icon := lucideIcons[iconKVM]
	if icon.ViewBox != 24 || icon.Stroke != 2 || len(icon.Commands) == 0 {
		t.Fatalf("unexpected KVM icon: %+v", icon)
	}
}

func TestKVMRebootTooltip(t *testing.T) {
	state, _, _, _ := liveSession(t)
	vm := kvm.VM{ID: "11111111-2222-3333-4444-555555555555", Name: "guest-on", State: "running", Source: kvm.Libvirt, VCPU: 4, MaxMemoryKiB: 8 * 1024 * 1024}
	w := &kvmWindow{owner: state, rows: []kvm.VM{vm}}
	w.list.Select(0)
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-footer-hint-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	var canvas gfx.Canvas
	page.Paint(&canvas, gfx.Size{Width: 920, Height: 660})
	m := state.messages.KVM
	hit, ok := hitByLabelRole(&canvas, m.Reboot, gfx.RoleButton)
	if !ok {
		t.Fatalf("missing reboot button")
	}
	var hover gfx.Canvas
	hover.SetClock(func() time.Duration { return time.Second })
	hover.SetInteraction(hit.ID, gfx.ID{}, gfx.ID{}, false)
	page.Paint(&hover, gfx.Size{Width: 920, Height: 660})
	var tooltip strings.Builder
	for _, text := range hover.Texts() {
		if text.Layer != 0 {
			tooltip.WriteString(text.Value)
			tooltip.WriteByte(' ')
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(tooltip.String()), " "), strings.Join(strings.Fields(m.RebootDetail), " ")) {
		t.Fatalf("hovering reboot shows tooltip %q, want %q", tooltip.String(), m.RebootDetail)
	}
}

func TestKVMRowFieldsAndActions(t *testing.T) {
	state, _, _, _ := liveSession(t)
	w := &kvmWindow{owner: state, rows: []kvm.VM{
		{ID: "private-uuid", Name: "guest-on", State: "running", Source: kvm.Libvirt, VCPU: 4, MaxMemoryKiB: 8 * 1024 * 1024},
		{ID: "private-id", Name: "guest-off", State: "shut off", Source: kvm.Libvirt, VCPU: 2, MaxMemoryKiB: 4 * 1024 * 1024},
	}}
	w.list.Select(0)
	var canvas gfx.Canvas
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-row-fields-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	page.Paint(&canvas, gfx.Size{Width: 920, Height: 660})
	for _, label := range []string{"CPU", state.messages.KVM.MemoryLabel, "4", "8192", state.messages.KVM.Shutdown, state.messages.KVM.Reboot} {
		found := false
		for _, text := range canvas.Texts() {
			if text.Value == label {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing list content %q", label)
		}
	}
	for _, label := range []string{state.messages.KVM.Shutdown, state.messages.KVM.Reboot} {
		if _, ok := hitByLabelRole(&canvas, label, gfx.RoleButton); !ok {
			t.Fatalf("missing operation %q", label)
		}
	}
	if _, ok := hitByLabelRole(&canvas, state.messages.KVM.Details, gfx.RoleButton); ok {
		t.Fatal("details button should be removed")
	}
	for _, text := range canvas.Texts() {
		if strings.Contains(text.Value, "UUID") || text.Value == "private-uuid" || text.Value == "private-id" {
			t.Fatalf("UUID exposed in list: %q", text.Value)
		}
	}
	page.Paint(&canvas, gfx.Size{Width: 740, Height: 510})
	for _, label := range []string{state.messages.KVM.Start, state.messages.KVM.Shutdown, state.messages.KVM.Reboot} {
		if _, ok := hitByLabelRole(&canvas, label, gfx.RoleButton); !ok {
			t.Fatalf("operation %q missing at minimum window size", label)
		}
	}
}

type kvmTestConn struct {
	*fakeConn
	domain string
	writes int
}

func (c *kvmTestConn) RunCommandInput(_ context.Context, cmd string, data []byte, _ int) ([]byte, error) {
	if !strings.Contains(cmd, "virsh define --validate") {
		return nil, kvm.ErrUnsupported
	}
	c.domain = string(data)
	c.writes++
	return nil, nil
}

func TestKVMWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		useTestApplication(state, application)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		const id = "11111111-2222-3333-4444-555555555555"
		conn := &kvmTestConn{fakeConn: fake, domain: "<domain><name>test</name><uuid>" + id + "</uuid><vcpu>2</vcpu><memory>4096</memory><devices>" +
			`<interface type="bridge"><source bridge="br0"/><mac address="52:54:00:aa:bb:01"/></interface>` +
			`<disk type="file" device="disk"><target dev="vda"/></disk></devices></domain>`}
		s.conn = conn
		fake.runCommand = func(ctx context.Context, cmd string, _ int) ([]byte, error) {
			switch {
			case strings.Contains(cmd, "command -v"):
				return []byte("virsh"), nil
			case strings.Contains(cmd, "list --all"):
				return []byte(" - test shut off " + id), nil
			case strings.Contains(cmd, "dumpxml"):
				return []byte(conn.domain), nil
			}
			return nil, kvm.ErrUnsupported
		}
		if state.toolbarLabel(hitKVMToolsOpen) != state.messages.KVM.Title {
			t.Fatal("toolbar label")
		}
		state.clickRemoteToolsOpen(hitKVMToolsOpen)
		state.openKVMWindow(s)
		if len(state.kvmWindows) != 1 || len(state.remoteWindows) != 0 {
			t.Fatal("expected one independent KVM window")
		}
		w := state.kvmWindows[0]
		wait := func() {
			host.until(t, func() bool { return !w.busy })
			if w.err != nil {
				t.Fatal(w.err)
			}
		}
		wait()
		native := host.windows[len(host.windows)-1]
		var canvas gfx.Canvas
		paint := func() { native.config.Paint(&canvas, gfx.Size{Width: 920, Height: 660}) }
		paint()
		if len(w.filtered) != 1 {
			t.Fatalf("rows %v", w.rows)
		}
		if _, ok := hitByLabelRole(&canvas, state.messages.KVM.Inventory, gfx.RoleListBox); !ok {
			t.Fatal("no list")
		}
		w.list.Select(0)
		paint()
		m := state.messages.KVM
		click := func(label string) {
			t.Helper()
			hit, ok := hitByLabelRoleLast(&canvas, label, gfx.RoleButton)
			if !ok {
				t.Fatalf("missing button %s", label)
			}
			canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
			paint()
			canvas.EndEventPass()
			canvas.RunAfterPaint()
		}
		click(m.Start)
		if w.pending == nil || w.confirmVM == nil || w.confirmVM.ID != id {
			t.Fatal("start confirmation did not open for the selected guest")
		}
		paint()
		click(m.Cancel)
		if w.pending != nil || w.confirmVM != nil {
			t.Fatal("start confirmation did not close")
		}
		texts := func() []string {
			var out []string
			for _, text := range canvas.Texts() {
				out = append(out, text.Value)
			}
			return out
		}
		has := func(want string) bool {
			for _, text := range texts() {
				if text == want {
					return true
				}
			}
			return false
		}
		for _, want := range []string{m.Networks, m.Disks, "br0", "vda —"} {
			if !has(want) {
				t.Fatalf("missing list text %q in %v", want, texts())
			}
		}
		w.listResources(w.rows[0]).cpu.SetText("1")
		paint()
		click(m.Save)
		wait()
		paint()
		if conn.writes != 1 || w.rows[0].VCPU != 1 {
			t.Fatalf("inline save did not round trip: writes=%d rows=%v", conn.writes, w.rows)
		}
		w.window.RequestClose()
		paint()
		if len(state.kvmWindows) != 0 || !state.remoteToolsOffered(s) {
			t.Fatal("close affected session or leaked window")
		}
	})
}

func TestKVMFilters(t *testing.T) {
	w := kvmWindow{rows: []kvm.VM{{Name: "Server", State: "running"}, {ID: "101", State: "stopped"}}}
	w.search.SetText("server")
	w.filterRows()
	if len(w.filtered) != 1 || w.filtered[0].Name != "Server" {
		t.Fatal("name filter")
	}
	w.filter = 2
	w.filterRows()
	if len(w.filtered) != 0 {
		t.Fatal("state filter")
	}
	w.search.SetText("101")
	w.filterRows()
	if len(w.filtered) != 1 {
		t.Fatal("id filter")
	}
}

// The status banner is painted during a request and after completion, even
// when the inventory is empty. Exercise it separately from the happy path.
func TestKVMStatusPaint(t *testing.T) {
	state, _, _, _ := liveSession(t)
	w := &kvmWindow{owner: state}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-status-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	for _, tc := range []struct {
		busy, writing bool
		err           error
		notice        string
	}{
		{true, false, nil, ""}, {true, true, nil, ""}, {false, false, kvm.ErrPermission, ""},
		{false, false, &kvm.CommandError{Operation: "virsh list", Exit: 1, Reason: "connection refused"}, ""},
		{false, false, nil, state.messages.KVM.Saved}, {false, false, nil, ""},
	} {
		w.busy, w.writing, w.err, w.notice = tc.busy, tc.writing, tc.err, tc.notice
		var canvas gfx.Canvas
		page.Paint(&canvas, gfx.Size{Width: 740, Height: 510})
		if _, ok := hitByLabelRole(&canvas, state.messages.Tools.RemoteRefresh, gfx.RoleButton); !ok && !w.busy {
			t.Fatal("missing refresh control")
		}
	}
}

func TestKVMListNetworkDisk(t *testing.T) {
	state, _, _, _ := liveSession(t)
	vm := kvm.VM{ID: "11111111-2222-3333-4444-555555555555", Name: "guest", State: "running", Source: kvm.Libvirt, VCPU: 2, MaxMemoryKiB: 2048 * 1024}
	paint := func(info map[string]kvmRowInfo) []string {
		w := &kvmWindow{owner: state, rows: []kvm.VM{vm}, info: info}
		page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-list-netdisk-test", Theme: &state.theme, View: w.declare})
		defer page.Close()
		var canvas gfx.Canvas
		page.Paint(&canvas, gfx.Size{Width: 920, Height: 660})
		var out []string
		for _, text := range canvas.Texts() {
			out = append(out, text.Value)
		}
		return out
	}
	have := func(texts []string, want string) bool {
		for _, text := range texts {
			if text == want {
				return true
			}
		}
		return false
	}
	texts := paint(map[string]kvmRowInfo{kvmRowKey(vm): {
		Networks: []kvm.Network{{Source: "br0", IPs: []string{"192.168.1.20"}}},
		Disks:    []kvm.Disk{{Target: "vda", Size: 40 << 30}},
	}})
	m := state.messages.KVM
	for _, want := range []string{m.Networks, m.Disks, "br0 192.168.1.20", "vda 40 GiB"} {
		if !have(texts, want) {
			t.Fatalf("missing list text %q in %v", want, texts)
		}
	}
	for _, banned := range []string{"MAC", "enp0s3", "vnet0", "52:54"} {
		if have(texts, banned) {
			t.Fatalf("unexpected list text %q", banned)
		}
	}
	empty := paint(nil)
	if !have(empty, "—") {
		t.Fatalf("expected placeholder for empty network and disks: %v", empty)
	}
}

func TestKVMListColumnsAlignWithHeaders(t *testing.T) {
	state, _, _, _ := liveSession(t)
	vm := kvm.VM{ID: "11111111-2222-3333-4444-555555555555", Name: "guest", State: "running", Source: kvm.Libvirt, VCPU: 2, MaxMemoryKiB: 2048 * 1024}
	w := &kvmWindow{owner: state, rows: []kvm.VM{vm}, info: map[string]kvmRowInfo{kvmRowKey(vm): {
		Networks: []kvm.Network{{Source: "br0", IPs: []string{"192.168.1.20"}}},
		Disks:    []kvm.Disk{{Target: "vda", Size: 40 << 30}},
		baseline: kvm.Config{VM: vm, Settings: kvm.Settings{
			Name: vm.Name, Description: "note-text", VCPU: 2, MaxVCPU: 2, MemoryKiB: 2048 * 1024, MaxMemoryKiB: 2048 * 1024,
		}},
	}}}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-column-align-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	var canvas gfx.Canvas
	page.Paint(&canvas, gfx.Size{Width: 920, Height: 660})
	texts := canvas.Texts()
	findX := func(value string) (float32, bool) {
		for _, text := range texts {
			if text.Value == value {
				return text.Bounds.X, true
			}
		}
		return 0, false
	}
	m := state.messages.KVM
	for _, column := range []struct{ header, value string }{
		{m.Name, "guest"},
		{"CPU", "2"},
		{m.MemoryLabel, "2048"},
		{m.Networks, "br0 192.168.1.20"},
		{m.Disks, "vda 40 GiB"},
		{m.Notes, "note-text"},
	} {
		headerX, ok := findX(column.header)
		if !ok {
			t.Fatalf("missing header %q in %v", column.header, texts)
		}
		valueX, ok := findX(column.value)
		if !ok {
			t.Fatalf("missing value %q in %v", column.value, texts)
		}
		// Text fields paint their value after the input's inner padding, so
		// allow a small positive offset while still catching a shifted column.
		if diff := headerX - valueX; diff < -16 || diff > 0.5 {
			t.Fatalf("column %q header X=%v does not align with value %q X=%v", column.header, headerX, column.value, valueX)
		}
	}
}

func TestKVMColumnLayout(t *testing.T) {
	widths := kvmColumnLayout(784, kvmTableColumnWidths{})
	if widths[kvmColumnName] != 168 || widths[kvmColumnCPU] != 64 || widths[kvmColumnMemory] != 100 ||
		widths[kvmColumnNetwork] != 120 || widths[kvmColumnDisk] != 92 || widths[kvmColumnStatus] != 88 ||
		widths[kvmColumnSource] != 72 || widths[kvmColumnNote] != 80 {
		t.Fatalf("default widths %v", widths)
	}
	var huge [kvmColumnCount]float32
	for i := 1; i < kvmColumnCount; i++ {
		huge[i] = 400
	}
	narrow := kvmColumnLayout(604, kvmTableColumnWidths{chosen: true, widths: huge})
	total := float32(0)
	for _, width := range narrow {
		total += width
	}
	if narrow[kvmColumnName] < 119.99 || narrow[kvmColumnCPU] < kvmColumnMinimums[kvmColumnCPU]-0.01 || total < 603.99 || total > 604.01 {
		t.Fatalf("narrow widths %v total %v", narrow, total)
	}
	tiny := kvmColumnLayout(200, kvmTableColumnWidths{})
	total = 0
	for _, width := range tiny {
		total += width
	}
	if total > 200.01 || tiny[kvmColumnName] != 0 {
		t.Fatalf("tiny widths %v total %v", tiny, total)
	}
	chosen := kvmColumnLayout(784, kvmTableColumnWidths{chosen: true, widths: [kvmColumnCount]float32{0, 70, 90, 100, 90, 80, 60, 70}})
	if chosen[kvmColumnName] != 784-70-90-100-90-80-60-70 || chosen[kvmColumnCPU] != 70 {
		t.Fatalf("chosen widths %v", chosen)
	}
}

func TestKVMColumnDrag(t *testing.T) {
	state, _, _, _ := liveSession(t)
	w := &kvmWindow{owner: state, rows: []kvm.VM{
		{ID: "11111111-2222-3333-4444-555555555555", Name: "guest-on", State: "running", Source: kvm.Libvirt, VCPU: 4, MaxMemoryKiB: 8 * 1024 * 1024},
	}}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-column-drag-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	var canvas gfx.Canvas
	paint := func() {
		canvas = gfx.Canvas{}
		page.Paint(&canvas, gfx.Size{Width: 920, Height: 660})
	}
	separators := func() []gfx.Hit {
		var hits []gfx.Hit
		for _, hit := range canvas.Hits() {
			if hit.Label == state.messages.Tools.FilesResizeColumn && hit.Role == gfx.RoleSeparator && !hit.Block {
				hits = append(hits, hit)
			}
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].Bounds.X < hits[j].Bounds.X })
		return hits
	}
	paint()
	hits := separators()
	if len(hits) != kvmColumnCount-1 {
		t.Fatalf("expected %d separators, got %d", kvmColumnCount-1, len(hits))
	}
	// Drag the CPU|memory divider 20px to the right.
	divider := hits[kvmColumnCPU]
	at := gfx.Point{X: divider.Bounds.X + divider.Bounds.Width/2, Y: divider.Bounds.Y + divider.Bounds.Height/2}
	event := func(kind gfx.PointerEventKind, x float32, clicks int) gfx.PointerEvent {
		return gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary, X: x, Y: at.Y, Target: divider.ID, ClickCount: clicks}
	}
	if result := w.kvmColumnPointer(event(gfx.PointerDown, at.X, 1)); !result.Handled {
		t.Fatal("pointer down not handled")
	}
	w.kvmColumnPointer(event(gfx.PointerMove, at.X+20, 1))
	w.kvmColumnPointer(event(gfx.PointerUp, at.X+20, 1))
	if state.kvmColumnWidths.widths[kvmColumnCPU] != 84 || state.kvmColumnWidths.widths[kvmColumnMemory] != 80 {
		t.Fatalf("dragged widths %+v", state.kvmColumnWidths)
	}
	paint()
	// Drag the name|CPU divider 10px to the left: CPU grows, the name gives the room.
	divider = separators()[kvmColumnName]
	at = gfx.Point{X: divider.Bounds.X + divider.Bounds.Width/2, Y: divider.Bounds.Y + divider.Bounds.Height/2}
	event = func(kind gfx.PointerEventKind, x float32, clicks int) gfx.PointerEvent {
		return gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary, X: x, Y: at.Y, Target: divider.ID, ClickCount: clicks}
	}
	w.kvmColumnPointer(event(gfx.PointerDown, at.X, 1))
	w.kvmColumnPointer(event(gfx.PointerMove, at.X-10, 1))
	w.kvmColumnPointer(event(gfx.PointerUp, at.X-10, 1))
	if state.kvmColumnWidths.widths[kvmColumnCPU] != 94 {
		t.Fatalf("name drag widths %+v", state.kvmColumnWidths)
	}
	paint()
	widths := kvmColumnLayout(784, state.kvmColumnWidths)
	if widths[kvmColumnName] != 784-94-80-120-92-88-72-80 {
		t.Fatalf("layout after drags %v", widths)
	}
	// Double clicking the CPU|memory divider fits the CPU column to its content.
	before := state.kvmColumnWidths.widths[kvmColumnCPU] + state.kvmColumnWidths.widths[kvmColumnMemory]
	divider = separators()[kvmColumnCPU]
	at = gfx.Point{X: divider.Bounds.X + divider.Bounds.Width/2, Y: divider.Bounds.Y + divider.Bounds.Height/2}
	event = func(kind gfx.PointerEventKind, x float32, clicks int) gfx.PointerEvent {
		return gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary, X: x, Y: at.Y, Target: divider.ID, ClickCount: clicks}
	}
	w.kvmColumnPointer(event(gfx.PointerDown, at.X, 2))
	paint()
	cpu, memory := state.kvmColumnWidths.widths[kvmColumnCPU], state.kvmColumnWidths.widths[kvmColumnMemory]
	if cpu >= 94 || cpu < kvmColumnMinimums[kvmColumnCPU]-0.01 || cpu+memory != before {
		t.Fatalf("fitted widths cpu=%v memory=%v before=%v", cpu, memory, before)
	}
}

func TestKVMColumnScaledDrag(t *testing.T) {
	state, _, _, _ := liveSession(t)
	chosen := kvmTableColumnWidths{chosen: true, widths: [kvmColumnCount]float32{0, 144, 100, 90, 70, 68, 56, 80}}
	state.kvmColumnWidths = chosen
	w := &kvmWindow{owner: state, rows: []kvm.VM{
		{ID: "11111111-2222-3333-4444-555555555555", Name: "guest-on", State: "running", Source: kvm.Libvirt, VCPU: 4, MaxMemoryKiB: 8 * 1024 * 1024},
	}}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-column-scaled-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	var canvas gfx.Canvas
	paint := func() {
		canvas = gfx.Canvas{}
		page.Paint(&canvas, gfx.Size{Width: 780, Height: 510})
	}
	separators := func() []gfx.Hit {
		var hits []gfx.Hit
		for _, hit := range canvas.Hits() {
			if hit.Label == state.messages.Tools.FilesResizeColumn && hit.Role == gfx.RoleSeparator && !hit.Block {
				hits = append(hits, hit)
			}
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].Bounds.X < hits[j].Bounds.X })
		return hits
	}
	const available = float32(780 - 64 - (kvmColumnCount-1)*12)
	before := kvmColumnLayout(available, chosen)
	if before[kvmColumnCPU] >= chosen.widths[kvmColumnCPU] {
		t.Fatalf("expected compressed layout, got %v", before)
	}
	paint()
	divider := separators()[kvmColumnCPU]
	at := gfx.Point{X: divider.Bounds.X + divider.Bounds.Width/2, Y: divider.Bounds.Y + divider.Bounds.Height/2}
	event := func(kind gfx.PointerEventKind, x float32, clicks int) gfx.PointerEvent {
		return gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary, X: x, Y: at.Y, Target: divider.ID, ClickCount: clicks}
	}
	// A click without dragging must not rewrite the preferred widths.
	w.kvmColumnPointer(event(gfx.PointerDown, at.X, 1))
	w.kvmColumnPointer(event(gfx.PointerUp, at.X, 1))
	if state.kvmColumnWidths != chosen {
		t.Fatalf("click changed widths: %+v", state.kvmColumnWidths)
	}
	// Dragging in the compressed layout moves the visible divider in its direction.
	w.kvmColumnPointer(event(gfx.PointerDown, at.X, 1))
	w.kvmColumnPointer(event(gfx.PointerMove, at.X+10, 1))
	w.kvmColumnPointer(event(gfx.PointerUp, at.X+10, 1))
	dragged := state.kvmColumnWidths
	if dragged.widths[kvmColumnCPU] <= chosen.widths[kvmColumnCPU] || dragged.widths[kvmColumnMemory] >= chosen.widths[kvmColumnMemory] {
		t.Fatalf("compressed drag stored wrong preferred widths: %+v", dragged)
	}
	after := kvmColumnLayout(available, dragged)
	if diff := after[kvmColumnCPU] - before[kvmColumnCPU]; diff < 9.99 || diff > 10.01 {
		t.Fatalf("compressed drag moved CPU effective by %v (before %v after %v)", diff, before, after)
	}
	if diff := before[kvmColumnMemory] - after[kvmColumnMemory]; diff < 9.99 || diff > 10.01 {
		t.Fatalf("compressed drag moved memory effective by %v", diff)
	}
	widened := kvmColumnLayout(784, dragged)
	if widened[kvmColumnCPU] != dragged.widths[kvmColumnCPU] {
		t.Fatalf("widening did not restore preferred widths: %v vs %+v", widened, dragged)
	}
}

type kvmStubRunner struct {
	outputs  []string
	errs     []error
	commands []string
}

func (r *kvmStubRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	index := len(r.commands)
	r.commands = append(r.commands, command)
	output := ""
	if index < len(r.outputs) {
		output = r.outputs[index]
	}
	var err error
	if index < len(r.errs) {
		err = r.errs[index]
	}
	return []byte(output), err
}

type kvmExitError int

func (e kvmExitError) ExitStatus() int { return int(e) }
func (e kvmExitError) Error() string   { return "remote error" }

func TestKVMCollectRowsSharesBridgeNeighbors(t *testing.T) {
	rows := []kvm.VM{
		{ID: "11111111-2222-3333-4444-555555555555", State: "running", Source: kvm.Libvirt},
		{ID: "11111111-2222-3333-4444-666666666666", State: "running", Source: kvm.Libvirt},
	}
	domain := func(id, mac string) string {
		return `<domain><name>guest</name><uuid>` + id + `</uuid><vcpu>2</vcpu><memory unit='MiB'>1024</memory>
<devices><interface type='bridge'><source bridge='br0'/><mac address='` + mac + `'/></interface></devices></domain>`
	}
	const neighbors = `192.168.31.191 dev br0 lladdr 52:54:00:65:45:9b STALE
192.168.31.197 dev br0 lladdr 52:54:00:d9:64:f4 REACHABLE`
	runner := &kvmStubRunner{outputs: []string{
		domain(rows[0].ID, "52:54:00:65:45:9B"), "", "", "", "", neighbors,
		domain(rows[1].ID, "52:54:00:d9:64:f4"), "", "", "", "",
	}}
	_, info, err := collectKVMRows(t.Context(), runner, rows)
	if err != nil {
		t.Fatal(err)
	}
	w := &kvmWindow{info: info}
	for i, want := range []string{"br0 192.168.31.191", "br0 192.168.31.197"} {
		if got := w.vmNetwork(rows[i]); got != want {
			t.Fatalf("network %d: got %q, want %q", i, got, want)
		}
	}
	if strings.Count(strings.Join(runner.commands, "\n"), "ip -4 neigh show") != 1 {
		t.Fatalf("commands %v", runner.commands)
	}
}

func TestKVMCollectRowsFailure(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	domain := "<domain><name>test</name><uuid>" + id + "</uuid><vcpu>2</vcpu><memory unit='MiB'>1024</memory></domain>"
	rows := []kvm.VM{{ID: id, Name: "test", State: "shut off", Source: kvm.Libvirt}}
	runner := &kvmStubRunner{outputs: []string{domain}}
	got, info, err := collectKVMRows(t.Context(), runner, rows)
	if err != nil || len(got) != 1 || got[0].VCPU != 2 || info[kvmRowKey(rows[0])].Networks != nil {
		t.Fatalf("rows=%+v info=%+v err=%v", got, info, err)
	}
	denied := &kvmStubRunner{outputs: []string{"error: Permission denied"}, errs: []error{kvmExitError(1)}}
	if _, _, err := collectKVMRows(t.Context(), denied, rows); !errors.Is(err, kvm.ErrPermission) {
		t.Fatalf("permission failure not surfaced: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := collectKVMRows(canceled, &kvmStubRunner{}, rows); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation not surfaced: %v", err)
	}
}
