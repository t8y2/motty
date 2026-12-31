package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

func TestQuickConnectHintHostsPagePopoverKeyboardAndDismissFocus(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	driver := modalEventDriverSize(t, state, 1200, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	// Empty Connect click opens the popover and places initial focus on example 0.
	clickPaintedHit(t, driver, hitConnect)
	if len(state.sessions) != 0 {
		t.Fatalf("empty Connect click opened %d sessions, want 0", len(state.sessions))
	}
	if !state.chrome.quickConnectHintOpen {
		t.Fatal("empty Connect click did not open quick-connect syntax popover")
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectExample.At(0) {
		t.Fatalf("initial popover focus = %v, want %v", got, hitQuickConnectExample.At(0))
	}

	// Only the active example row is a Tab stop (roving tabindex).
	tabStops := 0
	for i := range quickConnectExamples {
		var found bool
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == hitQuickConnectExample.At(i) {
				found = true
				if !hit.SkipTab {
					tabStops++
				}
				break
			}
		}
		if !found {
			t.Fatalf("example %d hit missing", i)
		}
	}
	if tabStops != 1 {
		t.Fatalf("example tab stops = %d, want 1", tabStops)
	}

	// Tab leaves the single-stop example list instead of stepping to example 1.
	if err := driver.Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got == hitQuickConnectExample.At(1) {
		t.Fatalf("Tab stepped into example 1; example list should be a single Tab stop")
	}
	// Shift+Tab returns to the active example row (example 0).
	if err := driver.Key(gfx.KeyTab, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectExample.At(0) {
		t.Fatalf("Shift+Tab focus = %v, want %v", got, hitQuickConnectExample.At(0))
	}

	// Arrow Down/Up/End/Home move focus across examples.
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectExample.At(1) {
		t.Fatalf("focus after Down = %v, want example 1", got)
	}
	if err := driver.Key(gfx.KeyEnd, 0); err != nil {
		t.Fatal(err)
	}
	last := len(quickConnectExamples) - 1
	if got := driver.Snapshot().Focused; got != hitQuickConnectExample.At(last) {
		t.Fatalf("focus after End = %v, want example %d", got, last)
	}
	if err := driver.Key(gfx.KeyUp, 0); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectExample.At(last-1) {
		t.Fatalf("focus after Up = %v, want example %d", got, last-1)
	}
	if err := driver.Key(gfx.KeyHome, 0); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectExample.At(0) {
		t.Fatalf("focus after Home = %v, want example 0", got)
	}

	// Esc dismisses the popover and returns focus to the search input.
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.chrome.quickConnectHintOpen {
		t.Fatal("Esc did not close quick-connect syntax popover")
	}
	if got := driver.Snapshot().Focused; got != hitSearch {
		t.Fatalf("focus after Esc = %v, want %v", got, hitSearch)
	}

	// Re-open, click outside to dismiss, and verify focus returns to search.
	clickPaintedHit(t, driver, hitConnect)
	if !state.chrome.quickConnectHintOpen {
		t.Fatal("second Connect click did not open popover")
	}
	if err := driver.Click(1180, 780); err != nil {
		t.Fatal(err)
	}
	if state.chrome.quickConnectHintOpen {
		t.Fatal("clicking outside did not close quick-connect syntax popover")
	}
	if got := driver.Snapshot().Focused; got != hitSearch {
		t.Fatalf("focus after outside click = %v, want %v", got, hitSearch)
	}

	// Re-open, press Enter on example 0 to fill template and focus search.
	clickPaintedHit(t, driver, hitConnect)
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if state.chrome.quickConnectHintOpen {
		t.Fatal("popover remained open after Enter on example")
	}
	if got, want := state.typedQuery(), quickConnectExamples[0].template; got != want {
		t.Fatalf("search text = %q, want %q", got, want)
	}
	if got := driver.Snapshot().Focused; got != hitSearch {
		t.Fatalf("focus after Enter on example = %v, want %v", got, hitSearch)
	}

	_, texts := paintedTexts(state)
	wantConnect := fmt.Sprintf(state.messages.ConnectWithProtocolFmt, "SSH")
	if !contains(texts, wantConnect) {
		t.Fatalf("expected toolbar connect label %q when typing SSH target; texts=%v", wantConnect, texts)
	}
}

func TestQuickConnectHintHostsPageZeroSavedHostsAndSingleLabelHost(t *testing.T) {
	t.Run("zero saved hosts shows quick-connect empty state", func(t *testing.T) {
		state := newTestState(t, freshOptions(t))
		typeSearch(state, "ssh ops@10.0.0.5")

		canvas, texts := paintedTexts(state)
		if !contains(texts, state.messages.QuickConnectHint.EmptyTitle) {
			t.Fatalf("expected quick-connect empty title %q with 0 saved hosts; texts=%v", state.messages.QuickConnectHint.EmptyTitle, texts)
		}
		if contains(texts, state.messages.HostsEmpty) {
			t.Fatalf("HostsEmpty should not shadow temporary-connect empty state; texts=%v", texts)
		}
		if hit, ok := hitByID(canvas, hitConnectEmpty); !ok || hit.Disabled {
			t.Fatalf("hitConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
		}
	})

	t.Run("single-label hostname previews and connects on both hosts page and sidebar", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		typeSearch(state, "localhost")

		canvas, texts := paintedTexts(state)
		wantConnect := fmt.Sprintf(state.messages.ConnectWithProtocolFmt, "SSH")
		if !contains(texts, wantConnect) {
			t.Fatalf("expected connect label %q for single-label host; texts=%v", wantConnect, texts)
		}
		if hit, ok := hitByID(canvas, hitConnectEmpty); !ok || hit.Disabled {
			t.Fatalf("hitConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
		}

		state.Click(hitConnectEmpty)
		if len(state.sessions) != 1 || state.sessions[0].host.Address != "localhost" {
			t.Fatalf("sessions after connecting single-label host = %+v, want localhost", state.sessions)
		}

		// Same single-label hostname in the sidebar hosts panel when no saved host matches.
		state.hostsPanel.open = true
		state.hostsPanel.search.SetText("nas")
		state.hostsPanel.stale = true
		var panelCanvas gfx.Canvas
		state.Paint(&panelCanvas, gfx.Size{Width: 1400, Height: 900})
		if hit, ok := hitByID(&panelCanvas, hitHostsPanelQuickConnect); !ok || hit.Disabled {
			t.Fatalf("sidebar hitHostsPanelQuickConnect ok=%v disabled=%v for single-label host", ok, hit.Disabled)
		}
		if hit, ok := hitByID(&panelCanvas, hitHostsPanelConnectEmpty); !ok || hit.Disabled {
			t.Fatalf("sidebar hitHostsPanelConnectEmpty ok=%v disabled=%v for single-label host", ok, hit.Disabled)
		}
		pressHostsPanelSearchEnter(t, state)
		if len(state.sessions) != 2 || state.sessions[1].host.Address != "nas" {
			t.Fatalf("sidebar Enter on single-label host opened %+v, want nas", state.sessions)
		}
	})
}

func TestQuickConnectHintPreviewMatchesFilterAndEnterRules(t *testing.T) {
	t.Run("sidebar connection-type filter hides filtered saved SSH host from quick-connect", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		openHostsPanelForTest(t, state)

		// Saved host[0] is SSH; filtering by Mosh should not preview it as connectable.
		state.hostsPanel.kind = connectionMosh
		state.hostsPanel.search.SetText(state.hosts[0].Label)
		state.hostsPanel.stale = true
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if _, ok := hitByID(&canvas, hitHostsPanelQuickConnect); ok {
			t.Fatalf("filtered-out saved host %q should not show sidebar quick-connect button", state.hosts[0].Label)
		}
		if _, ok := hitByID(&canvas, hitHostsPanelConnectEmpty); ok {
			t.Fatalf("filtered-out saved host %q should not show sidebar empty quick-connect button", state.hosts[0].Label)
		}
	})

	t.Run("hosts page tag filter hides filtered saved host from primary Connect", func(t *testing.T) {
		state := hostTagFilterState()
		state.hostSearchTag = "Prod"
		for _, q := range []string{"Staging", "192.0.2.2", "ops@192.0.2.2", "ssh://ops@192.0.2.2"} {
			state.clearSearch()
			state.search.Insert(q)
			state.syncVisible()
			if preview := state.hostsPageQuickConnectPreview(); preview.canConnect {
				t.Fatalf("query %q filtered out by tag should not preview as connectable: %+v", q, preview)
			}
		}
	})

	t.Run("sidebar bare-host preview ignores matching empty group rows", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.hostGroups = append(state.hostGroups, hostGroup{Name: "nas", Explicit: true})
		state.syncVisible()
		openHostsPanelForTest(t, state)

		state.hostsPanel.search.SetText("nas")
		state.hostsPanel.stale = true
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if len(state.hostsPanel.hosts) != 0 {
			t.Fatalf("expected 0 matching hosts for empty group query, got %d", len(state.hostsPanel.hosts))
		}
		if hit, ok := hitByID(&canvas, hitHostsPanelQuickConnect); !ok || hit.Disabled {
			t.Fatalf("hitHostsPanelQuickConnect ok=%v disabled=%v when query matches only an empty group", ok, hit.Disabled)
		}
		if !state.hostsPanelQueryConnects("nas") {
			t.Fatal("hostsPanelQueryConnects(\"nas\") = false, want true when only an empty group row matches")
		}
	})

	t.Run("group-only filter with connectionAll hides out-of-group hosts from preview and connect", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.hosts = []Host{
			{ID: 1, Label: "Alpha", Address: "192.0.2.10", Port: 22, User: "ops", Protocol: protocolSSH, Group: "TeamA"},
			{ID: 2, Label: "Beta", Address: "192.0.2.20", Port: 22, User: "ops", Protocol: protocolSSH, Group: "TeamB"},
		}
		state.indexHosts()
		state.refreshHostGroups()
		state.visible = nil
		state.hostFilterOn = true
		state.hostFilter = "TeamA"
		state.hostSearchType = connectionAll
		state.hostSearchTag = ""
		state.syncVisible()

		for _, q := range []string{"Beta", "192.0.2.20", "ops@192.0.2.20", "ssh://ops@192.0.2.20"} {
			state.status = ""
			state.clearSearch()
			state.search.Insert(q)
			state.syncVisible()
			if preview := state.hostsPageQuickConnectPreview(); preview.canConnect || preview.isTemporary {
				t.Fatalf("query %q hidden by group-only filter should not preview as connectable: %+v", q, preview)
			}
			canvas, _ := paintedTexts(state)
			if _, ok := hitByID(canvas, hitConnectEmpty); ok {
				t.Fatalf("query %q hidden by group-only filter should not render hitConnectEmpty", q)
			}
			state.Click(hitConnect)
			if len(state.sessions) != 0 || state.status != state.messages.NoMatches {
				t.Fatalf("Connect click on group-hidden query %q opened sessions=%d status=%q, want 0 and NoMatches", q, len(state.sessions), state.status)
			}
		}
	})

	t.Run("plain search word with visible matches keeps toolbar Connect and Enter consistent", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		typeSearch(state, "Prod")
		if len(state.visible) != 1 {
			t.Fatalf("expected single visible match for 'Prod', got %d", len(state.visible))
		}
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || preview.isTemporary {
			t.Fatalf("single visible match should preview as connectable saved host: %+v", preview)
		}

		wantHost := state.hosts[state.visible[0]]
		// Toolbar Connect button must match Enter: open the sole matching saved host, not a temporary host named "Prod".
		state.selectedHostID = 0
		state.Click(hitConnect)
		if len(state.sessions) != 1 || state.sessions[0].host.ID != wantHost.ID || state.sessions[0].host.Address == "Prod" {
			t.Fatalf("toolbar Connect on 'Prod' opened %+v, want saved host %+v", state.sessions, wantHost)
		}

		// Enter on hitSearch follows the same path.
		state.sessions = nil
		state.activeSection = sectionHosts
		state.selectedHostID = 0
		state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSearch})
		if len(state.sessions) != 1 || state.sessions[0].host.ID != wantHost.ID || state.sessions[0].host.Address == "Prod" {
			t.Fatalf("Enter on 'Prod' opened %+v, want saved host %+v", state.sessions, wantHost)
		}
	})
}

