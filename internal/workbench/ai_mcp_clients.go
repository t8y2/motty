package workbench

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/vault"

	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

const httpClientPrefix = "ai.mcp.http.client."

// Parentheses cannot occur in a named grant.
const desktopHTTPClient = "(desktop)"

var httpClientName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type httpGrant struct {
	Hosts          []string `json:"hosts,omitempty"`
	AllHosts       bool     `json:"all_hosts,omitempty"`
	Tools          []string `json:"tools,omitempty"`
	Access         string   `json:"access"`
	AllowShell     bool     `json:"shell,omitempty"`
	AllowSudo      bool     `json:"sudo,omitempty"`
	SudoNoPassword bool     `json:"nopasswd,omitempty"`
	Verifier       []byte   `json:"verifier"`
}

// HTTPClientGrant is the public description used when issuing a named HTTP
// client. The verifier and token are deliberately absent: callers only receive
// the token returned by IssueHTTPClient once.
type HTTPClientGrant struct {
	AllHosts       bool
	HostIDs        []string
	Access         string
	AllowedTools   []string
	AllowShell     bool
	AllowSudo      bool
	SudoNoPassword bool
}

// HTTPClientInfo is safe to show in settings and diagnostics. It contains
// grant metadata only, never a token or verifier.
type HTTPClientInfo struct {
	Name           string
	AllHosts       bool
	HostIDs        []string
	Access         string
	AllowedTools   []string
	AllowShell     bool
	AllowSudo      bool
	SudoNoPassword bool
}

// HTTPClientIssue is the one-time result of issuing a named HTTP client.
type HTTPClientIssue struct {
	Info  HTTPClientInfo
	Token string
}

func (state *State) httpClientOptions() AgentOptions {
	options := state.options
	if hub := state.ai.desktopMCPHub; hub != nil {
		hub.mu.Lock()
		aiPath := hub.path
		hub.mu.Unlock()
		options.AIStorePath = aiPath
	}
	return AgentOptions{
		KnownHostsPath: options.KnownHostsPath, StatePath: options.StatePath,
		AIDatabasePath: options.AIStorePath, Keystore: options.Keystore,
	}.withDefaults()
}

// ListHTTPClients lists named clients for this window's current profile.
func (state *State) ListHTTPClients() ([]HTTPClientInfo, error) {
	return ListHTTPClients(state.httpClientOptions())
}

// IssueHTTPClient signs a named client for this window's current profile.
func (state *State) IssueHTTPClient(name string, grant HTTPClientGrant) (HTTPClientIssue, error) {
	if hub := state.ai.desktopMCPHub; hub != nil {
		return hub.IssueHTTPClient(name, grant)
	}
	return IssueHTTPClient(state.httpClientOptions(), name, grant)
}

// RevokeHTTPClient revokes a named client in this window's current profile.
func (state *State) RevokeHTTPClient(name string) error {
	if hub := state.ai.desktopMCPHub; hub != nil {
		return hub.RevokeHTTPClient(name)
	}
	return RevokeHTTPClient(state.httpClientOptions(), name)
}

// ListHTTPClients exposes named-client metadata through the running hub's
// profile, without exposing credentials.
func (hub *AIHub) ListHTTPClients() ([]HTTPClientInfo, error) {
	return ListHTTPClients(hub.clientOptions())
}

func (hub *AIHub) clientOptions() AgentOptions {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	options := AgentOptions{AIDatabasePath: hub.path}
	if len(hub.windows) > 0 && hub.windows[0].state != nil {
		state := hub.windows[0].state
		options.KnownHostsPath, options.StatePath = state.options.KnownHostsPath, state.options.StatePath
		options.Keystore = state.options.Keystore
	}
	return options.withDefaults()
}

// IssueHTTPClient signs a named client in the hub's current profile.
func (hub *AIHub) IssueHTTPClient(name string, grant HTTPClientGrant) (HTTPClientIssue, error) {
	issue, err := IssueHTTPClient(hub.clientOptions(), name, grant)
	if err != nil {
		return HTTPClientIssue{}, err
	}
	hub.mu.Lock()
	clients := hub.clients
	hub.mu.Unlock()
	if clients != nil {
		clients.revoke(name)
	}
	return issue, nil
}

