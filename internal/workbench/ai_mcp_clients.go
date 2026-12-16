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
	"motty/internal/vault"
)

const httpClientPrefix = "ai.mcp.http.client."

var httpClientName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type httpGrant struct {
	Hosts          []string `json:"hosts"`
	Tools          []string `json:"tools,omitempty"`
	Access         string   `json:"access"`
	AllowShell     bool     `json:"shell,omitempty"`
	AllowSudo      bool     `json:"sudo,omitempty"`
	SudoNoPassword bool     `json:"nopasswd,omitempty"`
	Verifier       []byte   `json:"verifier"`
}

// Binding each grant to the desktop token makes Reset revoke all derived tokens.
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
	if len(options.HostSelectors) == 0 {
		return "", errors.New("--http-client requires an explicit --host")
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
	master, _, err := db.Setting("ai.mcp.token")
	if err != nil {
		return "", err
	}
	if len(master) < mcp.MinTokenLen {
		return "", errors.New("enable desktop HTTP MCP in Motty first")
	}
	options.httpClient = name
	catalog, err := readAgentCatalog(options.StatePath)
	if err != nil {
		return "", err
	}
	b := newAgentBackend(catalog, options)
	defer b.Close()
	b.auditLog = db
	if err := b.limitToHosts(options.HostSelectors); err != nil {
		return "", err
	}
	if err := b.refreshAccess(); err != nil {
		return "", err
	}
	if err := b.validateTools(); err != nil {
		return "", err
	}
	token := name + "." + mcp.GenerateToken()
	grant := httpGrant{
		Access: options.AccessLimit, Tools: options.AllowedTools,
		AllowShell: options.AllowShell, AllowSudo: options.AllowSudo,
		SudoNoPassword: options.SudoNoPassword, Verifier: httpVerifier(master, token),
	}
	for id := range b.hostScope {
		grant.Hosts = append(grant.Hosts, id)
	}
	slices.Sort(grant.Hosts)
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
	hub    *AIHub
	master string
	db     *store.Store
	mu     sync.Mutex
	active map[string]*httpAgent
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
		existing.close()
	}
	var grant httpGrant
	if json.Unmarshal([]byte(record), &grant) != nil || len(grant.Hosts) == 0 ||
		!hmac.Equal(grant.Verifier, httpVerifier(c.master, token)) {
		return nil
	}
	options := AgentOptions{
		AIDatabasePath: c.hub.path, KnownHostsPath: filepath.Join(filepath.Dir(c.hub.path), "known_hosts"),
		Keystore: keys, HostSelectors: grant.Hosts, AccessLimit: grant.Access, AllowedTools: grant.Tools,
		AllowShell: grant.AllowShell, AllowSudo: grant.AllowSudo, SudoNoPassword: grant.SudoNoPassword,
		httpClient: name, httpRecord: record,
	}.withDefaults()
	if options.AccessLimit == "" || options.validateAccess() != nil {
		return nil
	}
	catalog, err := readAgentCatalog(options.StatePath)
	if err != nil {
		return nil
	}
	b := newAgentBackend(catalog, options)
	b.auditLog = c.db
	// A removed ID must never be resolved as another host's label.
	b.hostScope = make(map[string]bool, len(grant.Hosts))
	for _, id := range grant.Hosts {
		b.hostScope[id] = true
	}
	if b.RefreshPermissions(c.hub.lifetime) != nil || b.refreshAccess() != nil {
		b.Close()
		return nil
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

func (client *httpAgent) close() {
	client.backend.transferCancel()
	client.stopWatch()
	_ = client.server.Shutdown(context.Background())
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
		clients.mu.Lock()
		clients.disconnectLocked()
		clients.mu.Unlock()
	}
}

func (c *httpAgentClients) disconnectLocked() {
	for name, client := range c.active {
		delete(c.active, name)
		client.close()
	}
}

func (c *httpAgentClients) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disconnectLocked()
	if c.db != nil {
		_ = c.db.Close()
		c.db = nil
	}
}
