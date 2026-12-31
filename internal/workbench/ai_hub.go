package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/buildinfo"
)

// mcpDefaultPort is the loopback port the HTTP server prefers while the
// settings remember no port of their own. A client's configuration names the
// address once and is never asked for it again, so a copy that starts without a
// remembered port — a new or emptied data directory, a second copy of the
// application, a profile of its own — has to land on the same address as every
// other one instead of on whatever the system offers that day. The port sits
// above the privileged range so the server can open it, and below the system's
// ephemeral range (from 32768) so an outgoing connection cannot take it.
const mcpDefaultPort = 17890

// AIHub serves the assistant's tools to external agents (MCP clients such as
// Claude Code) for every window of the application. It is off until the user
// turns it on in Settings, listens only on the loopback interface, and every
// call goes through the same gate as the in-app assistant.
//
// Add, Remove and Reconfigure are for the event-loop thread; the server's
// requests arrive on other goroutines and reach a window only by posting to its
// inbox.
type AIHub struct {
	path      string // the AI database
	outputs   gate.OutputStore
	fileScope *desktopSFTPScope
	fileTasks []*desktopSFTPTask
	// consent is the remote desktops whose screen the user agreed to send to
	// an external client, for as long as the hub runs.
	consent gate.Consent
	// lifetime ends when the hub closes. A watch callback that asks a window
	// for data must stop waiting then: Close waits for the watch to stop, and
	// the window thread may be the goroutine doing the closing.
	lifetime context.Context
	cancel   context.CancelFunc

	mu         sync.Mutex
	windows    []*hubWindow
	nextID     int
	server     *mcp.Server
	clients    *httpAgentClients
	done       chan struct{}
	addr       string
	remoteAddr string
	token      string
	port       int
	listenHost string
	startErr   string
	mode       gate.Mode
	blocklist  gate.CommandBlocklist
	// calls ends when the access level drops below the one in force or the
	// server stops. A call ends with it, and a background job keeps it: that is
	// how the window tells this service's jobs from another door's.
	calls    context.Context
	endCalls context.CancelFunc

	// The standalone server can edit the note library only with full access.
	// Once that has been enabled the process watches the configuration
	// directory so a running window reloads what another process wrote. The
	// watch is latched: a server lowered from full access may still be
	// finishing an edit it started, so following the setting off could miss
	// that write.
	notesExternal    bool
	notesWatch       *app.DirectoryWatch
	notesVersion     int64
	notesVersionSeen bool
}

type hubWindow struct {
	id    int
	state *State
	show  func() // brings the window forward, for a question that needs the user
}

// NewAIHub returns a hub whose settings live in the AI database at path (empty
// means ai.db next to the default state file). It opens nothing until
// Reconfigure finds the database exists.
func NewAIHub(path string) *AIHub {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = os.TempDir()
		}
		path = filepath.Join(dir, buildinfo.DataName, "ai.db")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &AIHub{path: path, lifetime: ctx, cancel: cancel}
}

// Add lists a window's sessions to external agents. show brings the window
// forward when a tool call needs the user's answer.
func (hub *AIHub) Add(state *State, show func()) {
	hub.mu.Lock()
	hub.nextID++
	hub.windows = append(hub.windows, &hubWindow{id: hub.nextID, state: state, show: show})
	state.ai.desktopMCPHub = hub
	state.ai.desktopMCPWindowID = hub.nextID
	addr, remoteAddr, token, startErr := hub.addr, hub.remoteAddr, hub.token, hub.startErr
	hub.mu.Unlock()
	state.setMCPEndpoint(addr, remoteAddr, token, startErr)
	hub.maybeStartNotesWatch()
}

// Remove stops listing a window.
func (hub *AIHub) Remove(state *State) {
	hub.mu.Lock()
	for index, window := range hub.windows {
		if window.state == state {
			if state.ai.desktopMCPHub == hub {
				state.ai.desktopMCPHub = nil
				state.ai.desktopMCPWindowID = 0
			}
			hub.windows = slices.Delete(hub.windows, index, index+1)
			break
		}
	}
	last := len(hub.windows) == 0
	hub.mu.Unlock()
	if last {
		hub.disconnectHTTPClients()
	}
}

// Address is where the server listens for local clients, or "" while it is off.
func (hub *AIHub) Address() string {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.addr
}

// RemoteAddress is the reachable non-loopback URL for named clients when
// listening beyond loopback, or "" when local-only or off.
func (hub *AIHub) RemoteAddress() string {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.remoteAddr
}

// Reconfigure reads the settings and starts, restarts or stops the server to
// match, or changes the access level of the running one. Call it at startup and
// whenever an assistant setting changed.
func (hub *AIHub) Reconfigure() error {
	enabled, mode, token, rememberedPort, fixedPort, listenHost, stdio, root, blocklistSource, err := hub.readSettings()
	if err != nil {
		return err
	}
	defer hub.publishEndpoint()
	hub.setExternalNotes(stdio == gate.ModeAllowAll)
	effectiveHost := mcpEffectiveListenHost(listenHost)
	hub.mu.Lock()
	running := hub.server != nil
	requestedPort := fixedPort
	if requestedPort == 0 {
		requestedPort = rememberedPort
	}
	// Only what a client's configuration names needs a new server: the token,
	// port and bind address. A changed access level does not, and a restart
	// cost every client the session it had initialized (#2583).
	same := running && hub.token == token && hub.port == requestedPort && hub.listenHost == effectiveHost
	blocklist := reloadMCPCommandBlocklist(hub.blocklist, blocklistSource)
	changed := running && (hub.mode != mode || hub.blocklist.Source() != blocklistSource)
	hub.blocklist = blocklist
	rootChanged := hub.setDesktopSFTPRootLocked(root)
	hub.mu.Unlock()
	if !enabled {
		hub.stop()
		return nil
	}
	if same {
		if changed || rootChanged {
			return hub.setLevel(mode)
		}
		return nil
	}
	hub.stop()
	if err := hub.start(token, mode, rememberedPort, fixedPort, effectiveHost); err != nil {
		hub.mu.Lock()
		hub.startErr = err.Error()
		hub.mu.Unlock()
		return err
	}
	return nil
}

