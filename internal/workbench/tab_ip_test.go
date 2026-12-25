package workbench

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestNarrowTabKeepsIPSuffixWhenEnabled(t *testing.T) {
	s := newTestState(t, testOptions(t))
	const address = "192.168.123.245"
	id, _ := openNamedTestTab(t, s, address)
	s.activateWorkspace(id)
	s.setHorizontalTabWidthMode(tabWidthUniform)
	s.setHorizontalTabWidth(130)
	showsSuffix := func() bool {
		var canvas gfx.Canvas
		s.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
		for _, text := range canvas.Texts() {
			if strings.HasPrefix(text.Value, "…") && strings.HasSuffix(text.Value, "245") {
				return true
			}
		}
		return false
	}
	if showsSuffix() {
		t.Fatal("IP suffix preference should be off by default")
	}
	var saved savedState
	if err := json.Unmarshal([]byte(`{"tab_ip_suffix":true}`), &saved); err != nil {
		t.Fatal(err)
	}
	s.restoreShared(saved)
	if !showsSuffix() {
		t.Fatal("narrow tab lost the last octet")
	}
	if got := s.tabLabel(s.deck.Workspaces(nil)[0]); got != address {
		t.Fatalf("full label changed to %q", got)
	}
}

func TestIPTabLabels(t *testing.T) {
	for _, label := range []string{"192.0.2.10", "ops@192.0.2.10:2222", "2001:db8::1234", "root@[2001:db8::1]:22"} {
		if !isTabIPLabel(label) {
			t.Errorf("address label %q should keep its end", label)
		}
	}
	for _, label := range []string{"prod", "app.example.com", "192.0.2.1 backup", "logs/192.0.2.1", "192.0.2.1:prod", "v1.2.3"} {
		if isTabIPLabel(label) {
			t.Errorf("ordinary label %q should keep its start", label)
		}
	}
}

func TestTabIPSuffixPreference(t *testing.T) {
	s := newTestState(t, testOptions(t))
	s.openSettings()
	s.selectSettingsCategory(settingsTerminal)
	s.selectSettingsTab(settingsTabTerminalBehavior)
	if !s.clickSettings(hitSettingsTabIPSuffix) || !s.snapshot().TabIPSuffix {
		t.Fatal("toggle did not save the IP suffix preference")
	}
	s.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if s.tabIPSuffix {
		t.Fatal("reset did not restore the default truncation")
	}
}