func TestQuickConnectHintHostsPageEmptyStateConnectAndRedaction(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)

	typeSearch(state, "ssh://alice:topsecret@10.20.30.40:2222")
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.QuickConnectHint.EmptyTitle) {
		t.Fatalf("expected temporary-connect empty title %q; texts=%v", state.messages.QuickConnectHint.EmptyTitle, texts)
	}
	hit, ok := hitByID(canvas, hitConnectEmpty)
	if !ok || hit.Disabled {
		t.Fatalf("hitConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}
	if strings.Contains(hit.Label, "topsecret") {
		t.Fatalf("empty-state connect button leaked password in %q", hit.Label)
	}
	if !strings.Contains(hit.Label, "10.20.30.40") {
		t.Fatalf("empty-state connect button = %q, want target host included", hit.Label)
	}

	state.Click(hitConnectEmpty)
	if len(state.sessions) != 1 {
		t.Fatalf("sessions after hitConnectEmpty = %d, want 1", len(state.sessions))
	}
	got := state.sessions[0].host
	if got.Protocol != protocolSSH || got.Address != "10.20.30.40" || got.Port != 2222 || got.User != "alice" {
		t.Fatalf("connected host = %+v, want ssh alice@10.20.30.40:2222", got)
	}
}

func TestQuickConnectHintLongTargetEllipsisInNarrowContainers(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)

	longTarget := "ssh://alice@[2001:db8:85a3:0000:0000:8a2e:0370:7334]:2222"
	typeSearch(state, longTarget)
	canvas, _ := paintedTexts(state)
	hit, ok := hitByID(canvas, hitConnectEmpty)
	if !ok {
		t.Fatal("hitConnectEmpty not found for long IPv6 target")
	}
	if hit.Bounds.Width > 361 {
		t.Fatalf("hosts-page empty connect button width = %v, want <= 360", hit.Bounds.Width)
	}

	openHostsPanelForTest(t, state)
	state.hostsPanel.search.SetText(longTarget)
	state.hostsPanel.stale = true
	var panelCanvas gfx.Canvas
	state.Paint(&panelCanvas, gfx.Size{Width: 1400, Height: 900})
	panelHit, ok := hitByID(&panelCanvas, hitHostsPanelConnectEmpty)
	if !ok {
		t.Fatal("hitHostsPanelConnectEmpty not found for long IPv6 target")
	}
	if panelHit.Bounds.Width > state.hostsPanel.bounds.Width {
		t.Fatalf("sidebar empty connect button width = %v overflows panel width %v", panelHit.Bounds.Width, state.hostsPanel.bounds.Width)
	}
}