// readSettings opens the database only if it already exists, so a user who
// never used the assistant pays nothing.
func (hub *AIHub) readSettings() (enabled bool, mode gate.Mode, token string, rememberedPort, fixedPort int, listenHost string, stdio gate.Mode, root agentTransferRoot, blocklistSource string, err error) {
	if _, statErr := os.Stat(hub.path); statErr != nil {
		return false, gate.ModeObserve, "", 0, 0, "", gate.ModeObserve, agentTransferRoot{}, "", nil
	}
	db, err := store.Open(hub.path)
	if err != nil {
		return false, gate.ModeObserve, "", 0, 0, "", gate.ModeObserve, agentTransferRoot{}, "", err
	}
	defer db.Close()
	read := func(key string) string {
		value, _, _ := db.Setting(key)
		return value
	}
	enabled = read("ai.mcp.enabled") == "on"
	mode = mcpModeFromSetting(read("ai.mcp.mode"))
	stdio = mcpModeFromSetting(read(agentModeSetting))
	if dir := read(desktopTransferRootSetting); dir != "" {
		if roots, err := validateTransferRoots([]string{dir}); err == nil {
			root = roots[0]
		}
	}
	rememberedPort, _ = strconv.Atoi(read("ai.mcp.port"))
	fixedPort, err = parseMCPFixedPort(read("ai.mcp.fixed_port"))
	if err != nil {
		return false, mode, "", 0, 0, "", stdio, root, "", err
	}
	listenHost, err = parseMCPListenHost(read("ai.mcp.listen_host"))
	if err != nil {
		return false, mode, "", 0, 0, "", stdio, root, "", err
	}
	token, err = storedMCPMasterToken(db)
	if err != nil {
		return false, mode, "", 0, 0, "", stdio, root, "", err
	}
	if enabled && token == "" {
		token = mcp.GenerateToken()
		if err := db.SetSetting(mcpTokenAutoSetting, token); err != nil {
			return false, mode, "", 0, 0, "", stdio, root, "", err
		}
	}
	if token != "" {
		// Replacing the master token revokes every client grant issued under
		// the previous one, and the epoch that says so outlives the process.
		if _, err := ensureMCPTokenEpoch(db, token); err != nil {
			return false, mode, "", 0, 0, "", stdio, root, "", err
		}
	}
	blocklistSource, _, err = db.Setting(mcpCommandBlocklistSetting)
	return enabled, mode, token, rememberedPort, fixedPort, listenHost, stdio, root, blocklistSource, err
}

// The master token's settings. The value the user typed and the token
// generated while that value is empty are kept apart, so replacing one never
// rewrites, clears or displays the other.
const (
	// mcpTokenSetting holds the custom master token; empty means automatic.
	mcpTokenSetting = "ai.mcp.token"
	// mcpTokenAutoSetting holds the generated master token in use while no
	// custom one is set.
	mcpTokenAutoSetting = "ai.mcp.token.auto"
	// mcpTokenEpochSetting holds the revocation state of the master token.
	mcpTokenEpochSetting = "ai.mcp.token.epoch"
)

// storedMCPMasterToken reads the master token in effect: the custom value when
// the user set one, the generated one otherwise. A stored value the server
// would refuse counts as absent instead of preventing startup.
func storedMCPMasterToken(db *store.Store) (string, error) {
	values, err := store.ReadSettingsFrom(db, mcpTokenSetting, mcpTokenAutoSetting)
	if err != nil {
		return "", err
	}
	if custom, _ := parseMCPToken(values[mcpTokenSetting]); custom != "" {
		return custom, nil
	}
	token, _ := parseMCPToken(values[mcpTokenAutoSetting])
	return token, nil
}

// mcpTokenEpoch is the revocation state of the master token, kept in the
// database so a rotation outlives the process. ID names one master token and
// is replaced whenever the effective token changes: every client grant issued
// before the change carries the old ID and stays revoked for good, even when
// the settings are later set back to a value that was valid once. Digest
// identifies the token the ID was issued for, without copying the token into
// a second record.
type mcpTokenEpoch struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

// mcpTokenDigest identifies a token without repeating it.
func mcpTokenDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// readMCPTokenEpoch reads the stored epoch. A missing or unreadable record
// reads as the zero epoch, whose empty ID no grant carries and no token
// matches.
func readMCPTokenEpoch(db *store.Store) mcpTokenEpoch {
	value, _, err := db.Setting(mcpTokenEpochSetting)
	if err != nil {
		return mcpTokenEpoch{}
	}
	var epoch mcpTokenEpoch
	if json.Unmarshal([]byte(value), &epoch) != nil {
		return mcpTokenEpoch{}
	}
	return epoch
}

// ensureMCPTokenEpoch returns the epoch of the master token in effect,
// replacing it when the token is no longer the one it was issued for. The
// replacement revokes every grant that carries the ID it supersedes.
func ensureMCPTokenEpoch(db *store.Store, token string) (mcpTokenEpoch, error) {
	digest := mcpTokenDigest(token)
	epoch := readMCPTokenEpoch(db)
	if epoch.ID != "" && epoch.Digest == digest {
		return epoch, nil
	}
	epoch = mcpTokenEpoch{ID: mcp.GenerateToken(), Digest: digest}
	record, err := json.Marshal(epoch)
	if err != nil {
		return mcpTokenEpoch{}, err
	}
	if err := db.SetSetting(mcpTokenEpochSetting, string(record)); err != nil {
		return mcpTokenEpoch{}, err
	}
	return epoch, nil
}

