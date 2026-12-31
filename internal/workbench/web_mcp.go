package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/vault"
)

const (
	webTokenSetting = "ai.mcp.web.token"
	webModeSetting  = "ai.mcp.web.mode"
)

// WebMCP serves authorized saved hosts, independent of the lifetime of a tab.
// A new token gets a fresh session table, connections and job namespace.
type WebMCP struct {
	mu        sync.Mutex
	db        *store.Store
	dir       string
	approve   gate.Approver
	active    *httpAgent
	nextPrune time.Time
}

func NewWebMCP(dir string, db *store.Store, approve gate.Approver) *WebMCP {
	return &WebMCP{dir: dir, db: db, approve: approve}
}

func (w *WebMCP) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.db = nil
	if w.active != nil {
		w.active.close()
		w.active = nil
	}
}

func (w *WebMCP) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	server, err := w.server()
	if err != nil {
		http.Error(out, "MCP unavailable", http.StatusServiceUnavailable)
		return
	}
	if server == nil {
		http.NotFound(out, r)
		return
	}
	server.Handler().ServeHTTP(out, r)
}

func (w *WebMCP) server() (*mcp.Server, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.db == nil {
		return nil, errAgentClosed
	}
	token, _, err := w.db.Setting(webTokenSetting)
	if err != nil {
		return nil, err
	}
	if token == "off" {
		token = ""
	}
	if token != "" && time.Now().After(w.nextPrune) {
		now := time.Now()
		_, _ = w.db.PruneAudit(now.Add(-agentAuditRetained))
		w.nextPrune = now.Add(24 * time.Hour)
	}
	if a := w.active; a != nil {
		if a.backend.options.webToken == token && a.backend.transferCtx.Err() == nil {
			if err := a.backend.refreshAccess(); err != nil {
				return nil, err
			}
			return a.server, nil
		}
		a.close()
		w.active = nil
	}
	if token == "" {
		return nil, nil
	}
	options := AgentOptions{
		KnownHostsPath: filepath.Join(w.dir, "known_hosts"),
		Keystore:       vault.FileKeystore{Path: filepath.Join(w.dir, "vault.key")},
		httpClient:     "(web)", webToken: token, webApprove: w.approve, AllHosts: true,
	}.withDefaults()
	b := newAgentBackend(hostCatalog{}, options)
	b.auditLog = w.db
	if err := b.refreshAccess(); err != nil {
		b.Close()
		return nil, err
	}
	cfg := b.agentConfig()
	cfg.Token = token
	cfg.AllowRemote = true
	cfg.Instructions = "Use list_hosts to find authorized saved SSH hosts. Use their IDs as session IDs. Commands use independent SSH connections. Requests that need approval require a signed-in Motty Web page. Never send credentials."
	dispatch := cfg.Dispatch
	cfg.Dispatch = func(ctx context.Context, name string, raw []byte) gate.Result {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(b.transferCtx, cancel)()
		return dispatch(ctx, name, raw)
	}
	server, err := mcp.New(cfg)
	if err != nil {
		b.Close()
		return nil, err
	}
	b.accessChanged = func(access *agentAccess) { _, _ = server.SetTools(access.catalog) }
	a := &httpAgent{backend: b, server: server, stopWatch: b.watchAccess()}
	w.active = a
	context.AfterFunc(b.transferCtx, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.active == a {
			w.active = nil
			a.close()
		}
	})
	return server, nil
}

// Recheck on every call and database notification, including while idle.
// No desktop or stdio setting can enable Web, grant files or raise its level.
func (b *agentBackend) refreshWebAccessLocked() error {
	values, err := store.ReadSettingsFrom(b.auditLog, webTokenSetting, webModeSetting, mcpCommandBlocklistSetting)
	if err != nil {
		return err
	}
	if values[webTokenSetting] != b.options.webToken || b.transferCtx.Err() != nil {
		b.transferCancel()
		b.applyAccessLocked(&agentAccess{mode: gate.ModeObserve})
		return errors.New("Web MCP access revoked")
	}
	b.applyAccessLocked(&agentAccess{
		mode:      mcpModeFromSetting(values[webModeSetting]),
		blocklist: reloadMCPCommandBlocklist(b.currentAccess().blocklist, values[mcpCommandBlocklistSetting]),
	})
	return nil
}

type webApprovalKey struct{}
type approvedWebTargets map[string]string

var errWebTargetChanged = errors.New("SSH target changed during approval")

func (b *agentBackend) webTarget(host Host) string {
	catalog := b.snapshot()
	return fmt.Sprintf("%s@%s:%d", catalog.login(host), host.Address, host.Port)
}

func (b *agentBackend) checkWebTarget(ctx context.Context, host Host) error {
	if approved, ok := ctx.Value(webApprovalKey{}).(*approvedWebTargets); ok && *approved != nil && (*approved)[host.CatalogID] != b.webTarget(host) {
		return errWebTargetChanged
	}
	return nil
}

// Resolve before asking, then check both the live grant and the actual
// destination again. A label or implicit single host can change while waiting.
func (b *agentBackend) webApprover(raw []byte, approved *approvedWebTargets) gate.Approver {
	return func(ctx context.Context, req gate.Request) (bool, string, error) {
		if b.options.webApprove == nil {
			return false, "", errors.New("no Web approver")
		}
		handles := []string{req.Session}
		if req.Tool == tools.NameTerminalExecMany {
			args, err := tools.DecodeTerminalExecMany(raw)
			if err != nil {
				return false, "", err
			}
			handles = args.Sessions
		}
		targets := approvedWebTargets{}
		var labels []string
		for _, handle := range handles {
			host, err := b.resolve(handle)
			if err != nil {
				return false, "", err
			}
			addr := b.webTarget(host)
			targets[host.CatalogID] = addr
			labels = append(labels, host.Label+" ("+addr+")")
		}
		req.SessionLabel = "MCP · " + strings.Join(labels, ", ")
		ok, text, err := b.options.webApprove(ctx, req)
		if err != nil || !ok {
			return false, "", err
		}
		if err := b.refreshAccess(); err != nil {
			return false, "", err
		}
		if b.loweredSince(ctx) {
			return false, "", errAgentLowered
		}
		if err := b.RefreshPermissions(ctx); err != nil {
			return false, "", err
		}
		for _, handle := range handles {
			host, err := b.resolve(handle)
			if err != nil || targets[host.CatalogID] != b.webTarget(host) {
				return false, "", errWebTargetChanged
			}
		}
		*approved = targets
		return true, text, nil
	}
}
