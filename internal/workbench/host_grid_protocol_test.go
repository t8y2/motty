//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ftpclient"
)

func TestHostGridProtocolLeavesConnectionLineFree(t *testing.T) {
	state := newTestState(t, Options{})
	state.hostView = hostViewGrid
	// The longer account used to elide the end of the address in a
	// three-column grid. The adjacent card has the same protocol badge.
	host := addStreamHost(state, Host{Label: "Staging", Protocol: protocolRDP, Address: "192.0.2.14", User: "Administrator"})
	addStreamHost(state, Host{Label: "Build", Protocol: protocolRDP, Address: "192.0.2.12", User: "admin"})
	addStreamHost(state, Host{Label: "Development", Address: "192.0.2.13", User: "ops"})
	view := gridPageWindow(t, state, gfx.Size{Width: 1280, Height: 800})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	checkID := hitHostCheckList.At(int(host.ID))
	revealHostGridCheckbox(t, view, checkID)
	snapshot := view.Snapshot()
	check, ok := hitByIDSnapshot(snapshot.Hits, checkID)
	if !ok {
		t.Fatal("missing checkbox on hovered card")
	}
	card, ok := hitByIDSnapshot(snapshot.Hits, hitHostList.At(int(host.ID)))
	if !ok {
		t.Fatal("missing host card")
	}
	var name, protocol, connection gfx.Rect
	for _, label := range snapshot.Texts {
		if !pointInRect(label.Bounds.X, label.Bounds.Y, card.Bounds) {
			continue
		}
		switch label.Value {
		case host.Label:
			name = label.Bounds
		case "RDP":
			protocol = label.Bounds
		case "Administrator@192.0.2.14":
			connection = label.Bounds
		}
	}
	if name.Width == 0 || protocol.Width == 0 || connection.Width == 0 {
		t.Fatalf("incomplete card: name=%v protocol=%v connection=%v", name, protocol, connection)
	}
	if protocol.X < name.Right()+8 || protocol.Bottom() > check.Bounds.Y || connection.Right() > check.Bounds.X || protocol.X < check.Bounds.X-8 || protocol.X > check.Bounds.Right() {
		t.Fatalf("unexpected trailing column: name=%v protocol=%v connection=%v check=%v card=%v", name, protocol, connection, check.Bounds, card.Bounds)
	}
}

func TestHostCardTargetKeepsDistinctConnectionDetails(t *testing.T) {
	for _, tc := range []struct {
		host Host
		want string
	}{
		{Host{Protocol: protocolRDP, Address: "display", Port: 3390}, "display:3390"},
		{Host{Protocol: protocolVNC, Address: "display"}, "display"},
		{Host{Protocol: protocolSPICE, Address: "desktop"}, "desktop"},
		{Host{Protocol: protocolTelnet, Address: "switch"}, "switch"},
		{Host{Protocol: protocolFTP, Address: "files", FTPMode: ftpclient.TLSImplicit}, "files"},
		{Host{Protocol: protocolFTP, Address: "files", FTPMode: ftpclient.TLSImplicit, Port: 21}, "files:21"},
		{Host{Protocol: protocolRDP, Address: "2001:db8::1", Port: 3390}, "[2001:db8::1]:3390"},
		{Host{Protocol: protocolRDP, Address: "desktop", ViaSSH: true}, "rdp+ssh://desktop"},
		{Host{Protocol: protocolVNC, Address: "desktop", ViaSSH: true, User: "ops"}, "vnc+ssh://ops@desktop"},
		{Host{Protocol: protocolWeb, Address: "https://example.test/path"}, "https://example.test/path"},
	} {
		h := tc.host
		h.normalizeEndpoint()
		h.finish()
		if got := hostCardTarget(h); got != tc.want {
			t.Errorf("card target for %q = %q, want %q", h.target, got, tc.want)
		}
	}
}

func TestHostGridNarrowCardKeepsPortAndTagsClearOfCheckbox(t *testing.T) {
	state := newTestState(t, Options{})
	state.hostView = hostViewGrid
	host := addStreamHost(state, Host{Label: "Integration gateway west deployment", Address: "gateway-west.example.test", User: "operations", Port: 65535, Tags: "test, lab, prod"})
	addStreamHost(state, Host{Label: "Second", Address: "192.0.2.11"})
	addStreamHost(state, Host{Label: "Third", Address: "192.0.2.12"})
	view := gridPageWindow(t, state, gfx.Size{Width: 1130, Height: 720})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	id := hitHostCheckList.At(int(host.ID))
	revealHostGridCheckbox(t, view, id)
	snapshot := view.Snapshot()
	card, ok := hitByIDSnapshot(snapshot.Hits, hitHostList.At(int(host.ID)))
	if !ok {
		t.Fatal("missing narrow card")
	}
	check, ok := hitByIDSnapshot(snapshot.Hits, id)
	if !ok {
		t.Fatal("missing checkbox")
	}
	var title, protocol, connection, tag gfx.Rect
	for _, label := range snapshot.Texts {
		if !pointInRect(label.Bounds.X, label.Bounds.Y, card.Bounds) {
			continue
		}
		switch {
		case strings.HasPrefix(label.Value, "Integration") && strings.HasSuffix(label.Value, "…"):
			title = label.Bounds
		case label.Value == "SSH":
			protocol = label.Bounds
		case strings.HasSuffix(label.Value, ":65535"):
			connection = label.Bounds
		case label.Value == "test":
			tag = label.Bounds
		}
	}
	if title.Width == 0 || protocol.Width == 0 || connection.Width == 0 || tag.Width == 0 {
		t.Fatalf("missing narrow card text: card=%v title=%v protocol=%v connection=%v tag=%v", card.Bounds, title, protocol, connection, tag)
	}
	if title.Right() > protocol.X || protocol.Bottom() > check.Bounds.Y || connection.Right() > tag.X || tag.Right() > check.Bounds.X {
		t.Fatalf("overlapping card content: title=%v protocol=%v connection=%v tag=%v check=%v", title, protocol, connection, tag, check.Bounds)
	}
}