// mcpTokenRune limits custom tokens to the RFC 6750 b64token alphabet. Besides
// matching how bearer tokens are conventionally written, these characters need
// no shell escaping in the exported Claude Code and CodeBuddy commands.
func mcpTokenRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		strings.ContainsRune("-._~+/=", r)
}

// parseMCPToken validates a user-supplied bearer token. An empty token means
// automatic generation; otherwise it must satisfy the MCP server's rules.
func parseMCPToken(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if len(value) < mcp.MinTokenLen {
		return "", fmt.Errorf("MCP token must be at least %d characters", mcp.MinTokenLen)
	}
	for _, r := range value {
		if !mcpTokenRune(r) {
			return "", errors.New("MCP token may only contain letters, digits, and - . _ ~ + / =")
		}
	}
	return value, nil
}

func parseMCPListenHost(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	ip := net.ParseIP(value)
	if ip == nil {
		return "", fmt.Errorf("MCP listen address must be empty or a valid IP address")
	}
	if ip.String() == defaultForwardBindAddress {
		return "", nil
	}
	return ip.String(), nil
}

func mcpEffectiveListenHost(host string) string {
	if host == "" {
		return defaultForwardBindAddress
	}
	return host
}

func mcpListenHostExposed(host string) bool {
	ip := net.ParseIP(mcpEffectiveListenHost(host))
	return ip != nil && !ip.IsLoopback()
}

func parseMCPFixedPort(value string) (int, error) {
	if value == "" {
		return 0, nil
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("MCP port must be empty or between 1 and 65535")
	}
	return port, nil
}

func mcpModeFromSetting(value string) gate.Mode {
	switch value {
	case "ask":
		return gate.ModeAsk
	case "allow-all":
		return gate.ModeAllowAll
	default:
		return gate.ModeObserve
	}
}

// catalog is what the server offers at an access level: the note library
// can be edited only with full access.
func (hub *AIHub) catalog(mode gate.Mode) []tools.Spec {
	catalog := append(tools.All(), tools.ExternalNotes(mode == gate.ModeAllowAll)...)
	for i := range catalog {
		spec := &catalog[i]
		switch spec.Name {
		case tools.NameSFTPList, tools.NameSFTPRead, tools.NameSFTPWrite, tools.NameSFTPRemove:
			spec.Description = strings.Replace(spec.Description, "over SFTP", "over SFTP or FTP/FTPS", 1)
			spec.Schema = json.RawMessage(strings.Replace(string(spec.Schema), "Session id from list_sessions.", "Session id from list_sessions or an FTP/FTPS host id from list_hosts.", 1))
		}
	}
	catalog = append(catalog, tools.SettingsSpecs(mode != gate.ModeObserve)...)
	catalog = append(catalog, desktopHostTools()...)
	catalog = append(catalog, tools.ForwardSpecs()...)
	catalog = append(catalog, desktopForwardRuntimeTools()...)
	catalog = append(catalog, desktopLocalProxyTools()...)
	catalog = append(catalog, desktopSessionTools()...)
	catalog = append(catalog, desktopSerialTools()...)
	if mode == gate.ModeAllowAll {
		catalog = tools.AppendHostTerminals(catalog, true, true)
	}
	hub.mu.Lock()
	enabled, blocklist := hub.fileScope != nil, hub.blocklist.Enabled()
	hub.mu.Unlock()
	if blocklist {
		catalog = slices.DeleteFunc(catalog, func(spec tools.Spec) bool { return tools.IsRawTerminalTool(spec.Name) })
	}
	if enabled && mode != gate.ModeObserve {
		catalog = append(catalog, desktopSFTPTools()...)
	}
	return catalog
}

func (hub *AIHub) start(token string, mode gate.Mode, rememberedPort, fixedPort int, listenHost string) error {
	effectiveHost := mcpEffectiveListenHost(listenHost)
	exposed := mcpListenHostExposed(effectiveHost)
	clients := &httpAgentClients{hub: hub, master: token, active: make(map[string]*httpAgent)}
	server, err := mcp.New(mcp.Config{
		Token: token, ClientServer: clients.resolve, Dispatch: hub.dispatch, ServerName: "motty", Version: "1",
		CallTimeout: mcpCallTimeout, Tools: hub.catalog(mode),
		AllowRemote: exposed, MasterLoopbackOnly: exposed,
	})
	if err != nil {
		return err
	}
	listener, err := listenMCP(effectiveHost, rememberedPort, fixedPort)
	if err != nil {
		return err
	}
	clients.db, err = store.Open(hub.path)
	if err != nil {
		_ = listener.Close()
		_ = server.Shutdown(context.Background())
		return err
	}
	epoch, err := ensureMCPTokenEpoch(clients.db, token)
	if err != nil {
		_ = clients.db.Close()
		_ = listener.Close()
		_ = server.Shutdown(context.Background())
		return err
	}
	clients.epoch = epoch.ID
	tcpAddr := listener.Addr().(*net.TCPAddr)
	_ = clients.db.SetSetting("ai.mcp.port", strconv.Itoa(tcpAddr.Port))
	bindIP := net.ParseIP(effectiveHost)
	if bindIP == nil {
		bindIP = tcpAddr.IP
	}
	bindAddr := &net.TCPAddr{IP: bindIP, Port: tcpAddr.Port}
	address := mcpLocalEndpointURL(bindAddr)
	remoteAddress := ""
	if exposed {
		remoteAddress = mcpRemoteEndpointURL(bindAddr)
	}
	done := make(chan struct{})
	calls, endCalls := context.WithCancel(hub.lifetime)
	hub.mu.Lock()
	hub.server, hub.done, hub.addr, hub.remoteAddr, hub.token, hub.port, hub.listenHost, hub.startErr, hub.mode =
		server, done, address, remoteAddress, token, tcpAddr.Port, effectiveHost, "", mode
	hub.calls, hub.endCalls = calls, endCalls
	hub.clients = clients
	hub.mu.Unlock()
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	return nil
}