// RevokeHTTPClient revokes a named client in the hub's current profile.
func (hub *AIHub) RevokeHTTPClient(name string) error {
	if err := RevokeHTTPClient(hub.clientOptions(), name); err != nil {
		return err
	}
	hub.mu.Lock()
	clients := hub.clients
	hub.mu.Unlock()
	if clients != nil {
		clients.revoke(name)
	}
	return nil
}

func (state *State) refreshHTTPClients() {
	clients, err := state.ListHTTPClients()
	if err != nil {
		state.ai.cfg.httpClientError = state.aiScrub(err.Error(), "")
		state.ai.cfg.httpClientsLoaded = true
		return
	}
	state.ai.cfg.httpClientError = ""
	state.ai.cfg.httpClients, state.ai.cfg.httpClientsLoaded = clients, true
}

func (state *State) httpClientHostChoices() []Host {
	choices := make([]Host, 0, len(state.hosts))
	for _, host := range state.hosts {
		if host.isSSH() && state.agentHosts[host.CatalogID] {
			choices = append(choices, host)
		}
	}
	return choices
}

func (state *State) httpClientHostSummary(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		if host, ok := state.hostByCatalogID(id); ok {
			labels = append(labels, host.Label)
		} else {
			labels = append(labels, id)
		}
	}
	return strings.Join(labels, ", ")
}

func (state *State) openHTTPClientDialog(name string) {
	cfg := &state.ai.cfg
	cfg.httpClientError = ""
	cfg.httpClientEditName = name
	cfg.httpClientHostIDs = nil
	cfg.httpClientScope, cfg.httpClientAccess = 0, AgentModeReadOnly
	if name == "" {
		cfg.httpClientScope = 1
		for _, host := range state.httpClientHostChoices() {
			cfg.httpClientHostIDs = append(cfg.httpClientHostIDs, host.CatalogID)
		}
	}
	cfg.httpClientAllowShell, cfg.httpClientAllowSudo, cfg.httpClientSudoNoPassword = false, false, false
	if name != "" {
		for _, client := range cfg.httpClients {
			if client.Name == name {
				cfg.httpClientScope = 1
				if client.AllHosts {
					cfg.httpClientScope = 0
				} else {
					available := make(map[string]bool)
					for _, host := range state.httpClientHostChoices() {
						available[host.CatalogID] = true
					}
					for _, id := range client.HostIDs {
						if available[id] {
							cfg.httpClientHostIDs = append(cfg.httpClientHostIDs, id)
						}
					}
				}
				cfg.httpClientAccess = client.Access
				cfg.httpClientAllowShell, cfg.httpClientAllowSudo = client.AllowShell, client.AllowSudo
				cfg.httpClientSudoNoPassword = client.SudoNoPassword
				break
			}
		}
	}
	cfg.httpClientName = text.Editor{}
	cfg.httpClientName.Restrict(func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
	}, 64)
	cfg.httpClientName.Insert(name)
	cfg.httpClientNameField = ui.Field{}
	cfg.httpClientNameBound = false
	cfg.httpClientTools = text.Editor{}
	cfg.httpClientTools.Restrict(printableLine, 2000)
	cfg.httpClientToolsField = ui.Field{}
	cfg.httpClientToolsBound = false
	for _, client := range cfg.httpClients {
		if client.Name == name {
			cfg.httpClientTools.Insert(strings.Join(client.AllowedTools, ", "))
			break
		}
	}
	cfg.dialog = aiDialogHTTPClient
}

