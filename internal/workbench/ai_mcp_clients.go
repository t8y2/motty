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
	// Epoch is the master token identity the grant was issued under. Some
	// master tokens can be read twice; a value replaced and set back is still
	// a different token, so the epoch and not the token decides whether a
	// grant is still good.
	Epoch string `json:"epoch,omitempty"`
}

// Binding each grant to the desktop token makes Reset revoke all derived
// tokens; the epoch recorded beside the verifier keeps them revoked.
func httpVerifier(master, token string) []byte {
	mac := hmac.New(sha256.New, []byte(master))
	mac.Write([]byte(token))
	return mac.Sum(nil)
}

// ConfigureHTTPClient issues a token once, or revokes the current one by name.
// The local database stores the verifier and stable host IDs only.
func ConfigureHTTPClient(options AgentOptions, name string, revoke bool) (string, error) {
	if !httpClientName.MatchString(name) {
		return "", errors.New("HTTP client name must contain 1-64 letters, digits, underscores or hyphens")
	}
	options = options.withDefaults()
	db, err := store.Open(options.AIDatabasePath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	if revoke {
		return "", db.SetSetting(httpClientPrefix+name, "")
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
	if options.AccessLimit == "" {
		options.AccessLimit = AgentModeReadOnly
	}
	if err := options.validateAccess(); err != nil {
		return "", err
	}
	master, err := storedMCPMasterToken(db)
	if err != nil {
		return "", err
	}
	if len(master) < mcp.MinTokenLen {
		return "", errors.New("enable desktop HTTP MCP in Motty first")
	}
	// The grant names the master token it was issued under, so the token
	// staying the same is not enough to keep it: the epoch has to match too.
	epoch, err := ensureMCPTokenEpoch(db, master)
	if err != nil {
		return "", err
	}
	options.httpClient = name
	catalog, err := readAgentCatalog(options.StatePath)
	if err != nil {
		return "", err
	}
	b := newAgentBackend(catalog, options)
	defer b.Close()
	b.auditLog = db
	if !options.AllHosts {
		if err := b.limitToHosts(options.HostSelectors); err != nil {
			return "", err
		}
	}
	if err := b.refreshAccess(); err != nil {
		return "", err
	}
	if err := b.validateTools(); err != nil {
		return "", err
	}
	token := name + "." + mcp.GenerateToken()
	grant := httpGrant{
		AllHosts: options.AllHosts,
		Access:   options.AccessLimit, Tools: options.AllowedTools,
		AllowShell: options.AllowShell, AllowSudo: options.AllowSudo,
		SudoNoPassword: options.SudoNoPassword, Verifier: httpVerifier(master, token),
		Epoch: epoch.ID,
	}
	if !options.AllHosts {
		for id := range b.hostScope {
			grant.Hosts = append(grant.Hosts, id)
		}
		slices.Sort(grant.Hosts)
	}
	record, err := json.Marshal(grant)
	if err != nil {
		return "", err
	}
	if err := db.SetSetting(httpClientPrefix+name, string(record)); err != nil {
		return "", err
	}
	return token, nil
}

// One desktop listener serves the window tools and an isolated server for each
// named grant. A token cannot resume another client's MCP session or job.
type httpAgentClients struct {
	hub *AIHub
	// master is the running master token and epoch the revocation state it was
	// started with; a grant from another epoch is refused however its token
	// verifies.
	master  string
	epoch   string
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

func (c *httpAgentClients) resolve(token string) *mcp.Server {
	name, _, ok := strings.Cut(token, ".")
	if !ok || !httpClientName.MatchString(name) {
		return nil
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
		return nil
	}
	c.hub.mu.Lock()
	locked := len(c.hub.windows) == 0 || c.hub.windows[0].state.appAccessBlocked()
	var keys vault.Keystore
	if !locked {
		keys = c.hub.windows[0].state.options.Keystore
	}
	c.hub.mu.Unlock()
	if locked {
		return nil
	}
	record, _, err := c.db.Setting(httpClientPrefix + name)
	if err != nil {
		return nil
	}
	if existing := c.active[name]; existing != nil {
		if record == existing.backend.options.httpRecord {
			// The MCP server verifies the bearer token before using the session.
			return existing.server
		}
		delete(c.active, name)
		c.closing.Add(1)
		stale = existing
	}
	// A grant written before the epoch was recorded carries none, and one
	// issued under another master token names an epoch that is gone: both stay
	// revoked however the stored token verifies. The client is granted again
	// the way it was the first time.
	var grant httpGrant
	if json.Unmarshal([]byte(record), &grant) != nil ||
		(!grant.AllHosts && len(grant.Hosts) == 0) ||
		(grant.AllHosts && len(grant.Hosts) > 0) ||
		grant.Epoch == "" || grant.Epoch != c.epoch ||
		!hmac.Equal(grant.Verifier, httpVerifier(c.master, token)) {
		return nil
	}
	options := AgentOptions{
		AIDatabasePath: c.hub.path, KnownHostsPath: filepath.Join(filepath.Dir(c.hub.path), "known_hosts"),
		Keystore: keys, HostSelectors: grant.Hosts, AllHosts: grant.AllHosts,
		AccessLimit: grant.Access, AllowedTools: grant.Tools,
		AllowShell: grant.AllowShell, AllowSudo: grant.AllowSudo, SudoNoPassword: grant.SudoNoPassword,
		httpClient: name, httpRecord: record,
	}.withDefaults()
	if options.AccessLimit == "" || options.validateAccess() != nil {
		return nil
	}
	b, err := c.openBackend(options)
	if err != nil {
		return nil
	}
	cfg := b.agentConfig()
	cfg.Token = token
	cfg.Instructions = "Use list_hosts for authorized saved host IDs. Use sftp_* tools for file-only FTP/FTPS hosts. Commands use private SSH connections. Use terminal_shell_open and terminal_shell_send when offered, then terminal_poll and terminal_stop with their job_id. Never send credentials."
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
		return nil
	}
	b.accessChanged = func(access *agentAccess) {
		if _, err := server.SetTools(access.catalog); err != nil {
			fmt.Fprintln(b.options.Log, "updating HTTP client tools:", err)
		}
	}
	c.active[name] = &httpAgent{backend: b, server: server, stopWatch: b.watchAccess()}
	return server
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