// mcpLocalEndpointURL returns the endpoint URL for local desktop master-token
// clients. Wildcard binds resolve to loopback so same-machine clients keep
// matching MasterLoopbackOnly. Explicit non-loopback single-NIC binds have no
// loopback listener and cannot accept the master token, so they return "".
func mcpLocalEndpointURL(addr *net.TCPAddr) string {
	if addr.IP == nil {
		return "http://" + net.JoinHostPort(defaultForwardBindAddress, strconv.Itoa(addr.Port)) + mcp.Path
	}
	if addr.IP.IsUnspecified() {
		host := defaultForwardBindAddress
		if addr.IP.To4() == nil {
			host = "::1"
		}
		return "http://" + net.JoinHostPort(host, strconv.Itoa(addr.Port)) + mcp.Path
	}
	if !addr.IP.IsLoopback() {
		return ""
	}
	return "http://" + net.JoinHostPort(addr.IP.String(), strconv.Itoa(addr.Port)) + mcp.Path
}

// mcpRemoteEndpointURL returns the non-loopback endpoint URL shown separately
// for remote named clients.
func mcpRemoteEndpointURL(addr *net.TCPAddr) string {
	host := mcpRemoteHost(addr.IP, localInterfaceIPs)
	return "http://" + net.JoinHostPort(host, strconv.Itoa(addr.Port)) + mcp.Path
}

func mcpRemoteHost(ip net.IP, ifaceIPs func() []net.IP) string {
	if ip != nil && !ip.IsUnspecified() {
		return ip.String()
	}
	isIPv6Wildcard := ip != nil && ip.To4() == nil
	var ips []net.IP
	if ifaceIPs != nil {
		ips = ifaceIPs()
	}
	if preferred := preferredLANIPv4(ips); preferred != "" {
		return preferred
	}
	if isIPv6Wildcard {
		if preferred := preferredLANIPv6(ips); preferred != "" {
			return preferred
		}
		return "::1"
	}
	return defaultForwardBindAddress
}

func isVirtualInterfaceName(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range []string{
		"docker", "br-", "veth", "virbr", "vmnet", "vboxnet",
		"bridge", "awdl", "llw", "cni", "flannel", "podman",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func localInterfaceIPs() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 ||
			iface.Flags&net.FlagLoopback != 0 ||
			iface.Flags&net.FlagPointToPoint != 0 ||
			isVirtualInterfaceName(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			switch v := addr.(type) {
			case *net.IPNet:
				ips = append(ips, v.IP)
			case *net.IPAddr:
				ips = append(ips, v.IP)
			}
		}
	}
	return ips
}

func preferredLANIPv4(ips []net.IP) string {
	var fallback string
	for _, ip := range ips {
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsUnspecified() || ip4.IsLinkLocalUnicast() {
			continue
		}
		if ip4.IsPrivate() {
			return ip4.String()
		}
		if fallback == "" {
			fallback = ip4.String()
		}
	}
	return fallback
}

func preferredLANIPv6(ips []net.IP) string {
	var fallback string
	for _, ip := range ips {
		if ip == nil || ip.To4() != nil || ip.IsLoopback() || ip.IsUnspecified() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
			continue
		}
		if ip.IsPrivate() {
			return ip.String()
		}
		if fallback == "" {
			fallback = ip.String()
		}
	}
	return fallback
}

// listenMCP binds the configured port exactly, or tries the automatic
// preferences in order when no fixed port was selected.
func listenMCP(listenHost string, remembered, fixed int) (net.Listener, error) {
	host := mcpEffectiveListenHost(listenHost)
	exposed := mcpListenHostExposed(host)
	listen := func(port int) (net.Listener, error) {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		if exposed {
			return mcp.ListenOn(addr, true)
		}
		return mcp.Listen(addr)
	}
	if fixed != 0 {
		return listen(fixed)
	}
	var err error
	for _, port := range mcpHTTPPorts(remembered) {
		var listener net.Listener
		listener, err = listen(port)
		if err == nil {
			return listener, nil
		}
	}
	return nil, err
}

// mcpHTTPPorts lists the ports to try in order: the remembered one when it is a
// usable port, the default every copy of the application shares, and 0 for
// whatever the system offers. The default stays ahead of 0 so a port another
// program took moves the address to the shared one rather than away from it.
func mcpHTTPPorts(remembered int) []int {
	ports := make([]int, 0, 3)
	if remembered > 0 && remembered < 65536 {
		ports = append(ports, remembered)
	}
	if len(ports) == 0 || ports[0] != mcpDefaultPort {
		ports = append(ports, mcpDefaultPort)
	}
	return append(ports, 0)
}

