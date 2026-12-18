package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func canvasHint(canvas *gfx.Canvas, id gfx.ID) string {
	for _, hit := range canvas.Hits() {
		if hit.ID == id && hit.Hint != "" {
			return hit.Hint
		}
	}
	return ""
}

// A host whose name is cut off in the list, grid or session manager still
// shows its complete name, account, address and port when hovered, with tags
// and notes kept alongside.
func TestHostHoverShowsBasicInfo(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	host := addStreamHost(state, Host{
		Label:    "local-192.168.218.128-very-long-production-name",
		Address:  "192.168.218.128",
		Port:     2222,
		User:     "deploy",
		Protocol: protocolSSH,
		Tags:     "prod, web",
		Notes:    "first line\nsecond line",
	})
	hostIndex := len(state.hosts) - 1

	check := func(t *testing.T, hint string) {
		t.Helper()
		if hint == "" {
			t.Fatal("hover hint is empty")
		}
		for _, want := range []string{
			host.Label, state.login(host), host.Address, "2222",
			state.messages.FieldTags + ": prod, web",
			"first line\nsecond line",
		} {
			if !strings.Contains(hint, want) {
				t.Errorf("hover hint %q lacks %q", hint, want)
			}
		}
	}

	t.Run("list", func(t *testing.T) {
		state.hostView = hostViewList
		canvas, _ := paintedTexts(state)
		row := state.hostListRowIndex(host.ID)
		if row < 0 {
			t.Fatal("host row not found")
		}
		check(t, canvasHint(canvas, state.hostList.tree.RowID(row)))
	})

	t.Run("grid", func(t *testing.T) {
		state.hostView = hostViewGrid
		canvas, _ := paintedTexts(state)
		check(t, canvasHint(canvas, hitHostList.At(int(host.ID))))
	})

	t.Run("hosts panel", func(t *testing.T) {
		state.openHostSession(host)
		state.hostsPanel.open = true
		state.hostsPanel.stale = true
		canvas, _ := paintedTexts(state)
		var id gfx.ID
		for i, entry := range state.hostsPanel.rows {
			if entry.Kind == hostTreeHost && entry.HostIndex == hostIndex {
				id = state.hostsPanel.tree.RowID(i)
				break
			}
		}
		if id.IsZero() {
			t.Fatal("host row not found in hosts panel")
		}
		check(t, canvasHint(canvas, id))

		// Privacy mode must not reveal through the tooltip what the rows hide.
		state.hostPrivacy = hostPrivacyState{enabled: true}
		canvas, _ = paintedTexts(state)
		if got := canvasHint(canvas, id); got != "" {
			t.Fatalf("privacy mode kept hover hint %q", got)
		}
		state.hostPrivacy = hostPrivacyState{}
		state.hostSort.enabled = true
		canvas, _ = paintedTexts(state)
		if got := canvasHint(canvas, id); got != "" {
			t.Fatalf("reorder mode kept hover hint %q", got)
		}
	})
}

// A cached tooltip follows edits to the host instead of staying on the values
// it was first built from.
func TestHostTipCacheFollowsHostChanges(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	host := addStreamHost(state, Host{
		Label: "alpha", Address: "10.0.0.1", Port: 22, User: "alice", Protocol: protocolSSH,
	})
	var cache hostTipCache
	first := cache.tooltip(state, host)
	if !strings.Contains(first, "alice@10.0.0.1:22") {
		t.Fatalf("first hint = %q", first)
	}
	host.Label = "beta"
	host.Address = "10.0.0.2"
	host.Port = 2202
	host.User = "bob"
	host.Notes = "moved"
	second := cache.tooltip(state, host)
	if second == first {
		t.Fatalf("hint did not change after host edit: %q", second)
	}
	for _, want := range []string{"beta", "bob@10.0.0.2:2202", "moved"} {
		if !strings.Contains(second, want) {
			t.Errorf("updated hint %q lacks %q", second, want)
		}
	}
}

// The hover card lays out the host's basic fields as labelled rows, with the
// long value wrapped inside the card instead of clipped.
func TestHostDetailCardFields(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	host := addStreamHost(state, Host{
		Label:    "local-192.168.218.128-production-database",
		Address:  "192.168.218.128",
		Port:     2222,
		User:     "deploy",
		Protocol: protocolSSH,
		Tags:     "prod, database",
		Notes:    "line one\nline two",
	})
	canvas, _ := paintedTexts(state)
	details := &state.hostDetail
	details.prepare(canvas, state, host, gfx.Rect{Width: 760, Height: 600})
	if details.fieldCount != 7 {
		t.Fatalf("fields = %d, want 7", details.fieldCount)
	}
	want := []struct{ label, value string }{
		{state.messages.FieldLabel, host.Label},
		{state.messages.CopyInfoFieldProtocol, state.hostProtocolTagLabel(host)},
		{state.messages.FieldAddress, host.Address},
		{state.messages.FieldPort, "2222"},
		{state.messages.FieldUser, "deploy"},
		{state.messages.FieldTags, "prod, database"},
		{state.messages.FieldHostNotes, "line one\nline two"},
	}
	for i, field := range want {
		got := details.fields[i]
		if got.label != field.label || got.value != field.value {
			t.Errorf("field %d = %q / %q, want %q / %q", i, got.label, got.value, field.label, field.value)
		}
	}
	if details.width < hostDetailMinWidth || details.width > hostDetailMaxWidth {
		t.Errorf("card width = %v, outside [%v, %v]", details.width, hostDetailMinWidth, hostDetailMaxWidth)
	}
	if len(details.lines[6]) != 2 {
		t.Errorf("notes lines = %d, want 2", len(details.lines[6]))
	}
	if details.bodyHeight <= 0 {
		t.Fatalf("card body height = %v", details.bodyHeight)
	}
}

// A group header names the group in its own text and accessible label, so
// hovering it must not open a hint: in the card grid that bubble hangs over
// the host cards below and covers their names and tags.
func TestHostGroupHeaderHasNoHoverHint(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addStreamHost(state, Host{
		Label: "alpha", Group: "192.168", Address: "192.168.11.65", Port: 22, User: "henry", Protocol: protocolSSH,
	})
	group := state.hostGroupIndex("192.168")
	if group < 0 {
		t.Fatal("host group not found")
	}

	state.hostView = hostViewGrid
	grid, _ := paintedTexts(state)
	if hint := canvasHint(grid, hitHostGroupOpenList.At(group)); hint != "" {
		t.Fatalf("grid group header hover hint = %q, want none", hint)
	}

	state.hostView = hostViewList
	list, _ := paintedTexts(state)
	for row, entry := range state.hostTreeRows {
		if entry.Kind == hostTreeGroup && entry.GroupIndex == group {
			if hint := canvasHint(list, state.hostList.tree.RowID(row)); hint != "" {
				t.Fatalf("list group row hover hint = %q, want none", hint)
			}
			return
		}
	}
	t.Fatal("group row not found in the list view")
}