func TestHostGridNarrowCardTruncatesLongTag(t *testing.T) {
	state := newTestState(t, Options{})
	state.hostView = hostViewGrid
	longASCII := addStreamHost(state, Host{Label: "10.10.207.61", Address: "10.10.207.61", User: "root", Tags: "SkyWalking-prod"})
	longCJK := addStreamHost(state, Host{Label: "10.10.207.62", Address: "10.10.207.62", User: "root", Tags: "会员中心-production, ops"})
	shortHost := addStreamHost(state, Host{Label: "10.10.207.52", Address: "10.10.207.52", User: "root", Tags: "ops"})
	emptyHost := addStreamHost(state, Host{Label: "10.10.207.53", Address: "10.10.207.53", User: "root"})
	view := gridPageWindow(t, state, gfx.Size{Width: 830, Height: 720})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	checkCardTag := func(host Host, forbidden string, match func(string) bool, wantDesc string) {
		t.Helper()
		checkID := hitHostCheckList.At(int(host.ID))
		revealHostGridCheckbox(t, view, checkID)
		snapshot := view.Snapshot()
		card, ok := hitByIDSnapshot(snapshot.Hits, hitHostList.At(int(host.ID)))
		if !ok {
			t.Fatalf("missing card for %s", host.Label)
		}
		check, ok := hitByIDSnapshot(snapshot.Hits, checkID)
		if !ok {
			t.Fatalf("missing checkbox for %s", host.Label)
		}
		var connection, tag gfx.Rect
		var tagVal string
		for _, label := range snapshot.Texts {
			if !pointInRect(label.Bounds.X, label.Bounds.Y, card.Bounds) {
				continue
			}
			if forbidden != "" && label.Value == forbidden {
				t.Fatalf("card %s (width=%v) unexpectedly fit full tag %q", host.Label, card.Bounds.Width, forbidden)
			}
			if strings.Contains(label.Value, "root@") || strings.Contains(label.Value, "root…") {
				connection = label.Bounds
			}
			if match(label.Value) {
				tag = label.Bounds
				tagVal = label.Value
			}
		}
		if tag.Width == 0 {
			t.Fatalf("card %s missing %s (card=%v)", host.Label, wantDesc, card.Bounds)
		}
		if connection.Width > 0 && connection.Right() > tag.X {
			t.Fatalf("card %s connection %v overlaps tag %q %v", host.Label, connection, tagVal, tag)
		}
		if tag.Right()+hostCardTagPad > check.Bounds.X {
			t.Fatalf("card %s tag %q %v overlaps checkbox %v", host.Label, tagVal, tag, check.Bounds)
		}
	}
	checkCardTag(longASCII, "SkyWalking-prod", func(s string) bool {
		return s != "SkyWalking-prod" && strings.HasPrefix(s, "Sky") && strings.HasSuffix(s, "…")
	}, "truncated SkyWalking-prod tag")
	checkCardTag(longCJK, "会员中心-production", func(s string) bool {
		return s != "会员中心-production" && strings.HasPrefix(s, "会员") && strings.HasSuffix(s, "…")
	}, "truncated CJK tag")
	checkCardTag(shortHost, "", func(s string) bool { return s == "ops" }, "whole short tag")

	snapshot := view.Snapshot()
	emptyCard, ok := hitByIDSnapshot(snapshot.Hits, hitHostList.At(int(emptyHost.ID)))
	if !ok {
		t.Fatalf("missing card for %s", emptyHost.Label)
	}
	for _, label := range snapshot.Texts {
		if pointInRect(label.Bounds.X, label.Bounds.Y, emptyCard.Bounds) && strings.HasSuffix(label.Value, "…") {
			t.Fatalf("untagged card unexpectedly showed truncated tag %q", label.Value)
		}
	}

	var canvas gfx.Canvas
	var shown [maxHostTags]string
	if count, used := fitHostCardTags(&canvas, "SkyWalking-prod", hostCardTagPad*2+2, &shown); count != 0 || used != 0 {
		t.Fatalf("tiny card budget fitted count=%d used=%v (%q), want (0, 0)", count, used, shown[:count])
	}
}