func (hub *AIHub) stop() {
	hub.mu.Lock()
	server, done, clients := hub.server, hub.done, hub.clients
	hub.clients = nil
	hub.server, hub.done, hub.addr, hub.remoteAddr, hub.token, hub.port, hub.listenHost, hub.startErr = nil, nil, "", "", "", 0, "", ""
	windows := hub.endCallsLocked()
	hub.mu.Unlock()
	hub.stopEndedJobs(windows)
	if server == nil {
		hub.outputs.Clear()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
	<-done
	clients.close()
	hub.outputs.Clear()
}

// Close stops the server.
func (hub *AIHub) Close() {
	hub.cancel()
	hub.stop()
	hub.mu.Lock()
	watch := hub.notesWatch
	hub.notesWatch = nil
	hub.mu.Unlock()
	if watch != nil {
		watch.Close()
	}
	hub.publishEndpoint()
}

// setExternalNotes turns on the configuration-directory watch once full access
// to the standalone server has been enabled. It never turns it off: an edit the
// server started under full access can still land after the setting changes.
func (hub *AIHub) setExternalNotes(on bool) {
	if !on {
		return
	}
	hub.mu.Lock()
	hub.notesExternal = true
	hub.mu.Unlock()
	hub.maybeStartNotesWatch()
}

func (hub *AIHub) maybeStartNotesWatch() {
	hub.mu.Lock()
	if !hub.notesExternal || hub.notesWatch != nil || len(hub.windows) == 0 {
		hub.mu.Unlock()
		return
	}
	statePath := hub.windows[0].state.options.StatePath
	hub.mu.Unlock()
	if statePath == "" {
		return
	}
	// The wake callback only hands the news on: it runs on the watch's own
	// goroutine and must not block. The loop drains the pending names and checks
	// the store on its own goroutine.
	wake := make(chan struct{}, 1)
	// Do not hold the hub lock while opening the system watch: a change may
	// call the wake function from another goroutine as soon as it is registered.
	watch, err := app.WatchDirectory(filepath.Dir(statePath), func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	if err != nil {
		return
	}
	hub.mu.Lock()
	if hub.notesWatch != nil {
		hub.mu.Unlock()
		watch.Close()
		return
	}
	hub.notesWatch = watch
	hub.mu.Unlock()
	go hub.watchExternalChanges(watch, wake)
}

// watchExternalChanges reloads the windows after another process (mcp-serve)
// wrote the configuration store. The watch wakes once per burst and stays quiet
// until its pending names are drained, so every wake is drained before the store
// is read; without that, one earlier change would silence every later one.
func (hub *AIHub) watchExternalChanges(watch *app.DirectoryWatch, wake <-chan struct{}) {
	var names []string
	for {
		select {
		case <-hub.lifetime.Done():
			return
		case <-wake:
		}
		changes := watch.Changes(names[:0])
		names = changes.Names
		hub.externalChange()
	}
}

// externalChange runs on watchExternalChanges. data_version changes only for a
// commit by another connection, so the app's own writes do not reload anything;
// a new value means another process wrote the store.
func (hub *AIHub) externalChange() {
	hub.mu.Lock()
	state := (*State)(nil)
	if len(hub.windows) > 0 {
		state = hub.windows[0].state
	}
	hub.mu.Unlock()
	if state == nil {
		return
	}
	version, err := aiCall(state, hub.lifetime, func() (int64, error) {
		if !state.hasStore() {
			return 0, errAIClosed
		}
		return state.store().DataVersion()
	})
	if err != nil {
		return
	}
	hub.mu.Lock()
	// The first event after the watch opened is not compared with a baseline:
	// a writer may already have committed between opening the watch and reading
	// the first version. Reloading once is harmless; missing a write is not.
	changed := !hub.notesVersionSeen || version != hub.notesVersion
	hub.notesVersion, hub.notesVersionSeen = version, true
	hub.mu.Unlock()
	if changed {
		hub.reloadWindows()
	}
}

// reloadWindows applies the store's records to every window. It posts to each
// window's inbox because settings and drafts belong to the event-loop thread.
func (hub *AIHub) reloadWindows() {
	hub.mu.Lock()
	windows := append([]*hubWindow(nil), hub.windows...)
	hub.mu.Unlock()
	for _, window := range windows {
		window.state.aiPost(func(s *State) {
			if !s.hasStore() || s.callbacksClosed.Load() {
				return
			}
			if err := s.reloadSettings(); err != nil {
				if s.options.Log != nil {
					fmt.Fprintf(s.options.Log, "settings reload: %v\n", err)
				}
			}
			s.invalidateWindow()
		})
	}
}

func (hub *AIHub) publishEndpoint() {
	hub.mu.Lock()
	addr, remoteAddr, token, startErr := hub.addr, hub.remoteAddr, hub.token, hub.startErr
	windows := append([]*hubWindow(nil), hub.windows...)
	hub.mu.Unlock()
	for _, window := range windows {
		window.state.setMCPEndpoint(addr, remoteAddr, token, startErr)
	}
}

// setLevel applies a changed access level to the running server in place.
// Raising it disturbs nothing a client is doing. Lowering it ends the calls
// and the background jobs the higher level let through: a command that ran
// without approval must not keep running once the user took that away, as in
// the server that needs no window.
func (hub *AIHub) setLevel(mode gate.Mode) error {
	hub.mu.Lock()
	previous := hub.mode
	hub.mode = mode
	var windows []*hubWindow
	if agentModeRank(mode) < agentModeRank(previous) {
		windows = hub.endCallsLocked()
	}
	server, clients := hub.server, hub.clients
	hub.mu.Unlock()
	hub.stopEndedJobs(windows)
	clients.refresh()
	_, err := server.SetTools(hub.catalog(mode))
	return err
}

// endCallsLocked ends the calls of the level that was in force and starts
// those of the next. It returns the windows that may hold jobs the ended calls
// started, and none when the calls were ended already. The caller holds mu.
func (hub *AIHub) endCallsLocked() []*hubWindow {
	if hub.calls == nil || hub.calls.Err() != nil {
		return nil
	}
	hub.endCalls()
	hub.calls, hub.endCalls = context.WithCancel(hub.lifetime)
	return append([]*hubWindow(nil), hub.windows...)
}

// stopEndedJobs interrupts the running jobs the calls of an ended level
// started. It is posted because a job belongs to the window thread.
func (hub *AIHub) stopEndedJobs(windows []*hubWindow) {
	for _, window := range windows {
		window.state.aiPost(func(state *State) { state.stopEndedJobs() })
	}
}

// hubCallsKey carries the period of calls a call was admitted in, so the job
// it starts can be told from one another door started.
type hubCallsKey struct{}

// callEnded reports whether the call ctx belongs to has ended: by its caller,
// or by a level lowered while its work waited for the window.
func callEnded(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	calls, _ := ctx.Value(hubCallsKey{}).(context.Context)
	return calls != nil && calls.Err() != nil
}

// Both window and saved-host calls obey the application lock and HTTP level.
func (hub *AIHub) clientContext(ctx context.Context) (context.Context, context.CancelFunc) {
	hub.mu.Lock()
	locked := len(hub.windows) == 0 || hub.windows[0].state.appAccessBlocked()
	calls := hub.calls
	hub.mu.Unlock()
	if locked || calls == nil || calls.Err() != nil {
		return ctx, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(calls, cancel)
	return context.WithValue(ctx, hubCallsKey{}, calls), func() {
		stop()
		cancel()
	}
}

// dispatch checks the profile before serving even cached tool outputs.
func (hub *AIHub) dispatch(ctx context.Context, name string, raw []byte) gate.Result {
	ctx, cancel := hub.clientContext(ctx)
	if cancel == nil {
		return gate.Result{Text: errAppLocked.Error(), IsError: true, Denied: true}
	}
	defer cancel()
	if tools.IsRawTerminalTool(name) && hub.commandBlocklist().Enabled() {
		return gate.Result{Text: gate.ErrRawTerminalInputBlocked.Error(), IsError: true, Denied: true}
	}
	if privateHostTool(name, raw) {
		hub.mu.Lock()
		clients, mode := hub.clients, hub.mode
		hub.mu.Unlock()
		if clients == nil || mode != gate.ModeAllowAll {
			return gate.Result{Text: errAgentNotOffered.Error(), IsError: true, Denied: true}
		}
		return clients.runPrivateTerminal(ctx, name, raw)
	}
	if name == mcpHostUpdate || name == mcpTerminalOpen {
		return hub.runDesktopHostTool(ctx, name, raw)
	}
	if isDesktopForwardTool(name) {
		return hub.runDesktopForwardTool(ctx, name, raw)
	}
	if isDesktopLocalProxyTool(name) {
		return hub.runDesktopLocalProxyTool(ctx, name, raw)
	}
	if name == mcpSessionReconnect || name == mcpSessionClose || name == mcpTerminalDuplicate {
		return hub.runDesktopSessionTool(ctx, name, raw)
	}
	if name == mcpSerialClose || name == mcpSerialReopen {
		return hub.runDesktopSerialTool(ctx, name, raw)
	}
	if isDesktopSFTPTool(name) {
		return hub.runDesktopSFTPTool(ctx, name, raw)
	}
	access := hub.gate()
	switch name {
	case tools.NameSFTPList, tools.NameSFTPRead, tools.NameSFTPWrite, tools.NameSFTPRemove:
		var args struct{ Session string }
		if json.Unmarshal(raw, &args) == nil && savedFileHandle(args.Session) {
			target, err := hub.desktopFTPTarget(ctx, args.Session)
			if err != nil {
				return desktopHostFailure(err)
			}
			access.Backend = target.ftp
			access.Approver = func(ctx context.Context, req gate.Request) (bool, string, error) {
				req.Session, req.SessionLabel = "", target.title
				ok, typed, err := hub.approve(ctx, req)
				if err == nil && ok {
					current, checkErr := hub.desktopFTPTarget(ctx, args.Session)
					if checkErr != nil || !target.same(current) {
						return false, "", errAgentNoHost
					}
				}
				return ok, typed, err
			}
			return target.ftp.backend.audited(access, target.ftp.backend.auditLog)(ctx, name, raw)
		}
	}
	if name == tools.NameSettingsSearch || name == tools.NameSettingsSet {
		window, _, err := hub.resolve(ctx, "")
		if err != nil {
			return gate.Result{Text: "no settings window", IsError: true, Denied: true}
		}
		access.Settings = desktopSettings(window.state, nil, window, access.Mode != gate.ModeObserve, true)
	}
	return access.Run(ctx, name, raw)
}

// gate is the Gate for the next request: the hub's backend over all windows, an
// external caller's limits, and questions shown in a window.
func (hub *AIHub) gate() gate.Gate {
	hub.mu.Lock()
	mode := hub.mode
	hub.mu.Unlock()
	return gate.Gate{
		Backend:                 hubBackend{hub},
		CommandBlocklist:        hub.commandBlocklist,
		Outputs:                 &hub.outputs,
		Consent:                 &hub.consent,
		Policy:                  risk.Policy{Enabled: true, AutoUpTo: risk.Low},
		Mode:                    mode,
		Approver:                hub.approve,
		NotesEnabled:            true,
		NotesWriteFullAccess:    true,
		SessionReconnectEnabled: true,
	}
}

func (hub *AIHub) commandBlocklist() gate.CommandBlocklist {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.blocklist
}

// approve shows a question in the window the call is about.
func (hub *AIHub) approve(ctx context.Context, request gate.Request) (bool, string, error) {
	window, _, err := hub.resolve(ctx, request.Session)
	if err != nil {
		return false, "", err
	}
	return window.approve(ctx, request)
}

// handle names a session across windows: "w2:5" is session 5 of window 2.
func hubHandle(window int, local string) string { return fmt.Sprintf("w%d:%s", window, local) }

// desktopMCPSessionID names the session as the desktop MCP server lists it.
// The cache follows both IDs because tearing off a tab can change either.
func (state *State) desktopMCPSessionID(session *Session) string {
	window := state.ai.desktopMCPWindowID
	if window == 0 || session == nil || session.term == nil {
		return ""
	}
	if session.mcpWindowID != window || session.mcpLocalID != session.ID {
		session.mcpWindowID, session.mcpLocalID = window, session.ID
		session.mcpID = hubHandle(window, sessionHandle(session.ID))
	}
	return session.mcpID
}

// resolve finds the window and window-local handle a hub handle refers to. ""
// is the window with the active ready session, else the first window.
func (hub *AIHub) resolve(ctx context.Context, handle string) (*hubWindow, string, error) {
	hub.mu.Lock()
	windows := append([]*hubWindow(nil), hub.windows...)
	hub.mu.Unlock()
	if len(windows) == 0 {
		return nil, "", errNoSession
	}
	if handle == "" {
		if window := hub.readyWindow(ctx, windows); window != nil {
			return window, "", nil
		}
		return windows[0], "", nil
	}
	rest, ok := strings.CutPrefix(handle, "w")
	prefix, local, found := strings.Cut(rest, ":")
	if !ok || !found {
		return nil, "", errNoSession
	}
	id, err := strconv.Atoi(prefix)
	if err != nil {
		return nil, "", errNoSession
	}
	for _, window := range windows {
		if window.id == id {
			return window, local, nil
		}
	}
	return nil, "", errNoSession
}

// readyWindow is the window whose active session has an open shell, or else
// the first with any ready session.
func (hub *AIHub) readyWindow(ctx context.Context, windows []*hubWindow) *hubWindow {
	var fallback *hubWindow
	for _, window := range windows {
		sessions, err := window.state.ai.backend.Sessions(ctx)
		if err != nil {
			continue
		}
		for _, session := range sessions {
			if session.Ready && session.Active {
				return window
			}
			if session.Ready && fallback == nil {
				fallback = window
			}
		}
	}
	return fallback
}

// hubBackend is gate.Backend over every window.
type hubBackend struct{ hub *AIHub }

var _ gate.Backend = hubBackend{}

func (b hubBackend) Sessions(ctx context.Context) ([]gate.SessionInfo, error) {
	b.hub.mu.Lock()
	windows := append([]*hubWindow(nil), b.hub.windows...)
	b.hub.mu.Unlock()
	var all []gate.SessionInfo
	for _, window := range windows {
		sessions, err := window.state.ai.backend.Sessions(ctx)
		if err != nil {
			continue
		}
		for _, session := range sessions {
			session.ID = hubHandle(window.id, session.ID)
			session.Address = mcpDisplayAddress(session.Address)
			all = append(all, session)
		}
	}
	return all, nil
}

func (b hubBackend) Hosts(ctx context.Context) ([]gate.HostInfo, error) {
	b.hub.mu.Lock()
	windows := append([]*hubWindow(nil), b.hub.windows...)
	b.hub.mu.Unlock()
	var hosts []gate.HostInfo
	seen := make(map[string]bool)
	for _, window := range windows {
		listed, err := aiCall(window.state, ctx, func() ([]gate.HostInfo, error) {
			var result []gate.HostInfo
			for _, host := range window.state.agentHostList() {
				result = append(result, gate.HostInfo{
					ID: host.CatalogID, Title: host.agentTitle(),
					Address: mcpDisplayAddress(window.state.login(host) + "@" + host.Address + ":" + strconv.Itoa(int(host.Port))),
					Group:   normalizeHostGroupPath(host.Group),
				})
			}
			return result, nil
		})
		if err != nil {
			return nil, err
		}
		for _, host := range listed {
			if !seen[host.ID] {
				hosts = append(hosts, host)
				seen[host.ID] = true
			}
		}
	}
	return hosts, nil
}

// QueryNote and EditNote serve the note library through one of the windows, so
// an open editor's drafts and conflicts are respected. Notes are library-wide;
// the window only decides which thread performs the call.
func (b hubBackend) QueryNote(ctx context.Context, a tools.NoteQueryArgs) (string, error) {
	window, _, err := b.hub.resolve(ctx, "")
	if err != nil {
		return "", err
	}
	return aiCall(window.state, ctx, func() (string, error) { return window.state.aiQueryNote(a) })
}

func (b hubBackend) EditNote(ctx context.Context, a tools.NoteEditArgs) (string, error) {
	window, _, err := b.hub.resolve(ctx, "")
	if err != nil {
		return "", err
	}
	var label string
	value, callErr := aiCall(window.state, ctx, func() (string, error) {
		label = window.state.noteText("Notes", "笔记", "Заметки")
		return window.state.aiEditNote(a)
	})
	b.hub.auditNoteEdit(a, label, callErr)
	return value, callErr
}

// auditNoteEdit records an external edit in the same activity log the
// standalone server uses; the note body is never part of the summary.
func (hub *AIHub) auditNoteEdit(a tools.NoteEditArgs, label string, err error) {
	db, openErr := store.Open(hub.path)
	if openErr != nil {
		return
	}
	defer db.Close()
	outcome := store.AuditOK
	if err != nil {
		outcome = store.AuditFailed
	}
	summary := a.Action
	if a.ID != "" {
		summary += " " + a.ID
	}
	if a.Title != nil {
		summary += " " + *a.Title
	}
	if a.Name != nil {
		summary += " " + *a.Name
	}
	if label == "" {
		label = "notes"
	}
	_ = db.RecordAudit(store.AuditEntry{Tool: tools.NameNoteEdit, HostLabel: label, Summary: summary, Outcome: outcome})
}

// target resolves a handle to a window's backend and the local handle.
func (b hubBackend) target(ctx context.Context, handle string) (*aiBackend, string, error) {
	window, local, err := b.hub.resolve(ctx, handle)
	if err != nil {
		return nil, "", err
	}
	return window.state.ai.backend, local, nil
}

func (b hubBackend) DesktopScreenshot(ctx context.Context, args tools.DesktopScreenshotArgs) (gate.DesktopCapture, error) {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return gate.DesktopCapture{}, err
	}
	args.Session = local
	return backend.DesktopScreenshot(ctx, args)
}

func (b hubBackend) DesktopAct(ctx context.Context, args tools.DesktopActArgs) (gate.DesktopActResult, error) {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return gate.DesktopActResult{}, err
	}
	args.Session = local
	return backend.DesktopAct(ctx, args)
}

func (b hubBackend) ReadTerminal(ctx context.Context, args tools.TerminalReadArgs) (string, error) {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return "", err
	}
	args.Session = local
	return backend.ReadTerminal(ctx, args)
}

