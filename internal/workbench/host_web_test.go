package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/text"
)

func TestWebLinkHostRoundTripAndValidation(t *testing.T) {
	host := Host{Label: "Router", Address: " https://router.example.com/admin ", Protocol: protocolWeb, User: "root", Port: 22}
	host.normalizeEndpoint()
	if host.Address != "https://router.example.com/admin" || host.User != "" || host.Port != 0 {
		t.Fatalf("normalized web host = %+v", host)
	}
	transport := host.transport()
	if transport.Protocol != "web" || transport.Proxy != nil || transport.Credential != "" {
		t.Fatalf("saved web transport = %+v", transport)
	}
	var restored Host
	restored.Address = host.Address
	if !restored.applyTransport(transport) || restored.Protocol != protocolWeb {
		t.Fatal("saved web host did not round-trip")
	}
	for _, valid := range []string{"http://192.168.1.1", "https://panel.example.com:8443/login?next=/"} {
		if !validEndpoint(protocolWeb, valid) {
			t.Errorf("web URL %q was rejected", valid)
		}
	}
	for _, invalid := range []string{"", "panel.example.com", "ftp://panel.example.com", "file:///etc/passwd", "javascript:alert(1)", "https://", "https://panel.example.com/a b"} {
		if validEndpoint(protocolWeb, invalid) {
			t.Errorf("web URL %q was accepted", invalid)
		}
	}
	broken := Host{Address: "file:///etc/passwd"}
	if broken.applyTransport(savedTransport{Protocol: "web"}) {
		t.Fatal("saved non-web URL was accepted")
	}
}

func TestWebLinkFormBuildsAHostWithNoPortOrCredentials(t *testing.T) {
	state := newTestState(t, testOptions(t))
	editor := &state.editor
	editor.reset()
	editor.setProtocol(protocolWeb)
	if editor.connectionType() != connectionWeb {
		t.Fatal("editor protocol did not select the Web connection type")
	}
	editor.address.Insert("panel.example.com")
	if got := editor.validate(state.hosts, 0, state.messages); got != state.messages.ErrWebURLInvalid {
		t.Fatalf("validation error = %q, want %q", got, state.messages.ErrWebURLInvalid)
	}
	editor.address = text.Editor{}
	editor.address.Insert("https://panel.example.com/login")
	if got := editor.validate(state.hosts, 0, state.messages); got != "" {
		t.Fatalf("valid web link was rejected: %q", got)
	}
	host := editor.host(0)
	if host.Protocol != protocolWeb || host.Port != 0 || host.User != "" || host.Credential != "" {
		t.Fatalf("built web host = %+v", host)
	}
	if editor.icon != hostIconGlobe {
		t.Fatalf("web host icon = %v, want globe", editor.icon)
	}
}

func TestSerialFormAcceptsCustomHighBaudRates(t *testing.T) {
	state := newTestState(t, testOptions(t))
	editor := &state.editor
	editor.reset()
	editor.setProtocol(protocolSerial)
	editor.address.Insert("COM11")
	editor.port = text.Editor{}
	editor.port.Insert("15000000 8N1")
	if got := serialLineBaud(editor.value(fieldPort)); got != "15000000" {
		t.Fatalf("baud select value = %q, want 15000000", got)
	}
	if got := editor.validate(state.hosts, 0, state.messages); got != "" {
		t.Fatalf("15000000 8N1 was rejected: %q", got)
	}
	host := editor.host(0)
	if host.Protocol != protocolSerial || host.Line.Baud != 15_000_000 || host.Line.String() != "15000000 8N1" {
		t.Fatalf("built serial host line = %+v", host.Line)
	}
}

func TestWebLinkHostSurvivesCatalogDecode(t *testing.T) {
	saved := savedHost{ID: "host_web", Label: "Panel", Address: "https://panel.example.com", savedTransport: savedTransport{Protocol: "web"}}
	hosts, _ := decodeHosts([]savedHost{saved}, nil, 1)
	if len(hosts) != 1 || hosts[0].Protocol != protocolWeb || hosts[0].Address != "https://panel.example.com" || hosts[0].Port != 0 {
		t.Fatalf("decoded web hosts = %+v", hosts)
	}
	broken := savedHost{ID: "host_bad", Label: "Bad", Address: "file:///etc/passwd", savedTransport: savedTransport{Protocol: "web"}}
	if hosts, _ := decodeHosts([]savedHost{broken}, nil, 1); len(hosts) != 0 {
		t.Fatalf("saved non-web URL decoded: %+v", hosts)
	}
	if hostSheetProtocolOf(Host{Protocol: protocolWeb}) != "web" {
		t.Fatal("Excel export does not name the web protocol")
	}
	if transport, ok := hostSheetTransport("web"); !ok || transport.Protocol != "web" {
		t.Fatal("Excel import does not read the web protocol")
	}
}

func TestOpeningWebLinkHostOpensBrowserWithoutSession(t *testing.T) {
	options := testOptions(t)
	var opened []string
	options.OpenURL = func(url string) error {
		opened = append(opened, url)
		return nil
	}
	state := newTestState(t, options)
	host := Host{ID: 1, CatalogID: "host_web", Label: "Panel", Address: "https://panel.example.com", Protocol: protocolWeb}
	host.normalizeEndpoint()
	host.finish()
	state.hosts = []Host{host}
	if session := state.openHostSession(host); session != nil {
		t.Fatalf("web link opened a session: %+v", session)
	}
	if session := state.newHostSession(host); session != nil {
		t.Fatalf("web link opened a new-tab session: %+v", session)
	}
	if len(state.sessions) != 0 {
		t.Fatalf("web link created %d sessions", len(state.sessions))
	}
	if !slices.Equal(opened, []string{host.Address, host.Address}) {
		t.Fatalf("opened URLs = %q", opened)
	}
}