func (state *State) issueHTTPClientFromDialog() {
	cfg := &state.ai.cfg
	name := strings.TrimSpace(cfg.httpClientName.String())
	ids := slices.Clone(cfg.httpClientHostIDs)
	if cfg.httpClientScope != 0 {
		if len(ids) == 0 {
			cfg.httpClientError = state.messages.AISettings.MCPNamedClientInvalid
			return
		}
	}
	grant := HTTPClientGrant{
		AllHosts: cfg.httpClientScope == 0, HostIDs: ids, Access: cfg.httpClientAccess,
		AllowedTools: httpClientAllowedTools(cfg.httpClientTools.String()),
		AllowShell:   cfg.httpClientAllowShell, AllowSudo: cfg.httpClientAllowSudo,
		SudoNoPassword: cfg.httpClientSudoNoPassword,
	}
	if grant.AllHosts {
		grant.HostIDs = nil
	}
	issue, err := state.IssueHTTPClient(name, grant)
	if err != nil {
		if strings.TrimSpace(name) == "" || cfg.httpClientScope != 0 && len(ids) == 0 {
			cfg.httpClientError = state.messages.AISettings.MCPNamedClientInvalid
		} else {
			cfg.httpClientError = state.aiScrub(err.Error(), "")
		}
		return
	}
	cfg.httpClientsLoaded = false
	cfg.httpClientToken, cfg.httpClientTokenName, cfg.httpClientTokenClient = issue.Token, name, issue.Info
	cfg.dialog = aiDialogHTTPClientToken
	state.refreshHTTPClients()
}

func (state *State) toggleHTTPClientHost(id string) {
	ids := state.ai.cfg.httpClientHostIDs
	if index := slices.Index(ids, id); index >= 0 {
		state.ai.cfg.httpClientHostIDs = slices.Delete(slices.Clone(ids), index, index+1)
		return
	}
	state.ai.cfg.httpClientHostIDs = append(slices.Clone(ids), id)
}