func (b hubBackend) wrapEndedShellErr(ctx context.Context, handle string, err error) error {
	if !errors.Is(err, errNoShell) {
		return err
	}
	window, local, resolveErr := b.hub.resolve(ctx, handle)
	if resolveErr != nil {
		return err
	}
	state := window.state
	advice, callErr := aiCall(state, ctx, func() (string, error) {
		session, sessionErr := state.aiSession(local)
		if sessionErr != nil || !state.canReconnect(session) ||
			session.containerCommand != "" || !session.host.isSSH() || session.host.mosh() || session.host.et() {
			return "", nil
		}
		id := session.savedCatalogID()
		if _, authErr := state.desktopMCPHost(id); authErr == nil {
			return "The session has ended; call session_reconnect with this session_id (or terminal_open with an authorized host_id from list_hosts) before running another command", nil
		}
		if state.savedPlainSSHHost(id) {
			return "The session has ended; enable \"Allow MCP agents to connect to this host\" in the host's settings in Motty to allow session_reconnect, or ask the user to reconnect", nil
		}
		return "The session has ended; ask the user to reconnect in Motty", nil
	})
	if callErr != nil || advice == "" {
		return err
	}
	return fmt.Errorf("%w. %s", err, advice)
}

func (b hubBackend) Exec(ctx context.Context, args tools.TerminalExecArgs) (gate.ExecResult, error) {
	handle := args.Session
	backend, local, err := b.target(ctx, handle)
	if err != nil {
		return gate.ExecResult{}, err
	}
	args.Session = local
	result, err := backend.Exec(ctx, args)
	if err == errPromptNotReady || err == errExecBusy {
		err = fmt.Errorf("%w. Do not reconnect or retry while busy. Wait for a clean prompt and check terminal_ready in list_sessions. If the command is independent of this shell, choose an idle session on the same host or use terminal_open with an authorized host_id from list_hosts", err)
	} else if errors.Is(err, errNoShell) {
		err = b.wrapEndedShellErr(ctx, handle, err)
	}
	return result, err
}

