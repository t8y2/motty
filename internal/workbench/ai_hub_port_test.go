//go:build windows || darwin || linux

package workbench

import (
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"motty/internal/ai/store"
)

// A copy of the application that remembers no port must try the default every
// other copy shares before letting the system choose one: a client's saved
// address is only stable if the address is the same without the setting.
func TestAnUnrememberedPortPrefersTheSharedDefault(t *testing.T) {
	shared := []int{mcpDefaultPort, 0}
	for _, remembered := range []int{0, -1, 70000, mcpDefaultPort} {
		if got := mcpHTTPPorts(remembered); !slices.Equal(got, shared) {
			t.Fatalf("ports for remembered %d = %v, want %v", remembered, got, shared)
		}
	}
	// A remembered port comes first, and the default is still its first
	// fallback, so a port another program took does not send the address somewhere
	// random while the shared one is free.
	if got, want := mcpHTTPPorts(4455), []int{4455, mcpDefaultPort, 0}; !slices.Equal(got, want) {
		t.Fatalf("ports for remembered 4455 = %v, want %v", got, want)
	}
}

func TestMCPFixedPortDoesNotFallBackWhenOccupied(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port

	listener, err := listenMCP(0, port)
	if err == nil {
		listener.Close()
		t.Fatal("the fixed port was occupied, but the server bound another port")
	}
}

func TestMCPFixedPortSurvivesARestart(t *testing.T) {
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	nextReservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nextPort := nextReservation.Addr().(*net.TCPAddr).Port
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	if err := nextReservation.Close(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "ai.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"ai.mcp.enabled":    "on",
		"ai.mcp.mode":       "observe",
		"ai.mcp.fixed_port": strconv.Itoa(port),
	} {
		if err := db.SetSetting(key, value); err != nil {
			t.Fatal(err)
		}
	}
	first := NewAIHub(path)
	if err := first.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	address := first.Address()
	if !strings.HasSuffix(address, ":"+strconv.Itoa(port)+"/mcp") {
		t.Fatalf("the hub bound %q, want fixed port %d", address, port)
	}
	if err := db.SetSetting("ai.mcp.fixed_port", strconv.Itoa(nextPort)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	address = first.Address()
	if !strings.HasSuffix(address, ":"+strconv.Itoa(nextPort)+"/mcp") {
		t.Fatalf("changing the fixed port did not reconfigure the hub: %q", address)
	}
	first.Close()

	second := NewAIHub(path)
	defer second.Close()
	if err := second.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if again := second.Address(); again != address {
		t.Fatalf("the address changed from %s to %s across a restart", address, again)
	}
}

func TestMCPFixedPortConflictIsShownInSettings(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.selectSettingsCategory(settingsMCP)

	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port
	db := world.db(t)
	for key, value := range map[string]string{
		"ai.mcp.enabled":    "on",
		"ai.mcp.mode":       "observe",
		"ai.mcp.fixed_port": strconv.Itoa(port),
	} {
		if err := db.SetSetting(key, value); err != nil {
			t.Fatal(err)
		}
	}
	state.reloadAI()

	hub := NewAIHub(world.options.AIStorePath)
	defer hub.Close()
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err == nil {
		t.Fatal("the hub started on an occupied fixed port")
	}
	pumpSettings(t, state, "the MCP listener error", func() bool { return state.ai.mcpError != "" })
	_, texts := world.paint()
	if !strings.Contains(strings.Join(texts, " "), state.ai.mcpError) {
		t.Fatalf("the settings page did not show the bind error %q: %v", state.ai.mcpError, texts)
	}
}

func TestParseMCPFixedPort(t *testing.T) {
	for _, value := range []string{"", "1", "65535"} {
		if _, err := parseMCPFixedPort(value); err != nil {
			t.Errorf("parseMCPFixedPort(%q): %v", value, err)
		}
	}
	for _, value := range []string{"0", "65536", "-1", "not-a-port"} {
		if _, err := parseMCPFixedPort(value); err == nil {
			t.Errorf("parseMCPFixedPort(%q) succeeded", value)
		}
	}
}

// The address the settings page shows is the one a client was configured with;
// it must survive the application quitting and starting again.
func TestTheMCPAddressSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai.db")
	start := func() (*AIHub, string) {
		t.Helper()
		db, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for key, value := range map[string]string{"ai.mcp.enabled": "on", "ai.mcp.mode": "observe"} {
			if err := db.SetSetting(key, value); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
		hub := NewAIHub(path)
		if err := hub.Reconfigure(); err != nil {
			t.Fatal(err)
		}
		address := hub.Address()
		if address == "" {
			t.Fatal("the hub did not start")
		}
		return hub, address
	}
	first, address := start()
	first.Close()
	second, again := start()
	defer second.Close()
	if again != address {
		t.Fatalf("the address changed from %s to %s across a restart", address, again)
	}
	// The port that was taken is the one the settings carry, so the next start
	// asks for it instead of the default again.
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	remembered, _, err := db.Setting("ai.mcp.port")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.Atoi(remembered); err != nil {
		t.Fatalf("remembered port %q is not a number", remembered)
	}
	if !strings.HasSuffix(address, ":"+remembered+"/mcp") {
		t.Fatalf("address %q does not carry the remembered port %q", address, remembered)
	}
}