func httpClientAllowedTools(value string) []string {
	seen := make(map[string]bool)
	var names []string
	for _, name := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func (state *State) revokeHTTPClient(name string) {
	if err := state.RevokeHTTPClient(name); err != nil {
		state.ai.cfg.httpClientError = state.aiScrub(err.Error(), "")
		return
	}
	state.ai.cfg.httpClientError = ""
	state.ai.cfg.httpClientsLoaded = false
	state.refreshHTTPClients()
}

// Binding each grant to the desktop token makes Reset revoke all derived tokens.
func httpVerifier(master, token string) []byte {
	mac := hmac.New(sha256.New, []byte(master))
	mac.Write([]byte(token))
	return mac.Sum(nil)
}

func httpClientInfo(name string, grant httpGrant) HTTPClientInfo {
	return HTTPClientInfo{
		Name: name, AllHosts: grant.AllHosts, HostIDs: slices.Clone(grant.Hosts),
		Access: grant.Access, AllowedTools: slices.Clone(grant.Tools),
		AllowShell: grant.AllowShell, AllowSudo: grant.AllowSudo,
		SudoNoPassword: grant.SudoNoPassword,
	}
}
func validateHTTPClientName(name string) error {
	if !httpClientName.MatchString(name) {
		return errors.New("HTTP client name must contain 1-64 letters, digits, underscores or hyphens")
	}
	return nil
}

func validateHTTPClientGrant(grant HTTPClientGrant) error {
	if grant.AllHosts && len(grant.HostIDs) > 0 {
		return errors.New("choose either all hosts or explicit host IDs, not both")
	}
	if !grant.AllHosts && len(grant.HostIDs) == 0 {
		return errors.New("a named HTTP client requires all hosts or at least one explicit host ID")
	}
	options := AgentOptions{
		AllHosts: grant.AllHosts, HostSelectors: slices.Clone(grant.HostIDs),
		AccessLimit: grant.Access, AllowedTools: slices.Clone(grant.AllowedTools),
		AllowShell: grant.AllowShell, AllowSudo: grant.AllowSudo,
		SudoNoPassword: grant.SudoNoPassword,
	}
	if options.AccessLimit == "" {
		options.AccessLimit = AgentModeReadOnly
	}
	return options.validateAccess()
}

// ListHTTPClients returns grant metadata for all named HTTP clients. It never
// returns the master token, a client token, or a verifier.
func ListHTTPClients(options AgentOptions) ([]HTTPClientInfo, error) {
	options = options.withDefaults()
	db, err := store.Open(options.AIDatabasePath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return listHTTPClientsFromStore(db)
}

func listHTTPClientsFromStore(db *store.Store) ([]HTTPClientInfo, error) {
	values, err := db.SettingsWithPrefix(httpClientPrefix)
	if err != nil {
		return nil, err
	}
	clients := make([]HTTPClientInfo, 0, len(values))
	for key, record := range values {
		name := strings.TrimPrefix(key, httpClientPrefix)
		if record == "" || !httpClientName.MatchString(name) {
			continue
		}
		var grant httpGrant
		if err := json.Unmarshal([]byte(record), &grant); err != nil {
			continue
		}
		clients = append(clients, httpClientInfo(name, grant))
	}
	slices.SortFunc(clients, func(a, b HTTPClientInfo) int { return strings.Compare(a.Name, b.Name) })
	return clients, nil
}

// RevokeHTTPClient invalidates the named token and removes its stored grant.
func RevokeHTTPClient(options AgentOptions, name string) error {
	options = options.withDefaults()
	if err := validateHTTPClientName(name); err != nil {
		return err
	}
	db, err := store.Open(options.AIDatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.SetSetting(httpClientPrefix+name, "")
}

// IssueHTTPClient validates a grant against the current authorized-host
// catalog, stores only its verifier and metadata, and returns a fresh token.
// Reissuing the same name replaces the verifier and therefore invalidates the
// previous token immediately.
func IssueHTTPClient(options AgentOptions, name string, grant HTTPClientGrant) (HTTPClientIssue, error) {
	options = options.withDefaults()
	if err := validateHTTPClientName(name); err != nil {
		return HTTPClientIssue{}, err
	}
	if err := validateHTTPClientGrant(grant); err != nil {
		return HTTPClientIssue{}, err
	}
	db, err := store.Open(options.AIDatabasePath)
	if err != nil {
		return HTTPClientIssue{}, err
	}
	defer db.Close()
	enabled, _, err := db.Setting("ai.mcp.enabled")
	if err != nil {
		return HTTPClientIssue{}, err
	}
	if enabled != "on" {
		return HTTPClientIssue{}, errors.New("enable desktop HTTP MCP in Motty first")
	}
	master, _, err := db.Setting("ai.mcp.token")
	if err != nil {
		return HTTPClientIssue{}, err
	}
	if len(master) < mcp.MinTokenLen {
		return HTTPClientIssue{}, errors.New("enable desktop HTTP MCP in Motty first")
	}
	if grant.Access == "" {
		grant.Access = AgentModeReadOnly
	}
	options.httpClient = name
	options.AllHosts = grant.AllHosts
	options.HostSelectors = slices.Clone(grant.HostIDs)
	options.AccessLimit = grant.Access
	options.AllowedTools = slices.Clone(grant.AllowedTools)
	options.AllowShell, options.AllowSudo = grant.AllowShell, grant.AllowSudo
	options.SudoNoPassword = grant.SudoNoPassword
	options.TransferRoots = nil
	catalog, err := readAgentCatalog(options.StatePath)
	if err != nil {
		return HTTPClientIssue{}, err
	}
	b := newAgentBackend(catalog, options)
	defer b.Close()
	b.auditLog = db
	if !options.AllHosts {
		if err := b.limitToHosts(options.HostSelectors); err != nil {
			return HTTPClientIssue{}, err
		}
	}
	if err := b.refreshAccess(); err != nil {
		return HTTPClientIssue{}, err
	}
	if len(b.currentHosts()) == 0 {
		return HTTPClientIssue{}, errors.New("no SSH hosts are currently open to agents in Motty")
	}
	if err := b.validateTools(); err != nil {
		return HTTPClientIssue{}, err
	}
	token := name + "." + mcp.GenerateToken()
	stored := httpGrant{
		AllHosts: options.AllHosts, Access: options.AccessLimit,
		Tools: slices.Clone(options.AllowedTools), AllowShell: options.AllowShell,
		AllowSudo: options.AllowSudo, SudoNoPassword: options.SudoNoPassword,
		Verifier: httpVerifier(master, token),
	}
	if !stored.AllHosts {
		for id := range b.hostScope {
			stored.Hosts = append(stored.Hosts, id)
		}
		slices.Sort(stored.Hosts)
	}
	record, err := json.Marshal(stored)
	if err != nil {
		return HTTPClientIssue{}, err
	}
	if err := db.SetSetting(httpClientPrefix+name, string(record)); err != nil {
		return HTTPClientIssue{}, err
	}
	return HTTPClientIssue{Info: httpClientInfo(name, stored), Token: token}, nil
}

// ConfigureHTTPClient issues a token once, or revokes the current one by name.
// The local database stores the verifier and stable host IDs only.
func ConfigureHTTPClient(options AgentOptions, name string, revoke bool) (string, error) {
	if revoke {
		return "", RevokeHTTPClient(options, name)
	}
	if options.AllHosts && len(options.HostSelectors) > 0 {
		return "", errors.New("choose either --all-hosts or --host, not both")
	}
	if !options.AllHosts && len(options.HostSelectors) == 0 {
		return "", errors.New("--http-client requires --all-hosts or an explicit --host")
	}
	if len(options.TransferRoots) != 0 {
		return "", errors.New("choose the HTTP transfer directory in Motty settings")
	}
	issue, err := IssueHTTPClient(options, name, HTTPClientGrant{
		AllHosts: options.AllHosts, HostIDs: options.HostSelectors,
		Access: options.AccessLimit, AllowedTools: options.AllowedTools,
		AllowShell: options.AllowShell, AllowSudo: options.AllowSudo,
		SudoNoPassword: options.SudoNoPassword,
	})
	if err != nil {
		return "", err
	}
	return issue.Token, nil
}

// One desktop listener serves the window tools and an isolated server for each
// named grant. A token cannot resume another client's MCP session or job.
type httpAgentClients struct {
	hub     *AIHub
	master  string
	db      *store.Store
	mu      sync.Mutex
	active  map[string]*httpAgent
	closing sync.WaitGroup
}

type httpAgent struct {
	backend   *agentBackend
	server    *mcp.Server
	stopWatch func()
}

func (c *httpAgentClients) revoke(name string) {
	c.mu.Lock()
	client := c.active[name]
	if client != nil {
		delete(c.active, name)
		c.closing.Add(1)
	}
	c.mu.Unlock()
	if client == nil {
		return
	}
	client.close()
	c.closing.Done()
}

// resolve is kept for callers that only need the named client's server. The
// HTTP MCP endpoint uses resolveClient so it can distinguish a valid grant
// from a temporarily unavailable application.
func (c *httpAgentClients) resolve(token string) *mcp.Server {
	return c.resolveClient(token).Server
}

func (c *httpAgentClients) resolveClient(token string) mcp.ClientResolution {
	name, _, ok := strings.Cut(token, ".")
	if !ok || !httpClientName.MatchString(name) {
		return mcp.ClientResolution{}
	}
	var stale *httpAgent
	defer func() {
		if stale != nil {
			go func(agent *httpAgent) {
				defer c.closing.Done()
				agent.close()
			}(stale)
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		return mcp.ClientResolution{}
	}
	record, _, err := c.db.Setting(httpClientPrefix + name)
	if err != nil {
		return mcp.ClientResolution{}
	}
	var grant httpGrant
	if json.Unmarshal([]byte(record), &grant) != nil ||
		(!grant.AllHosts && len(grant.Hosts) == 0) ||
		(grant.AllHosts && len(grant.Hosts) > 0) ||
		!hmac.Equal(grant.Verifier, httpVerifier(c.master, token)) {
		if existing := c.active[name]; existing != nil {
			var previous httpGrant
			if json.Unmarshal([]byte(existing.backend.options.httpRecord), &previous) == nil && hmac.Equal(previous.Verifier, httpVerifier(c.master, token)) {
				delete(c.active, name)
				c.closing.Add(1)
				stale = existing
			}
		}
		return mcp.ClientResolution{}
	}
	options := AgentOptions{
		AllHosts: grant.AllHosts, HostSelectors: grant.Hosts,
		AccessLimit: grant.Access, AllowedTools: grant.Tools,
		AllowShell: grant.AllowShell, AllowSudo: grant.AllowSudo, SudoNoPassword: grant.SudoNoPassword,
	}
	if options.AccessLimit == "" || options.validateAccess() != nil {
		return mcp.ClientResolution{}
	}
	if existing := c.active[name]; existing != nil && record != existing.backend.options.httpRecord {
		delete(c.active, name)
		c.closing.Add(1)
		stale = existing
	}
	c.hub.mu.Lock()
	locked := len(c.hub.windows) == 0 || c.hub.windows[0].state.appAccessBlocked()
	var keys vault.Keystore
	if !locked {
		keys = c.hub.windows[0].state.options.Keystore
	}
	c.hub.mu.Unlock()
	if locked {
		return mcp.ClientResolution{Valid: true, Unavailable: true}
	}

	if existing := c.active[name]; existing != nil {
		if record == existing.backend.options.httpRecord {
			// The MCP server verifies the bearer token before using the session.
			return mcp.ClientResolution{Valid: true, Server: existing.server}
		}
	}
	options = AgentOptions{
		AIDatabasePath: c.hub.path, KnownHostsPath: filepath.Join(filepath.Dir(c.hub.path), "known_hosts"),
		Keystore: keys, HostSelectors: grant.Hosts, AllHosts: grant.AllHosts,
		AccessLimit: grant.Access, AllowedTools: grant.Tools,
		AllowShell: grant.AllowShell, AllowSudo: grant.AllowSudo, SudoNoPassword: grant.SudoNoPassword,
		httpClient: name, httpRecord: record,
	}.withDefaults()
	b, err := c.openBackend(options)
	if err != nil {
		return mcp.ClientResolution{Valid: true, Unavailable: true}
	}
	cfg := b.agentConfig()
	cfg.Token = token
	cfg.Instructions = "Use list_hosts for authorized saved host IDs. Commands use private SSH connections. Use terminal_shell_open and terminal_shell_send when offered, then terminal_poll and terminal_stop with their job_id. Never send credentials."
	dispatch := cfg.Dispatch
	cfg.Dispatch = func(ctx context.Context, tool string, args []byte) gate.Result {
		ctx, cancel := c.hub.clientContext(ctx)
		if cancel == nil {
			return gate.Result{Text: errAppLocked.Error(), IsError: true, Denied: true}
		}
		defer cancel()
		if b.transferCtx.Err() != nil {
			return gate.Result{Text: errAgentClosed.Error(), IsError: true, Denied: true}
		}
		defer context.AfterFunc(b.transferCtx, cancel)()
		return dispatch(ctx, tool, args)
	}
	server, err := mcp.New(cfg)
	if err != nil {
		b.Close()
		return mcp.ClientResolution{Valid: true, Unavailable: true}
	}
	b.accessChanged = func(access *agentAccess) {
		if _, err := server.SetTools(access.catalog); err != nil {
			fmt.Fprintln(b.options.Log, "updating HTTP client tools:", err)
		}
	}
	c.active[name] = &httpAgent{backend: b, server: server, stopWatch: b.watchAccess()}
	return mcp.ClientResolution{Valid: true, Server: server}
}

// The main token and named clients share the saved-host execution path.
// Named grants intersect the live permission set with their original IDs.
func (c *httpAgentClients) openBackend(options AgentOptions) (*agentBackend, error) {
	catalog, err := readAgentCatalog(options.StatePath)
	if err != nil {
		return nil, err
	}
	b := newAgentBackend(catalog, options)
	b.auditLog = c.db
	if !options.AllHosts && len(options.HostSelectors) > 0 {
		b.hostScope = make(map[string]bool, len(options.HostSelectors))
		for _, id := range options.HostSelectors {
			b.hostScope[id] = true
		}
	}
	if err := b.RefreshPermissions(c.hub.lifetime); err != nil {
		b.Close()
		return nil, err
	}
	if err := b.refreshAccess(); err != nil {
		b.Close()
		return nil, err
	}
	return b, nil
}

// Window jobs have a w<window>: prefix. Private SSH jobs use opaque base64url IDs.
func privateHostTool(name string, raw []byte) bool {
	switch name {
	case tools.NameTerminalSudoExec, tools.NameTerminalShellOpen, tools.NameTerminalShellSend:
		return true
	case tools.NameTerminalPoll, tools.NameTerminalStop:
		var job struct {
			ID string `json:"job_id"`
		}
		return json.Unmarshal(raw, &job) == nil && job.ID != "" && !strings.Contains(job.ID, ":")
	}
	return false
}

func (c *httpAgentClients) desktopBackend() (*agentBackend, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		return nil, errAgentClosed
	}
	c.hub.mu.Lock()
	if c.hub.clients != c || len(c.hub.windows) == 0 || c.hub.windows[0].state.appAccessBlocked() {
		c.hub.mu.Unlock()
		return nil, errAppLocked
	}
	keys := c.hub.windows[0].state.options.Keystore
	c.hub.mu.Unlock()
	if client := c.active[desktopHTTPClient]; client != nil {
		return client.backend, nil
	}
	options := AgentOptions{
		AIDatabasePath: c.hub.path, KnownHostsPath: filepath.Join(filepath.Dir(c.hub.path), "known_hosts"),
		Keystore: keys, httpClient: desktopHTTPClient,
	}.withDefaults()
	b, err := c.openBackend(options)
	if err != nil {
		return nil, err
	}
	c.active[desktopHTTPClient] = &httpAgent{backend: b, stopWatch: b.watchAccess()}
	return b, nil
}

func (c *httpAgentClients) runPrivateTerminal(ctx context.Context, name string, raw []byte) gate.Result {
	b, err := c.desktopBackend()
	if err != nil {
		return desktopHostFailure(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(b.transferCtx, cancel)()
	if b.transferCtx.Err() != nil || callEnded(ctx) {
		return desktopHostFailure(errAgentClosed)
	}
	return b.agentConfig().Dispatch(ctx, name, raw)
}

func (client *httpAgent) close() {
	client.backend.transferCancel()
	client.stopWatch()
	if client.server != nil {
		_ = client.server.Shutdown(context.Background())
	}
	client.backend.Close()
}

func (c *httpAgentClients) refresh() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, client := range c.active {
		_ = client.backend.refreshAccess()
	}
}

func (hub *AIHub) disconnectHTTPClients() {
	hub.mu.Lock()
	clients := hub.clients
	hub.mu.Unlock()
	if clients != nil {
		clients.disconnect()
	}
}

func (c *httpAgentClients) detachActiveLocked() []*httpAgent {
	active := make([]*httpAgent, 0, len(c.active))
	for name, client := range c.active {
		delete(c.active, name)
		active = append(active, client)
	}
	return active
}

func (c *httpAgentClients) disconnect() {
	c.mu.Lock()
	active := c.detachActiveLocked()
	if len(active) > 0 {
		c.closing.Add(len(active))
	}
	c.mu.Unlock()
	for _, client := range active {
		client.close()
		c.closing.Done()
	}
}

func (c *httpAgentClients) close() {
	c.mu.Lock()
	db := c.db
	c.db = nil
	active := c.detachActiveLocked()
	c.mu.Unlock()
	for _, client := range active {
		client.close()
	}
	c.closing.Wait()
	if db != nil {
		_ = db.Close()
	}
}