func (b hubBackend) Send(ctx context.Context, args tools.TerminalSendArgs) (int, error) {
	_, write, err := b.PrepareSend(ctx, args)
	if err != nil {
		return 0, err
	}
	return write()
}

func (b hubBackend) JobStart(ctx context.Context, args tools.TerminalStartArgs) (gate.JobStatus, error) {
	handle := args.Session
	window, local, err := b.hub.resolve(ctx, handle)
	if err != nil {
		return gate.JobStatus{}, err
	}
	args.Session = local
	status, err := window.state.ai.backend.JobStart(ctx, args)
	if err != nil {
		return gate.JobStatus{}, b.wrapEndedShellErr(ctx, handle, err)
	}
	return hubJob(window.id, status), nil
}

// hubJob names a job and its session across windows, like hubHandle.
func hubJob(window int, status gate.JobStatus) gate.JobStatus {
	status.ID = hubHandle(window, status.ID)
	status.Session = hubHandle(window, status.Session)
	return status
}

// jobWindow finds the window a hub job id ("w2:<id>") belongs to.
func (b hubBackend) jobWindow(ctx context.Context, id string) (*hubWindow, string, error) {
	window, local, err := b.hub.resolve(ctx, id)
	if err != nil || local == "" {
		return nil, "", gate.ErrNoJob
	}
	return window, local, nil
}