func TestQuickConnectHintHostsPanelPopoverAndEmptyConnect(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)
	driver := modalEventDriverSize(t, state, 1400, 900)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	state.hostsPanel.hintOpen = true
	state.hostsPanel.hintIndex = 0
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectPanelExample.At(0) {
		t.Fatalf("sidebar popover initial focus = %v, want %v", got, hitQuickConnectPanelExample.At(0))
	}

	// Esc closes sidebar popover and returns focus to sidebar search box.
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.hostsPanel.hintOpen {
		t.Fatal("Esc did not close sidebar quick-connect popover")
	}
	if got := driver.Snapshot().Focused; got != hitHostsPanelSearch {
		t.Fatalf("focus after sidebar popover Esc = %v, want %v", got, hitHostsPanelSearch)
	}

	// Re-open, navigate to Telnet example (index 3), press Enter to fill.
	state.hostsPanel.hintOpen = true
	state.hostsPanel.hintIndex = 0
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := driver.Key(gfx.KeyDown, 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := driver.Snapshot().Focused; got != hitQuickConnectPanelExample.At(3) {
		t.Fatalf("focus after 3x Down = %v, want example 3", got)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if state.hostsPanel.hintOpen {
		t.Fatal("sidebar popover stayed open after Enter on example")
	}
	if got, want := state.hostsPanel.search.Text(), quickConnectExamples[3].template; got != want {
		t.Fatalf("sidebar search text = %q, want %q", got, want)
	}
	if got := driver.Snapshot().Focused; got != hitHostsPanelSearch {
		t.Fatalf("focus after sidebar example Enter = %v, want %v", got, hitHostsPanelSearch)
	}

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, hitHostsPanelQuickConnect); !ok || hit.Disabled {
		t.Fatalf("hitHostsPanelQuickConnect ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}
	if hit, ok := hitByID(&canvas, hitHostsPanelConnectEmpty); !ok || hit.Disabled {
		t.Fatalf("hitHostsPanelConnectEmpty ok=%v disabled=%v, want enabled", ok, hit.Disabled)
	}

	state.Click(hitHostsPanelConnectEmpty)
	if len(state.sessions) != 2 {
		t.Fatalf("sessions after sidebar empty quick-connect = %d, want 2", len(state.sessions))
	}
	got := state.sessions[1].host
	if got.Protocol != protocolTelnet || got.Address != "192.168.1.10" || got.Port != 23 {
		t.Fatalf("sidebar connected host = %+v, want telnet 192.168.1.10:23", got)
	}
}

func TestQuickConnectHintRespectsGroupAfterProtocolOverride(t *testing.T) {
	setup := func(t *testing.T) *State {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.hosts = []Host{
			{ID: 1, Label: "Prod A", Address: "192.0.2.10", Port: 22, User: "ops", Protocol: protocolSSH, Group: "TeamA/Edge", Tags: "prod"},
			{ID: 2, Label: "Prod B", Address: "192.0.2.20", Port: 22, User: "ops", Protocol: protocolSSH, Group: "TeamB", Tags: "prod"},
		}
		state.indexHosts()
		state.refreshHostGroups()
		state.visible = nil
		state.syncVisible()
		return state
	}
	for _, tag := range []string{"", "prod"} {
		t.Run(fmt.Sprintf("hidden with tag %q", tag), func(t *testing.T) {
			state := setup(t)
			state.setHostFilter(true, "TeamA")
			state.hostSearchType, state.hostSearchTag = connectionSSH, tag
			typeSearch(state, "ssh://ops@192.0.2.20")
			if preview := state.hostsPageQuickConnectPreview(); preview.canConnect {
				t.Errorf("out-of-group target preview = %+v", preview)
			}
			state.Click(hitConnect)
			if len(state.sessions) != 0 || state.status != state.messages.NoMatches {
				t.Fatalf("out-of-group target opened %d sessions, status %q", len(state.sessions), state.status)
			}
		})
	}
	t.Run("explicit protocol still overrides type in a subgroup", func(t *testing.T) {
		state := setup(t)
		state.setHostFilter(true, "TeamA")
		state.hostSearchType, state.hostSearchTag = connectionTelnet, "prod"
		typeSearch(state, "ssh://ops@192.0.2.10")
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || preview.isTemporary {
			t.Fatalf("in-group target preview = %+v", preview)
		}
		state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSearch})
		if len(state.sessions) != 1 || state.sessions[0].host.ID != 1 {
			t.Fatal("explicit SSH did not open the saved host in the selected subgroup")
		}
	})
	for _, submit := range []string{"Enter", "Connect"} {
		t.Run("stale selection "+submit, func(t *testing.T) {
			state := setup(t)
			state.hosts = append(state.hosts, Host{ID: 3, Label: "Prod C", Address: "192.0.2.30", Port: 22, User: "ops", Protocol: protocolSSH, Group: "TeamA", Tags: "prod"})
			state.indexHosts()
			state.refreshHostGroups()
			state.syncVisible()
			typeSearch(state, "Prod")
			state.selectedHostID = 2
			state.setHostFilter(true, "TeamA")
			if submit == "Enter" {
				state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSearch})
			} else {
				state.Click(hitConnect)
			}
			if len(state.sessions) != 0 {
				t.Fatalf("partial search opened hidden host %v", state.sessions[0].host.ID)
			}
		})
	}
}

func TestQuickConnectHintChinesePlaceholderFits(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.TraditionalChinese} {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.setLanguage(lang)
		for _, width := range []float32{800, 960, 1024, 1200} {
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: width, Height: 760})
			found := false
			for _, text := range canvas.Texts() {
				if text.Value == state.messages.SearchPlaceholder {
					found = true
					used := canvas.TextWidthStyle(text.Value, text.Style)
					if used > text.Bounds.Width {
						t.Errorf("%q at %v needs %v, have %v", text.Value, width, used, text.Bounds.Width)
					}
				}
			}
			if !found {
				t.Errorf("missing full placeholder %q at %v", state.messages.SearchPlaceholder, width)
			}
		}
	}
}

func TestQuickConnectFTPFilterOpensFiles(t *testing.T) {
	parsed, err := parseConnection("ops@192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	scope := quickConnectScope{kind: connectionFTP}
	scope.applyProtocol(&parsed)
	if parsed.protocol != protocolFTP || !parsed.files || parsed.port != 21 {
		t.Fatalf("FTP target: protocol=%v files=%v port=%v", parsed.protocol, parsed.files, parsed.port)
	}
}