func (b hubBackend) JobPoll(ctx context.Context, args tools.TerminalPollArgs) (gate.JobStatus, error) {
	window, local, err := b.jobWindow(ctx, args.JobID)
	if err != nil {
		return gate.JobStatus{}, err
	}
	args.JobID = local
	status, err := window.state.ai.backend.JobPoll(ctx, args)
	if err != nil {
		return gate.JobStatus{}, err
	}
	return hubJob(window.id, status), nil
}

func (b hubBackend) JobStop(ctx context.Context, args tools.TerminalStopArgs) (gate.JobStatus, error) {
	window, local, err := b.jobWindow(ctx, args.JobID)
	if err != nil {
		return gate.JobStatus{}, err
	}
	args.JobID = local
	status, err := window.state.ai.backend.JobStop(ctx, args)
	if err != nil {
		return gate.JobStatus{}, err
	}
	return hubJob(window.id, status), nil
}

func (b hubBackend) ListDir(ctx context.Context, args tools.SFTPListArgs) ([]gate.FileEntry, error) {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return nil, err
	}
	args.Session = local
	return backend.ListDir(ctx, args)
}

func (b hubBackend) ReadFile(ctx context.Context, args tools.SFTPReadArgs) (string, bool, error) {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return "", false, err
	}
	args.Session = local
	return backend.ReadFile(ctx, args)
}

func (b hubBackend) WriteFile(ctx context.Context, args tools.SFTPWriteArgs) error {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return err
	}
	args.Session = local
	return backend.WriteFile(ctx, args)
}

func (b hubBackend) Remove(ctx context.Context, args tools.SFTPRemoveArgs) error {
	backend, local, err := b.target(ctx, args.Session)
	if err != nil {
		return err
	}
	args.Session = local
	return backend.Remove(ctx, args)
}
