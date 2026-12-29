package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/buildinfo"
	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/otp"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// This file is the MCP server that runs without a window: `motty mcp-serve`.
// An MCP client starts it as a child process and talks to it over stdio. It
// reads what the application saved (the hosts, the vault, the trusted host keys,
// the note library) and works on the hosts the user opened to agents, over
// connections of its own. It never writes the application's files except the
// audit log and, under full access, the note records, the Markdown files the
// user already linked as notes, and the saved host and group records. It never
// asks a person anything, and ends with its client.

const (
	// agentModeSetting is the stdio access level in ai.db: observe, ask, or
	// allow-all. Unknown values remain read-only.
	agentModeSetting = "ai.mcp.stdio.mode"
	// agentTransferRootsSetting stores the folders allowed for transfers as a
	// JSON list of absolute or home-relative paths. These supplement the
	// --transfer-root folders and have effect only under full access.
	agentTransferRootsSetting = "ai.mcp.stdio.transfer_roots"
	// AgentModeCommands is the value of that setting that allows commands.
	AgentModeCommands = "ask"
	// AgentModeReadOnly is the value that allows only reading.
	AgentModeReadOnly = "observe"
	// AgentModeAllowAll allows all headless tools after explicit UI consent.
	AgentModeAllowAll = "allow-all"

	agentIdleDefault   = 2 * time.Minute
	agentDialLimit     = 60 * time.Second
	mcpCallTimeout     = 12 * time.Minute // a command may take tools.MaxTimeoutSeconds, and approval or dialing comes first
	agentAuditRetained = 30 * 24 * time.Hour
)

// AgentReload carries the selected host IDs and the opaque resume state
// across executable changes. A reused host label must never be resolved again.
type AgentReload struct {
	Resume string
	// Changed checks for a replaced executable without waiting for client input.
	Changed    func() bool
	Supervised bool
	Restoring  bool              // reuse the live database and pinned IDs, even before initialize
	SavedRoots map[string]string // configured-to-resolved directory bindings from the supervisor
}

// AgentOptions locates what the stdio MCP server reads. An empty path means the
// application's own place for it: under the user's configuration directory, next
// to the known-hosts file.
type AgentOptions struct {
	KnownHostsPath string
	StatePath      string
	AIDatabasePath string
	VaultPath      string
	TransferRoots  []string
	// HostSelectors optionally limits this process to specific authorized
	// hosts. Names and addresses resolve to stable catalog IDs at startup.
	HostSelectors []string
	// AllHosts grants a named desktop HTTP client dynamic access to every
	// host currently authorized for agents in config.db.
	AllHosts bool
	// Limits belong to this stdio process, never to a client-supplied name.
	AccessLimit    string
	AllowedTools   []string
	AllowSudo      bool
	SudoNoPassword bool
	AllowShell     bool
	// Named HTTP clients follow the desktop mode and transfer root.
	httpClient string
	httpRecord string
	// Web uses its own deployment-local grants and token, independent of desktop.
	webToken   string
	webApprove gate.Approver
	// Keystore holds the vault's data key; nil is the system's, with a key file
	// beside the vault where there is none.
	Keystore vault.Keystore
	// Reload is set by the stdio launcher on platforms with live updates.
	Reload AgentReload
	// Idle is how long a connection nobody is using stays open; zero is two
	// minutes.
	Idle time.Duration
	// Log receives what the server has to say about itself; nil discards it.
	Log io.Writer
}

func (options AgentOptions) withDefaults() AgentOptions {
	if options.KnownHostsPath == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = os.TempDir()
		}
		options.KnownHostsPath = filepath.Join(dir, buildinfo.DataName, "known_hosts")
	}
	dir := filepath.Dir(options.KnownHostsPath)
	if options.StatePath == "" {
		options.StatePath = filepath.Join(dir, "config.db")
	}
	if options.AIDatabasePath == "" {
		options.AIDatabasePath = filepath.Join(dir, "ai.db")
	}
	if options.VaultPath == "" {
		options.VaultPath = filepath.Join(filepath.Dir(options.StatePath), "vault.json")
	}
	if options.Keystore == nil {
		options.Keystore = defaultKeystore(options.VaultPath)
	}
	if options.Idle <= 0 {
		options.Idle = agentIdleDefault
	}
	if options.Log == nil {
		options.Log = io.Discard
	}
	return options
}

// ServeAgentMCP serves the hosts the user opened to agents to an MCP client on
// in and out, until in ends or ctx does. It fails before serving anything when
// the saved hosts cannot be read, or when the audit log cannot be opened: an
// agent is not served unrecorded.
func ServeAgentMCP(ctx context.Context, in io.Reader, out io.Writer, options AgentOptions) error {
	options = options.withDefaults()
	if err := options.validateAccess(); err != nil {
		return err
	}
	catalog, err := readAgentCatalog(options.StatePath)
	if err != nil {
		return err
	}
	restoring := options.Reload.Restoring || options.Reload.Resume != ""
	open := store.Open
	if restoring {
		open = store.OpenCurrent
	}
	log, err := open(options.AIDatabasePath)
	if err != nil {
		return fmt.Errorf("cannot open the audit log, so no agent is served: %w", err)
	}
	defer log.Close()
	if !restoring {
		_, _ = log.PruneAudit(time.Now().Add(-agentAuditRetained))
	}

	backend := newAgentBackend(catalog, options)
	defer backend.Close()
	if err := backend.limitToHosts(options.HostSelectors); err != nil {
		return err
	}
	if backend.transferRootError != nil {
		return backend.transferRootError
	}
	backend.auditLog = log
	if err := backend.refreshAccessMode(probeSavedNone); err != nil {
		return fmt.Errorf("cannot read the access level, so no agent is served: %w", err)
	}
	version, _, _ := strings.Cut(options.Reload.Resume, ":")
	if restoring {
		// Older launchers passed one digest covering all directories. A
		// supervisor checks the mutable settings separately at handoff.
		roots := backend.currentAccess().roots
		if options.Reload.Restoring {
			roots = backend.commandRoots
		}
		if options.Reload.Resume != reloadState(version, roots) {
			return errors.New("cannot resume MCP: transfer directories changed")
		}
	}
	if err := backend.validateTools(); err != nil {
		return err
	}
	if len(backend.currentHosts()) == 0 {
		fmt.Fprintln(options.Log, "motty mcp-serve: no host is open to agents; turn it on in the host's settings in Motty")
	}
	server, err := mcp.NewStdio(backend.agentConfig())
	if err != nil {
		return err
	}
	server.Reload.Resume = version
	var stopWatch func()
	defer func() {
		if stopWatch != nil {
			stopWatch()
		}
	}()
	if options.Reload.Supervised {
		worker := &mcp.Worker{
			Version:     buildinfo.Version,
			HostIDs:     slices.Sorted(maps.Keys(backend.hostScope)),
			SavedRoots:  backend.savedRootPins,
			ResumeState: func(version string) string { return reloadState(version, backend.commandRoots) },
			CanReload:   backend.canReload,
		}
		if options.Reload.Restoring {
			// Start watching settings and probing newly added directories only
			// after Ready so live handoffs never race on SavedRoots.
			worker.OnReady = func() {
				stopWatch = backend.watchAccess()
				backend.checkSavedRoots(savedRootsUnpinned)
			}
		}
		server.Reload.Worker = worker
		backend.savedRootsChanged = func() {
			if err := server.SetSavedRoots(backend.savedRootPins); err != nil {
				fmt.Fprintln(options.Log, "motty mcp-serve: cannot update transfer directories:", err)
			}
		}
	}
	backend.accessChanged = func(access *agentAccess) {
		if err := server.SetTools(access.catalog); err != nil {
			fmt.Fprintln(options.Log, "motty mcp-serve: cannot tell the client the tools changed:", err)
		}
	}
	if options.Reload.Supervised && options.Reload.Restoring {
		// Verify retained directories briefly before Ready so healthy and
		// offline local paths settle without blocking on hung mounts.
		backend.probeRetainedSavedRoots(ctx)
	} else {
		stopWatch = backend.watchAccess()
	}
	return server.Serve(ctx, in, out)
}

// A configured path can be a symlink. Bind the negotiated version to the
// original mappings so the replacement cannot silently grant access to
// another directory. Paths cannot contain NUL.
func reloadState(version string, roots []agentTransferRoot) string {
	if len(roots) == 0 {
		return version
	}
	h := sha256.New()
	for _, root := range roots {
		fmt.Fprintf(h, "%s\x00%s\x00", root.configured, root.resolved)
	}
	return fmt.Sprintf("%s:%x", version, h.Sum(nil))
}

// canReload runs between requests. Jobs retain their output until expiry,
// including a shell's final page. Give completed transfers the same grace
// period so a client polling an asynchronous transfer can see its result.
func (b *agentBackend) canReload() bool {
	b.mu.Lock()
	if b.closed || len(b.jobs) != 0 {
		b.mu.Unlock()
		return false
	}
	for _, task := range b.transfers {
		task.mu.Lock()
		busy := !task.done || time.Since(task.finished) < agentJobTTL
		task.mu.Unlock()
		if busy {
			b.mu.Unlock()
			return false
		}
	}
	b.mu.Unlock()
	if b.auditLog != nil {
		// Sync removed saved directories before reporting idle so a live
		// handoff compares against the current settings snapshot.
		if err := b.refreshAccessMode(probeSavedNone); err != nil {
			return false
		}
	}
	return true
}

func (backend *agentBackend) validateTools() error {
	options := backend.options
	access := backend.currentAccess()
	if options.Reload.Restoring && len(options.AllowedTools) > 0 {
		// The original launch checked the live grants. On restore, validate
		// names against the fixed CLI limits only. Settings can lower the
		// mode or remove every saved folder while the session is running.
		limit := &agentAccess{mode: gate.ModeAllowAll}
		if options.AccessLimit != "" {
			limit.mode = mcpModeFromSetting(options.AccessLimit)
		}
		offers := limit.offers(options)
		offers.LocalFiles = true
		limit.catalog = options.toolCatalog(offers)
		access = limit // validation only, never publish this catalog
	}
	for _, name := range options.AllowedTools {
		if !access.allows(name) {
			return fmt.Errorf("--allow-tool %q is unknown or unavailable with the current access and transfer settings", name)
		}
	}
	return nil
}

func (backend *agentBackend) agentConfig() mcp.Config {
	// Only the separately confirmed full-access mode skips approvals. In other
	// modes nothing can approve a call, so policy requests remain refusals.
	agentGate := gate.Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, NotesEnabled: true, NotesWriteFullAccess: true, HostManageEnabled: true, HostWriteFullAccess: true, ForwardManageEnabled: true, ForwardWriteFullAccess: true}
	agentGate.Settings = savedSettings(backend.hosts)
	cfg := mcp.Config{
		Tools:        backend.currentAccess().catalog,
		Dispatch:     backend.dispatch(agentGate, backend.auditLog),
		ServerName:   "motty",
		Version:      "1",
		CallTimeout:  mcpCallTimeout,
		Instructions: agentInstructions,
	}
	if backend.options.Reload.Supervised {
		cfg.RefreshTool = backend.refreshTransferTool
		cfg.OnToolsList = func() {
			if err := backend.refreshAccessMode(probeSavedAll); err != nil {
				fmt.Fprintln(backend.options.Log, "motty mcp-serve: cannot refresh access:", err)
			}
		}
	}
	return cfg
}

// parseTransferRoots decodes the saved list; anything unreadable is no roots.
func parseTransferRoots(value string) []string {
	var roots []string
	if value == "" || json.Unmarshal([]byte(value), &roots) != nil {
		return nil
	}
	return roots
}

// mergeTransferRoots appends verified saved directories in settings order,
// leaving command-line roots first. Never publish an unchecked slot.
func mergeTransferRoots(first, extra []agentTransferRoot) []agentTransferRoot {
	merged := slices.Clone(first)
	for _, root := range extra {
		if root.resolved == "" {
			continue
		}
		if !slices.ContainsFunc(merged, func(known agentTransferRoot) bool { return known.configured == root.configured }) {
			merged = append(merged, root)
		}
	}
	return merged
}

// readAgentCatalog reads the saved state without changing it and builds the
// catalog of the hosts in it.
func readAgentCatalog(statePath string) (hostCatalog, error) {
	return readAgentCatalogKeeping(context.Background(), statePath, nil)
}

// readAgentCatalogKeeping is readAgentCatalog for a server that is already
// running: a host of previous keeps the run-local number it has, and a host new
// to the state is numbered after the highest one in use.
func readAgentCatalogKeeping(ctx context.Context, statePath string, previous []Host) (hostCatalog, error) {
	entries, local, err := configstore.ReadOnlyContext(ctx, statePath, configFormat)
	var tooNew *configstore.TooNewError
	switch {
	case errors.Is(err, os.ErrNotExist):
		return hostCatalog{}, fmt.Errorf("no saved hosts at %s: start Motty once and add a host", statePath)
	case errors.As(err, &tooNew):
		return hostCatalog{}, fmt.Errorf("the saved hosts were written by a newer Motty (%s); update Motty", tooNew.Found)
	case err != nil:
		return hostCatalog{}, fmt.Errorf("cannot read the saved hosts: %w", err)
	}
	saved, _, err := joinState(entries, local[localKey])
	if err != nil {
		return hostCatalog{}, fmt.Errorf("the saved hosts are damaged: %w", err)
	}
	catalog := catalogFromSavedKeeping(saved, systemLogin(), keyMessagesIn(i18n.For(i18n.English)), previous)
	syncPath := filepath.Join(filepath.Dir(statePath), "ssh-config-sync.json")
	catalog.syncedHostKeys = func() syncedHostKeys { return readSyncedHostKeys(syncPath) }
	return catalog, nil
}

// agentBackend is gate.Backend over the hosts opened to agents. A host connects
// the first time a call needs it and stays connected while calls keep coming.
type agentBackend struct {
	// view contains the catalog and the grants for this client, published together.
	// Never hand its hosts to a tool: currentHosts is the only way out, because
	// it applies the permission set. RefreshPermissions replaces it as a whole.
	view    atomic.Pointer[hostCatalog]
	options AgentOptions

	mu                sync.Mutex
	refreshMu         sync.Mutex
	entries           map[string]*agentEntry
	jobs              map[string]*agentJob
	jobGroup          sync.WaitGroup
	closed            bool
	transferCtx       context.Context
	transferCancel    context.CancelFunc
	transferGroup     sync.WaitGroup
	transfers         []*agentTransfer
	nextTransfer      uint64
	transferPrefix    string
	transferRootError error
	auditLog          *store.Store
	notes             *headlessNotes
	hosts             *headlessHosts
	forwards          *headlessForwards

	// access is the level and transfer directories, read from ai.db before
	// every call and whenever it changes (agent_access.go). accessMu
	// serialises the reads so an older one cannot land after a newer one.
	access   atomic.Pointer[agentAccess]
	accessMu sync.Mutex
	// commandRoots are the validated --transfer-root directories, fixed for
	// the run. Under accessMu, savedDirs follows the order in savedRoots.
	// A directory with no verified target has an empty resolved path.
	commandRoots []agentTransferRoot
	savedRoots   *string
	savedDirs    []agentTransferRoot
	// Supervised stdio only. Keep the original targets separate from the
	// currently available directories. Published pin maps are immutable.
	savedRootPins         map[string]string
	savedRootUpdates      chan struct{}              // settings changed or a directory became available
	savedRootChecks       map[string]*savedRootCheck // active background probes for current settings
	savedRootChecksActive int                        // running background probe goroutines, including discarded ones
	savedRootQueue        []*savedRootCheck          // pending probes for the current settings
	probeSavedRoot        func(string) (agentTransferRoot, error)
	restoreProbeWait      time.Duration              // overrides savedRootRestoreWait in tests when > 0
	rootProbeMu           sync.Mutex                 // leaf lock; lock order is accessMu -> rootProbeMu
	rootProbes            map[string]*savedRootProbe // deduplicates hung transfer-time root checks
	rootProbesActive      int                        // running transfer probe goroutines, including superseded ones
	rootProbesTotal       int                        // all running probe goroutines (transfer + background) across all paths
	rootProbesByPath      map[string]int             // all running probe goroutines (transfer + background) per path
	rootProbesOrphaned    int                        // running probe goroutines already superseded or discarded
	rootProbeFreed        chan struct{}              // closed whenever a probe slot is released
	// accessChanged, when set, is told about an access that offers a
	// different catalog. It is set before the server serves.
	accessChanged func(*agentAccess)
	// A different path can offer exactly the same tools.
	savedRootsChanged func()

	// Each FTP account belongs to one request. Revocation cancels it even
	// during login, or when it is transferring for the desktop HTTP client.
	ftpAccounts map[*agentFTPAccount]struct{}
	// hostScope is the fixed set selected by --host, or nil for all hosts the
	// user opens to agents. Refreshes can only grant IDs in this set.
	hostScope map[string]bool
	// stateKnown records that the saved state existed when this server started.
	// A state that exists and then disappears is a definite "closed", while a
	// state this backend was built without (tests, an embedded catalog) is not.
	stateKnown bool
	// shellIdleTimeout overrides agentShellIdleTimeout when > 0 (for tests).
	shellIdleTimeout time.Duration
}

var _ gate.Backend = (*agentBackend)(nil)
var _ gate.PermissionsRefresher = (*agentBackend)(nil)

func newAgentBackend(catalog hostCatalog, options AgentOptions) *agentBackend {
	// The default HTTP and stdio clients follow their own full-access setting.
	// A named token or an explicit --host selection still needs an opt-in.
	if len(options.HostSelectors) == 0 && (options.httpClient == "" || options.httpClient == desktopHTTPClient) {
		options.AllowShell = true
		options.AllowSudo = !options.SudoNoPassword
	}
	ctx, cancel := context.WithCancel(context.Background())
	roots, rootError := validateTransferRoots(options.TransferRoots)
	backend := &agentBackend{
		options:           options,
		entries:           make(map[string]*agentEntry),
		transferCtx:       ctx,
		transferCancel:    cancel,
		transferPrefix:    rand.Text(),
		commandRoots:      roots,
		savedRootPins:     options.Reload.SavedRoots,
		probeSavedRoot:    validateTransferRoot,
		transferRootError: rootError,
		notes:             newHeadlessNotes(options.StatePath),
		hosts:             newHeadlessHosts(options.StatePath),
		forwards:          newHeadlessForwards(options.StatePath),
	}
	initial := make(map[string]bool, len(catalog.agentHosts))
	for _, host := range catalog.hosts {
		if host.supportsAgent() && (options.webToken == "" || host.isSSH()) && catalog.agentHosts[host.CatalogID] {
			initial[host.CatalogID] = true
		}
	}
	catalog.agentHosts = initial
	backend.view.Store(&catalog)
	_, statErr := os.Stat(options.StatePath)
	backend.stateKnown = statErr == nil
	return backend
}

// snapshot is the catalog as of the last refresh.
func (b *agentBackend) snapshot() hostCatalog { return *b.view.Load() }

// limitToHosts runs before the server accepts requests. Resolve selectors
// once: reusing a label or an address must not grant access to another host.
func (b *agentBackend) limitToHosts(selectors []string) error {
	if len(selectors) == 0 {
		return nil
	}
	catalog := b.snapshot()
	authorized := b.currentHosts()
	scope := make(map[string]bool, len(selectors))
	for _, selector := range selectors {
		selector = strings.TrimSpace(selector)
		if selector == "" {
			return errors.New("--host cannot be empty; choose a host open to agents in Motty")
		}
		if b.options.Reload.Restoring || b.options.Reload.Resume != "" {
			// On resume, --host contains only the originally selected IDs.
			// A deleted ID must never match another host's label.
			scope[selector] = true
			continue
		}
		var matches []string
		if host, ok := catalog.hostByCatalogID(selector); ok {
			if catalog.agentHosts[host.CatalogID] {
				matches = append(matches, host.CatalogID)
			}
		} else {
			for _, host := range authorized {
				endpoint, hasUser := strings.CutPrefix(selector, catalog.login(host)+"@")
				if selector == host.Label || strings.EqualFold(selector, host.Address) ||
					(hasUser && strings.EqualFold(endpoint, connectionAddressAndPort(host))) {
					matches = append(matches, host.CatalogID)
				}
			}
		}
		switch len(matches) {
		case 0:
			return fmt.Errorf("--host %q does not match an authorized host; choose one of the hosts open to agents in Motty", selector)
		case 1:
			scope[matches[0]] = true
		default:
			return fmt.Errorf("--host %q is ambiguous; use one of the matching host IDs: %s", selector, strings.Join(matches, ", "))
		}
	}
	b.hostScope = scope
	allowed := maps.Clone(catalog.agentHosts)
	maps.DeleteFunc(allowed, func(id string, _ bool) bool { return !scope[id] })
	catalog.agentHosts = allowed
	b.view.Store(&catalog)
	return nil
}

// readableHostHistory keeps a scoped or dynamic --all-hosts client from reading
// cached paths or output from hosts whose permission has since been revoked.
func (b *agentBackend) readableHostHistory(id string) bool {
	if b.hostScope != nil || b.options.AllHosts {
		return b.view.Load().agentHosts[id]
	}
	return true
}

// currentHosts returns the hosts of the catalog that are open to agents right
// now. A host keeps its run-local number for as long as this server runs, so a
// jump route keeps pointing at the same host. It reads no file:
// RefreshPermissions does that once per tool call.
func (b *agentBackend) currentHosts() []Host {
	return b.view.Load().agentHostList()
}

// RefreshPermissions re-reads the hosts open to agents from the saved state.
// The gate calls it once at the start of each tool call, so one call does one
// read however many times it consults the list. It never trusts a cached stamp:
// this set is a permission boundary, and a write that leaves the file's size
// and modification time looking the same must not keep a host open.
func (b *agentBackend) RefreshPermissions(ctx context.Context) error {
	// One read at a time: otherwise an older snapshot can land after a newer
	// one and reopen a host the user just closed.
	b.refreshMu.Lock()
	if ctx != nil && ctx.Err() != nil {
		b.refreshMu.Unlock()
		return ctx.Err()
	}
	key := localKey
	if b.options.webToken != "" {
		key = configstore.WebGrantsKey
	}
	grants, err := readAgentPermissions(ctx, b.options.StatePath, key)
	dropped, err := b.applyAgentGrantsLocked(ctx, grants, err)
	// Closing a connection can wait on a dial that holds entry.mu, so do it
	// after releasing refreshMu: otherwise a call with no host work at all waits
	// behind that dial.
	b.refreshMu.Unlock()
	b.finishClosing(dropped)
	return err
}

func agentReadCanceled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// applyAgentGrantsLocked reconciles a permission read with the host catalog.
// The caller holds refreshMu across both reads and publication.
func (b *agentBackend) applyAgentGrantsLocked(ctx context.Context, grants agentGrants, err error) ([]*agentEntry, error) {
	if err != nil {
		if agentReadCanceled(err) {
			return nil, err
		}
		// Only a passing failure keeps the last set. Everything else — a store
		// that is not this store, a malformed page, a parse error, a file that
		// is gone when it existed at startup, a newer format — is a definite
		// answer, because a permission boundary must not fail open.
		transient := errors.Is(err, configstore.ErrBusy)
		if errors.Is(err, os.ErrNotExist) {
			// A state this backend was built without (tests, an embedded
			// catalog) keeps its startup set: it never had a file to lose, and
			// a missing file is not a failure to report.
			if !b.stateKnown {
				return nil, nil
			}
			transient = false
		}
		if transient {
			// A passing read error (a busy lock, a half-written file) keeps the
			// last good set; closing on it would flap every open host. Say so:
			// a state that stays unreadable must not fail open in silence.
			if b.options.Log != nil {
				fmt.Fprintf(b.options.Log, "motty mcp-serve: keeping the hosts open to agents: %v\n", err)
			}
			// The caller must be able to refuse the call: a permission set that
			// could not be read is not a permission set that allows anything.
			return nil, err
		}
		grants = agentGrants{}
	}
	catalog, catalogErr := b.refreshCatalog(ctx)
	canceled := agentReadCanceled(catalogErr)
	allowFTP := b.options.webToken == "" && (catalogErr == nil || canceled)
	ssh, ftp := agentHostSet(grants.SSH), agentHostSet(grants.FTP)
	permitted := make(map[string]bool, len(ssh)+len(ftp))
	for _, host := range catalog.hosts {
		// An interrupted catalog read must not grant access to stale hosts
		// or stop unrelated work. Honor revocations from the completed grant
		// read by intersecting those grants with the previous permissions.
		if canceled && !catalog.agentHosts[host.CatalogID] {
			continue
		}
		if host.isSSH() && ssh[host.CatalogID] || host.Protocol == protocolFTP && allowFTP && ftp[host.CatalogID] {
			permitted[host.CatalogID] = true
		}
	}
	if b.hostScope != nil {
		maps.DeleteFunc(permitted, func(id string, _ bool) bool { return !b.hostScope[id] })
	}
	if catalogErr != nil && !canceled && b.options.webToken != "" {
		// Never route a Web approval to a stale catalog entry.
		permitted = nil
	}

	// Publish grants and host protocols together. A reader must never see
	// an SSH host paired with the previous FTP grant for the same ID.
	catalog.agentHosts = permitted
	b.view.Store(&catalog)
	dropped := b.closeUnpermitted(&catalog)
	if canceled || b.options.webToken != "" {
		return dropped, catalogErr
	}
	return dropped, nil
}

// refreshCatalog re-reads the hosts themselves, so a host created or edited in
// Motty after this server started is seen by an agent client that keeps the
// server running for days. It holds refreshMu. A read that fails keeps the last
// catalog: the permission set above is what decides who may be used, and a
// host this server cannot describe is simply not listed.
func (b *agentBackend) refreshCatalog(ctx context.Context) (hostCatalog, error) {
	old := b.snapshot()
	if !b.stateKnown {
		return old, nil
	}
	catalog, err := readAgentCatalogKeeping(ctx, b.options.StatePath, old.hosts)
	if err != nil {
		if b.options.Log != nil && !agentReadCanceled(err) {
			fmt.Fprintf(b.options.Log, "motty mcp-serve: keeping the hosts read earlier: %v\n", err)
		}
		return old, err
	}
	return catalog, nil
}

func (catalog *hostCatalog) permitsProtocol(id string, protocol hostProtocol) bool {
	if !catalog.agentHosts[id] {
		return false
	}
	host, ok := catalog.hostByCatalogID(id)
	return ok && host.Protocol == protocol
}

// closeUnpermitted closes a host that is no longer open to agents: its jobs and
// transfers are canceled, and its connection is closed. A host that a call is
// using right now is marked revoked instead: dropping its connection under that
// call would race with the read it is in the middle of, so release closes it
// when the last use ends.
func (b *agentBackend) closeUnpermitted(catalog *hostCatalog) []*agentEntry {
	b.mu.Lock()
	var dropped []*agentEntry
	for id, entry := range b.entries {
		if !catalog.permitsProtocol(id, protocolSSH) {
			delete(b.entries, id)
			dropped = append(dropped, entry)
		}
	}
	// Work is canceled by the new set, not by the entries that were dropped: a
	// transfer never writes an entry, so a host whose only work is an upload or
	// a download would otherwise keep running after it was closed.
	for _, job := range b.jobs {
		if job.entry != nil && !catalog.permitsProtocol(job.entry.host.CatalogID, protocolSSH) {
			job.cancel()
		}
	}
	for _, task := range b.transfers {
		if task.cancel == nil {
			continue
		}
		// A transfer's session is always its host's catalog id
		// (agent_transfers.go:180), so comparing labels would only reach
		// another host whose label happens to equal this id.
		if !catalog.permitsProtocol(task.value.Session, task.protocol) {
			task.cancel()
		}
	}
	for account := range b.ftpAccounts {
		if !catalog.permitsFTP(account.host) {
			account.cancel()
		}
	}
	b.mu.Unlock()
	return dropped
}

// finishClosing stops the entries closeUnpermitted dropped. It runs without
// refreshMu so a busy dial only delays the host being closed, not every call.
func (b *agentBackend) finishClosing(dropped []*agentEntry) {
	for _, entry := range dropped {
		entry.mu.Lock()
		if entry.active > 0 {
			entry.revoked = true
		} else {
			entry.stopIdle()
			entry.drop()
		}
		entry.mu.Unlock()
	}
}

type agentGrants struct {
	SSH []string `json:"agent_hosts,omitempty"`
	FTP []string `json:"agent_ftp_hosts,omitempty"`
}

// readAgentPermissions reads only the hosts the saved state opens to agents. It
// is cheaper than the whole catalog: no identity key file is inspected.
func readAgentPermissions(ctx context.Context, statePath, key string) (agentGrants, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := configstore.ReadLocal(ctx, statePath, configFormat, key)
	var grants agentGrants
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &grants)
	}
	return grants, err
}

// agentEntry is one host's connection and what it has open.
type agentEntry struct {
	backend *agentBackend
	host    Host

	mu         sync.Mutex // guards everything below, and is held while dialing
	conn       *sshconn.Conn
	webAddress string
	remote     sftpclient.Remote
	active     int // calls using the connection
	timer      *time.Timer
	// revoked is set when the host was closed to agents while a call was using
	// the connection; release drops it once that call is done.
	revoked bool
}

// Close ends every connection and every background job running on one.
func (b *agentBackend) Close() {
	b.mu.Lock()
	b.closed = true
	for account := range b.ftpAccounts {
		account.cancel()
	}
	entries := make([]*agentEntry, 0, len(b.entries))
	for _, entry := range b.entries {
		entries = append(entries, entry)
	}
	jobs := make([]*agentJob, 0, len(b.jobs))
	for _, job := range b.jobs {
		jobs = append(jobs, job)
	}
	b.mu.Unlock()
	b.transferCancel()
	b.transferGroup.Wait()
	b.notes.Close()
	b.hosts.Close()
	b.forwards.Close()
	for _, job := range jobs {
		job.cancel()
	}
	b.jobGroup.Wait()
	for _, entry := range entries {
		entry.mu.Lock()
		entry.stopIdle()
		entry.drop()
		entry.mu.Unlock()
	}
}

var (
	errAgentNoHost     = errors.New("no such host; call list_sessions")
	errAgentWhichHost  = errors.New("name a host: more than one is open to you; call list_sessions")
	errAgentNoTerminal = errors.New("these hosts have no terminal screen to read")
	errAgentNotOffered = errors.New("this server does not offer that")
	errAgentClosed     = errors.New("the server is shutting down")
	errAgentLowered    = errors.New("the user lowered the access level in Motty, so this cannot run; call tools/list for what is offered now")
)

// resolve finds the host a handle names: its id, or its label when that is
// unambiguous. An empty handle is the only host there is.
func (b *agentBackend) resolve(handle string) (Host, error) {
	hosts := b.currentHosts()
	if handle == "" {
		if len(hosts) == 1 {
			return hosts[0], nil
		}
		if len(hosts) == 0 {
			return Host{}, errAgentNoHost
		}
		return Host{}, errAgentWhichHost
	}
	for _, host := range hosts {
		if host.CatalogID == handle {
			return host, nil
		}
	}
	if b.hostScope != nil || b.options.AllHosts {
		// An out-of-scope ID cannot be reused as a label for a different host.
		catalog := b.snapshot()
		if _, knownID := catalog.hostByCatalogID(handle); knownID {
			return Host{}, errAgentNoHost
		}
	}
	var found []Host
	for _, host := range hosts {
		if host.Label == handle {
			found = append(found, host)
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return Host{}, errAgentNoHost
}

func (b *agentBackend) entryFor(host Host) (*agentEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errAgentClosed
	}
	// The permission set can change between resolve and here: a host closed in
	// that window must not get an entry.
	if !b.view.Load().permitsProtocol(host.CatalogID, protocolSSH) {
		return nil, errAgentNoHost
	}
	entry := b.entries[host.CatalogID]
	if entry == nil {
		entry = &agentEntry{backend: b, host: host}
		b.entries[host.CatalogID] = entry
	}
	return entry, nil
}

// acquire returns the host's connection, dialing it if there is none, and holds
// it open until release.
func (b *agentBackend) acquire(ctx context.Context, handle string) (*agentEntry, error) {
	host, err := b.resolve(handle)
	if err != nil {
		return nil, err
	}
	return b.acquireSSH(ctx, host)
}

func (b *agentBackend) acquireSSH(ctx context.Context, host Host) (*agentEntry, error) {
	if !host.isSSH() {
		return nil, errFTPTerminal
	}
	if err := b.checkWebTarget(ctx, host); err != nil {
		return nil, err
	}
	entry, err := b.entryFor(host)
	if err != nil {
		return nil, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	// A close can land while this call waited for entry.mu: check the set again
	// before dialing, so no connection is opened on a host that is now closed.
	if !b.view.Load().permitsProtocol(host.CatalogID, protocolSSH) {
		return nil, errAgentNoHost
	}
	if b.options.webToken != "" && entry.conn != nil && entry.webAddress != b.webTarget(host) {
		if entry.active > 0 {
			return nil, errWebTargetChanged
		}
		entry.drop()
	}
	if entry.conn == nil || entry.conn.Status().Phase != sshconn.PhaseConnected {
		entry.drop()
		conn, err := b.dial(ctx, host)
		if err != nil {
			return nil, err
		}
		entry.conn = conn
		if b.options.webToken != "" {
			entry.webAddress = b.webTarget(host)
		}
	}
	entry.active++
	entry.stopIdle()
	return entry, nil
}

func (entry *agentEntry) release() {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	entry.active--
	if entry.active == 0 && entry.revoked {
		entry.stopIdle()
		entry.drop()
	} else if entry.active == 0 && entry.conn != nil {
		entry.timer = time.AfterFunc(entry.backend.options.Idle, entry.expire)
	}
}

// expire closes a connection nobody has used for the idle time.
func (entry *agentEntry) expire() {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.active == 0 {
		entry.drop()
	}
}

func (entry *agentEntry) stopIdle() {
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
}

// drop closes the connection and the file client on it. The caller holds mu.
func (entry *agentEntry) drop() {
	if entry.remote != nil {
		_ = entry.remote.Close()
		entry.remote = nil
	}
	if entry.conn != nil {
		entry.conn.Close()
		entry.conn = nil
	}
}

// files returns the host's file client, opening it on first use.
func (entry *agentEntry) files() (sftpclient.Remote, error) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.remote != nil {
		if sftpclient.IsAlive(entry.remote) {
			return entry.remote, nil
		}
		_ = entry.remote.Close()
		entry.remote = nil
	}
	if entry.conn == nil {
		return nil, errors.New("the connection to the host closed")
	}
	remote, err := openRemoteFiles(realConn{entry.conn}, entry.host.Transfer)
	if err != nil {
		return nil, err
	}
	entry.remote = remote
	return remote, nil
}

// dropFilesIfDead forgets stale only when the underlying SFTP transport or SSH
// connection is no longer usable, preserving the shared remote across ordinary
// SFTP errors (such as missing files or permission denied).
func (entry *agentEntry) dropFilesIfDead(stale sftpclient.Remote, err error) {
	if stale == nil || !entry.sftpTransportBroken(stale, err) {
		return
	}
	entry.mu.Lock()
	matched := entry.remote == stale
	if matched {
		entry.remote = nil
	}
	entry.mu.Unlock()
	if matched {
		_ = stale.Close()
	}
}

func (entry *agentEntry) sftpTransportBroken(remote sftpclient.Remote, err error) bool {
	if !sftpclient.IsAlive(remote) {
		return true
	}
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	conn := entry.connection()
	return conn == nil || conn.Status().Phase != sshconn.PhaseConnected
}

func (b *agentBackend) Sessions(context.Context) ([]gate.SessionInfo, error) {
	listed := b.currentHosts()
	catalog := b.snapshot()
	sessions := make([]gate.SessionInfo, len(listed))
	for index, host := range listed {
		sessions[index] = gate.SessionInfo{
			ID: host.CatalogID, Title: host.agentTitle(), Ready: host.isSSH(),
			HostID: host.CatalogID, HostName: host.Label, HostGroup: normalizeHostGroupPath(host.Group),
			Address: catalog.login(host) + "@" + host.Address + ":" + strconv.Itoa(int(host.Port)),
		}
	}
	return sessions, nil
}

func (b *agentBackend) Hosts(context.Context) ([]gate.HostInfo, error) {
	listed := b.currentHosts()
	catalog := b.snapshot()
	hosts := make([]gate.HostInfo, 0, len(listed))
	for _, host := range listed {
		hosts = append(hosts, gate.HostInfo{
			ID: host.CatalogID, Title: host.agentTitle(),
			Address: catalog.login(host) + "@" + host.Address + ":" + strconv.Itoa(int(host.Port)),
			Group:   normalizeHostGroupPath(host.Group),
		})
	}
	return hosts, nil
}

func (b *agentBackend) ReadTerminal(context.Context, tools.TerminalReadArgs) (string, error) {
	return "", errAgentNoTerminal
}

// Send is unreachable here: a headless server has no terminal to type into and
// does not offer terminal_send. The interface keeps one contract for every
// door.
func (b *agentBackend) Send(context.Context, tools.TerminalSendArgs) (int, error) {
	return 0, errAgentNoTerminal
}

func (b *agentBackend) Exec(ctx context.Context, args tools.TerminalExecArgs) (gate.ExecResult, error) {
	entry, err := b.acquire(ctx, args.Session)
	if err != nil {
		return gate.ExecResult{}, err
	}
	defer entry.release()
	conn := entry.connection()
	if conn == nil {
		return gate.ExecResult{}, errors.New("the connection to the host closed")
	}
	limited, cancel := context.WithTimeout(ctx, execTimeout(args.TimeoutSeconds))
	defer cancel()
	result, err := conn.Exec(limited, args.Command, maxExecOutput)
	output := strings.ToValidUTF8(string(result.Output), "�")
	switch {
	case err == nil:
		return gate.ExecResult{Output: output, ExitCode: result.ExitCode, Truncated: result.Truncated}, nil
	case ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded):
		return gate.ExecResult{Output: output, Truncated: result.Truncated, TimedOut: true}, nil
	}
	return gate.ExecResult{}, err
}

func (b *agentBackend) ListDir(ctx context.Context, args tools.SFTPListArgs) ([]gate.FileEntry, error) {
	host, err := b.resolve(args.Session)
	if err != nil {
		return nil, err
	}
	if host.Protocol == protocolFTP {
		args.Session = host.CatalogID
		return (agentFTPFiles{backend: b, host: host}).ListDir(ctx, args)
	}
	entry, err := b.acquireSSH(ctx, host)
	if err != nil {
		return nil, err
	}
	defer entry.release()
	remote, err := entry.files()
	if err != nil {
		return nil, err
	}
	entries, err := listRemoteDir(remote, args.Path)
	if err != nil {
		entry.dropFilesIfDead(remote, err)
		return nil, err
	}
	return entries, nil
}

func (b *agentBackend) ReadFile(ctx context.Context, args tools.SFTPReadArgs) (string, bool, error) {
	host, err := b.resolve(args.Session)
	if err != nil {
		return "", false, err
	}
	if host.Protocol == protocolFTP {
		args.Session = host.CatalogID
		return (agentFTPFiles{backend: b, host: host}).ReadFile(ctx, args)
	}
	entry, err := b.acquireSSH(ctx, host)
	if err != nil {
		return "", false, err
	}
	defer entry.release()
	remote, err := entry.files()
	if err != nil {
		return "", false, err
	}
	text, truncated, err := readRemoteFile(remote, args.Path, args.MaxBytes)
	if err != nil {
		entry.dropFilesIfDead(remote, err)
		return "", false, err
	}
	return text, truncated, nil
}

func (b *agentBackend) WriteFile(ctx context.Context, args tools.SFTPWriteArgs) error {
	if !b.currentAccess().writes() {
		return errAgentNotOffered
	}
	host, err := b.resolve(args.Session)
	if err != nil {
		return err
	}
	if host.Protocol == protocolFTP {
		args.Session = host.CatalogID
		return (agentFTPFiles{backend: b, host: host}).WriteFile(ctx, args)
	}
	entry, err := b.acquireSSH(ctx, host)
	if err != nil {
		return err
	}
	defer entry.release()
	remote, err := entry.files()
	if err != nil {
		return err
	}
	if err := sftpclient.WriteFile(remote, args.Path, []byte(args.Content), args.Overwrite); err != nil {
		entry.dropFilesIfDead(remote, err)
		return err
	}
	return nil
}

func (b *agentBackend) Remove(ctx context.Context, args tools.SFTPRemoveArgs) error {
	if !b.currentAccess().writes() {
		return errAgentNotOffered
	}
	host, err := b.resolve(args.Session)
	if err != nil {
		return err
	}
	if host.Protocol == protocolFTP {
		args.Session = host.CatalogID
		return (agentFTPFiles{backend: b, host: host}).Remove(ctx, args)
	}
	entry, err := b.acquireSSH(ctx, host)
	if err != nil {
		return err
	}
	defer entry.release()
	remote, err := entry.files()
	if err != nil {
		return err
	}
	if err := sftpclient.Delete(remote, args.Path); err != nil {
		entry.dropFilesIfDead(remote, err)
		return err
	}
	return nil
}

var (
	errAgentVaultLocked = errors.New("the saved passwords are locked; unlock them in Motty and try again")
	errAgentVaultLegacy = errors.New("the saved passwords need the master password in Motty")
)

// Agent calls must never bring up a system unlock prompt.
func (b *agentBackend) openAgentVault() (*vault.Vault, error) {
	secrets, err := vault.Open(b.options.VaultPath, b.options.Keystore)
	if err != nil || secrets.Len() == 0 {
		return nil, err
	}
	switch err := secrets.PrepareIfUnlocked(); {
	case err == nil:
		return secrets, nil
	case errors.Is(err, vault.ErrKeystoreLocked):
		return nil, errAgentVaultLocked
	case errors.Is(err, vault.ErrNeedsConversion):
		return nil, errAgentVaultLegacy
	case errors.Is(err, vault.ErrKeystoreDenied) && b.options.Reload.Changed != nil && b.options.Reload.Changed():
		return nil, fmt.Errorf("%w. If you updated Motty, finish active tasks and collect their results before you restart this stdio server in your MCP client", err)
	default:
		return nil, err
	}
}

// agentSecrets defers a failed vault read until a credential is needed.
// A key file or SSH agent can still authenticate without a password.
type agentSecrets struct {
	vault   *vault.Vault
	openErr error
	keyErr  error
}

func (s *agentSecrets) Get(name string) (string, bool, error) {
	if s.openErr != nil {
		return "", false, fmt.Errorf("cannot open saved credentials: %w", s.openErr)
	}
	if s.vault == nil {
		return "", false, nil
	}
	value, found, err := s.vault.GetIfKeyLoaded(name)
	if err != nil {
		return "", false, fmt.Errorf("cannot read a saved credential: %w", err)
	}
	return value, found, nil
}

func (b *agentBackend) agentConnectEnv() (connectEnv, *agentSecrets, error) {
	secrets, err := b.openAgentVault()
	if err == errAgentVaultLocked || err == errAgentVaultLegacy {
		return connectEnv{}, nil, err
	}
	credentials := &agentSecrets{vault: secrets, openErr: err}
	env := connectEnv{
		ProxyLocked: errors.New("the saved proxy password is locked; unlock the saved passwords in Motty"),
		// A proxy command runs a program on this computer; an agent does not
		// get to start one.
		ProxyCommandRefused: errors.New("this host connects through a proxy command, which Motty does not run for agents"),
	}
	env.Passwords = credentials
	return env, credentials, nil
}

// dial connects to a host and answers every question the connection asks from
// the vault. It never asks a person: an unknown host key, a password or
// one-time code that is not saved, or a locked vault ends the attempt with a
// message that says what to do in Motty.
func (b *agentBackend) dial(ctx context.Context, host Host) (*sshconn.Conn, error) {
	if !host.isSSH() {
		return nil, errFTPTerminal
	}
	if err := b.checkWebTarget(ctx, host); err != nil {
		return nil, err
	}
	env, credentials, err := b.agentConnectEnv()
	if err != nil {
		return nil, err
	}
	secrets := credentials.vault
	changed := make(chan struct{}, 1)
	env.KnownHostsPath = b.options.KnownHostsPath
	env.Notify = func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	catalog := b.snapshot()
	if secrets != nil {
		// The keys kept in the vault are the agent's to use like the key files.
		stored := storedIdentities(secrets, uint32(len(catalog.identities))+1, keyMessagesIn(i18n.For(i18n.English)))
		identities := append(slices.Clone(catalog.identities), stored...)
		// A key file whose public half is locked is named by its saved
		// passphrase here too, or a host pinned to it would find no key.
		for index := range identities {
			nameIdentity(&identities[index], secrets)
		}
		catalog.identities = identities
	}
	config, _, valid := catalog.sshConfigFor(host, host, env)
	if !valid {
		return nil, fmt.Errorf("%s: its jump route is broken; fix it in Motty", host.Label)
	}
	conn := sshconn.Dial(config)
	limit := time.NewTimer(agentDialLimit)
	defer limit.Stop()
	var answered uint64
	var otpSent bool
	for {
		status := conn.Status()
		switch status.Phase {
		case sshconn.PhaseConnected:
			return conn, nil
		case sshconn.PhaseFailed, sshconn.PhaseClosed:
			conn.Close()
			if errors.Is(status.Err, sshconn.ErrAuthFailed) && credentials.keyErr != nil {
				return nil, fmt.Errorf("%s: %w", host.Label, credentials.keyErr)
			}
			return nil, explainAgentDial(host, status)
		}
		if status.Version != answered {
			answered = status.Version
			if err := b.answerAgentPrompt(conn, host, status, credentials, &otpSent); err != nil {
				conn.Cancel()
				return nil, fmt.Errorf("%s: %w", host.Label, err)
			}
		}
		select {
		case <-changed:
		case <-conn.Done():
		case <-limit.C:
			conn.Cancel()
			return nil, fmt.Errorf("%s: no answer within %s", host.Label, agentDialLimit)
		case <-ctx.Done():
			conn.Cancel()
			return nil, ctx.Err()
		}
	}
}

// answerAgentPrompt answers what the connection waits on, from the vault, or
// returns why it cannot. otpSent marks whether a one-time code has already been
// submitted for this connection, so a refused code is never tried again.
func (b *agentBackend) answerAgentPrompt(conn *sshconn.Conn, host Host, status sshconn.Status, secrets *agentSecrets, otpSent *bool) error {
	switch status.Phase {
	case sshconn.PhaseHostKeyPrompt:
		conn.RejectHostKey()
		if status.HostKey.Changed {
			return fmt.Errorf("%s: the host key changed (trusted %s, offered %s); confirm the change in the Motty window before agents can use this host",
				formatEndpoint(status.Endpoint), strings.Join(status.HostKey.Known, ", "), status.HostKey.Fingerprint)
		}
		return fmt.Errorf("the host key %s (%s) of %s is not trusted yet; connect to it once from the Motty window to trust it",
			status.HostKey.Fingerprint, status.HostKey.Type, status.HostKey.Address)
	case sshconn.PhasePasswordPrompt:
		who := formatEndpoint(status.Endpoint)
		catalog := b.snapshot()
		if isOTPQuestion(status.Questions) {
			if *otpSent {
				return fmt.Errorf("the one-time code for %s was refused; check its saved secret in Motty", who)
			}
			name := hostSecretName(catalog.secretOwner(host, status.Endpoint, status.EndpointRole), hostOTPPart)
			secret, _, err := secrets.Get(name)
			if err != nil {
				return err
			}
			if secret == "" {
				return fmt.Errorf("no one-time code secret is saved for %s; save one in Motty, or sign in another way", who)
			}
			parsed, err := otp.Parse(secret)
			if err != nil {
				return fmt.Errorf("the saved one-time code secret for %s is unusable; replace it in Motty", who)
			}
			conn.SubmitPassword(parsed.Code(time.Now()))
			*otpSent = true
			if parsed.Kind == otp.HOTP {
				_ = secrets.vault.Set(name, parsed.Next().String())
			}
			return nil
		}
		if status.Attempt > 1 {
			return fmt.Errorf("the saved password for %s was refused; update it in Motty", who)
		}
		if status.Round > 1 || !isPasswordQuestion(status.Questions, false) || catalog.passwordTOTPSecret(host, status.Endpoint, status.EndpointRole) != "" {
			return fmt.Errorf("%s asks for more than a password (a one-time code?), which an agent cannot answer", who)
		}
		password, _, err := secrets.Get(catalog.passwordSecret(host, status.Endpoint, status.EndpointRole))
		if err != nil {
			return err
		}
		if password == "" {
			return fmt.Errorf("no password is saved for %s; save one in Motty, or sign in with a key", who)
		}
		conn.SubmitPassword(password)
	case sshconn.PhaseKeyPassphrasePrompt:
		passphrase := ""
		if status.Attempt == 1 && status.IdentityPath != "" {
			var err error
			if passphrase, _, err = secrets.Get(passphraseSecretName(status.IdentityPath)); err != nil {
				secrets.keyErr = err // still try other identities
			}
		}
		if passphrase == "" {
			conn.SkipIdentity() // the other ways to sign in are still tried
		} else {
			conn.SubmitKeyPassphrase(passphrase)
		}
	}
	return nil
}

// explainAgentDial says why a connection ended, with what to do about it.
func explainAgentDial(host Host, status sshconn.Status) error {
	switch {
	case errors.Is(status.Err, sshconn.ErrHostKeyChanged):
		return fmt.Errorf("%s: the host key changed (trusted %s, offered %s); resolve it in Motty before agents can use this host",
			host.Label, strings.Join(status.HostKey.Known, ", "), status.HostKey.Fingerprint)
	case status.Err != nil:
		return fmt.Errorf("%s: %w", host.Label, status.Err)
	}
	return fmt.Errorf("%s: the connection closed", host.Label)
}

// QueryNote and EditNote serve the saved note library without a window. They
// never connect to a host or start synchronization; an edit is a compare-and-
// swap against the records another process may have changed.
func (b *agentBackend) QueryNote(ctx context.Context, a tools.NoteQueryArgs) (string, error) {
	return b.notes.Query(a)
}

func (b *agentBackend) EditNote(ctx context.Context, a tools.NoteEditArgs) (string, error) {
	return b.notes.Edit(a)
}

// QueryHosts and EditHost serve the saved host catalog without a window. Reading
// opens the store read-only; an edit is a compare-and-swap against the records
// another process may have changed, and never writes a secret.
func (b *agentBackend) QueryHosts(ctx context.Context, a tools.HostQueryArgs) (string, error) {
	return b.hosts.Query(ctx, a)
}

func (b *agentBackend) EditHost(ctx context.Context, a tools.HostEditArgs) (string, error) {
	return b.hosts.Edit(a, b.hostConnected)
}

// ListForwards and UpdateForward serve the saved port forwards without a window.
// A change is a compare-and-swap against the records another process may have
// changed, and Motty applies it when it next reloads its configuration.
func (b *agentBackend) ListForwards(ctx context.Context, a tools.ForwardListArgs) (string, error) {
	return b.forwards.List(a)
}

func (b *agentBackend) UpdateForward(ctx context.Context, a tools.ForwardUpdateArgs) (string, error) {
	return b.forwards.Update(a)
}

// CreateForward adds a saved forward through the configuration store. The host
// must be an authorized plain SSH host: a forward saved for another host is not
// something this server may create.
func (b *agentBackend) CreateForward(ctx context.Context, a tools.ForwardCreateArgs) (string, error) {
	for _, host := range b.currentHosts() {
		if host.CatalogID == a.HostID && host.isSSH() && !host.bootTerminal() {
			return b.forwards.Create(a, host)
		}
	}
	return hostFailureJSON("not_found", "no authorized plain SSH host has host_id %s; call list_hosts", a.HostID), nil
}

// RemoveForward deletes a saved forward through the configuration store.
func (b *agentBackend) RemoveForward(ctx context.Context, a tools.ForwardRemoveArgs) (string, error) {
	return b.forwards.Remove(a)
}

// hostConnected reports whether this server has an open connection to a catalog
// host, which makes deleting it unsafe while a call may be using it.
func (b *agentBackend) hostConnected(catalogID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, connected := b.entries[catalogID]
	return connected
}

// refreshTransferTool runs only when a transfer tool is missing from the
// current MCP catalog (for example while a slow mount is still finishing its
// restore probe or a first directory was just added to ai.db). Errors are
// audited here because server.callTool returns them before dispatch.
func (b *agentBackend) refreshTransferTool(ctx context.Context, name string, raw []byte) error {
	if name != tools.NameSFTPUpload && name != tools.NameSFTPDownload {
		return nil
	}
	if len(b.options.AllowedTools) > 0 && !slices.Contains(b.options.AllowedTools, name) {
		return nil
	}
	args, err := tools.DecodeTransfer(raw)
	if err != nil {
		return nil
	}
	if b.auditLog != nil {
		if err := b.refreshAccess(); err != nil {
			return nil
		}
	}
	verifyCtx, cancel := context.WithTimeout(ctx, savedRootVerifyTimeout)
	defer cancel()
	if _, err := b.waitPendingTransferRoot(ctx, verifyCtx, args.LocalPath); err != nil {
		if b.auditLog != nil {
			b.audit(ctx, b.auditLog, name, raw, gate.Result{Text: err.Error(), IsError: true})
		}
		return err
	}
	return nil
}

// dispatch runs each call through agentGate at the access level read just
// before it, and audits it. A level that cannot be read refuses the call.
func (b *agentBackend) dispatch(agentGate gate.Gate, log *store.Store) func(context.Context, string, []byte) gate.Result {
	return func(ctx context.Context, name string, raw []byte) gate.Result {
		if err := b.refreshAccess(); err != nil {
			result := gate.Result{Text: "the access level could not be read: " + err.Error(), IsError: true}
			b.audit(ctx, log, name, raw, result)
			return result
		}
		access := b.currentAccess()
		if b.options.Reload.Supervised && access.writes() && !access.allows(name) &&
			(name == tools.NameSFTPUpload || name == tools.NameSFTPDownload) &&
			(len(b.options.AllowedTools) == 0 || slices.Contains(b.options.AllowedTools, name)) {
			if args, err := tools.DecodeTransfer(raw); err == nil {
				verifyCtx, cancel := context.WithTimeout(ctx, savedRootVerifyTimeout)
				_, waitErr := b.waitPendingTransferRoot(ctx, verifyCtx, args.LocalPath)
				cancel()
				if waitErr != nil {
					result := gate.Result{Text: waitErr.Error(), IsError: true}
					b.audit(ctx, log, name, raw, result)
					return result
				}
				access = b.currentAccess()
			}
		}
		call := agentGate
		call.Mode = access.mode
		if b.options.webToken != "" {
			var targets approvedWebTargets
			ctx = context.WithValue(ctx, webApprovalKey{}, &targets)
			call.Approver = b.webApprover(raw, &targets)
		}
		result := gate.Result{Text: "tool is not enabled for this client", IsError: true, Denied: true}
		if access.allows(name) {
			result = call.Run(withCallAccess(ctx, access), name, raw)
		}
		b.audit(ctx, log, name, raw, result)
		return result
	}
}

// audited wraps the gate so that every call, refused ones too, leaves a line in
// the audit log.
func (b *agentBackend) audited(agentGate gate.Gate, log *store.Store) func(context.Context, string, []byte) gate.Result {
	return func(ctx context.Context, name string, raw []byte) gate.Result {
		result := agentGate.Run(ctx, name, raw)
		b.audit(ctx, log, name, raw, result)
		return result
	}
}

// audit records one call: when, which host, which tool, the command or path,
// and how it ended. Never the output.
func (b *agentBackend) audit(ctx context.Context, log *store.Store, name string, raw []byte, result gate.Result) {
	isSettings := name == tools.NameSettingsSearch || name == tools.NameSettingsSet
	isNote := name == tools.NameNoteQuery || name == tools.NameNoteEdit
	isHost := name == tools.NameHostQuery || name == tools.NameHostEdit
	isForward := name == tools.NameForwardList || name == tools.NameForwardUpdate || name == tools.NameForwardCreate || name == tools.NameForwardRemove
	var call struct {
		Session    string   `json:"session"`
		Sessions   []string `json:"sessions"`
		Command    string   `json:"command"`
		Path       string   `json:"path"`
		LocalPath  string   `json:"local_path"`
		RemotePath string   `json:"remote_path"`
		TransferID string   `json:"transfer_id"`
		JobID      string   `json:"job_id"`
		Cwd        string   `json:"cwd"`
		Data       string   `json:"data"`
		Enter      bool     `json:"enter"`
	}
	_ = json.Unmarshal(raw, &call)
	if call.JobID == "" && (name == tools.NameTerminalStart || name == tools.NameTerminalShellOpen) {
		var view struct {
			JobID string `json:"job_id"`
		}
		if json.Unmarshal(result.Structured, &view) == nil {
			call.JobID = view.JobID
		}
	}
	ids := call.Sessions
	if len(ids) == 0 && call.TransferID != "" {
		if transfers, err := b.Transfers(ctx, call.TransferID); err == nil && len(transfers) == 1 {
			ids = []string{transfers[0].Session}
		}
	}
	if len(ids) == 0 && call.JobID != "" {
		if job := b.findJob(call.JobID); job != nil {
			ids = []string{job.entry.host.CatalogID}
		}
	}
	if len(ids) == 0 && call.Session != "" {
		ids = []string{call.Session}
	}
	var hostIDs, labels []string
	for _, id := range ids {
		if host, err := b.resolve(id); err == nil {
			hostIDs, labels = append(hostIDs, host.CatalogID), append(labels, host.Label)
		} else {
			hostIDs, labels = append(hostIDs, id), append(labels, id)
		}
	}
	if len(ids) == 0 && !isSettings && !isNote && !isHost && !isForward && name != tools.NameListSessions && name != tools.NameListHosts {
		if host, err := b.resolve(""); err == nil { // the only host there is
			hostIDs, labels = []string{host.CatalogID}, []string{host.Label}
		}
	}
	outcome := store.AuditOK
	switch {
	case result.Denied:
		outcome = store.AuditRefused
	case result.IsError:
		outcome = store.AuditFailed
	}
	summary := call.Command
	if summary != "" && call.Cwd != "" {
		summary = "cwd=" + call.Cwd + ": " + summary
	}
	if summary == "" {
		summary = call.Path
	}
	if call.LocalPath != "" {
		summary = call.LocalPath + " <-> " + call.RemotePath
	}
	if call.TransferID != "" {
		summary = "transfer " + call.TransferID
	}
	if call.JobID != "" && summary == "" {
		summary = "job " + call.JobID
	}
	if name == tools.NameTerminalShellSend {
		// A PTY write can be a partial command or a response to a secret prompt.
		summary = fmt.Sprintf("job %q: %d bytes, enter=%t", call.JobID, len(call.Data), call.Enter)
	}
	if isSettings {
		hostIDs, labels, summary = nil, []string{"settings"}, ""
	}
	if isNote {
		hostIDs, labels = nil, []string{"notes"}
		summary = noteAuditSummary(name, raw)
	}
	if isHost {
		hostIDs, labels = nil, []string{"catalog"}
		summary = hostAuditSummary(name, raw)
	}
	if isForward {
		hostIDs, labels = nil, []string{"forwards"}
		summary = forwardAuditSummary(name, raw)
	}
	if b.options.httpClient != "" {
		summary = "[http " + b.options.httpClient + "] " + summary
	}
	_ = log.RecordAudit(store.AuditEntry{
		HostID: strings.Join(hostIDs, ","), HostLabel: strings.Join(labels, ", "),
		Tool: name, Summary: summary, Outcome: outcome,
	})
}

// noteAuditSummary names what a note call was about, never its body.
func noteAuditSummary(name string, raw []byte) string {
	switch name {
	case tools.NameNoteQuery:
		a, err := tools.DecodeNoteQuery(raw)
		if err != nil {
			return ""
		}
		parts := []string{a.Action}
		if a.ID != "" {
			parts = append(parts, a.ID)
		}
		if a.Query != "" {
			parts = append(parts, a.Query)
		}
		return strings.Join(parts, " ")
	case tools.NameNoteEdit:
		a, err := tools.DecodeNoteEdit(raw)
		if err != nil {
			return ""
		}
		parts := []string{a.Action}
		if a.ID != "" {
			parts = append(parts, a.ID)
		}
		if a.Title != nil {
			parts = append(parts, *a.Title)
		}
		if a.Name != nil {
			parts = append(parts, *a.Name)
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// forwardAuditSummary names which saved forward a call concerned, never its
// destination address.
func forwardAuditSummary(name string, raw []byte) string {
	switch name {
	case tools.NameForwardList:
		return "list"
	case tools.NameForwardCreate:
		a, err := tools.DecodeForwardCreate(raw)
		if err != nil {
			return ""
		}
		return "create " + a.Label
	case tools.NameForwardRemove:
		a, err := tools.DecodeForwardRemove(raw)
		if err != nil {
			return ""
		}
		return "remove " + strconv.FormatUint(uint64(a.ForwardID), 10)
	}
	a, err := tools.DecodeForwardUpdate(raw)
	if err != nil {
		return ""
	}
	return "update " + strconv.FormatUint(uint64(a.ForwardID), 10)
}

// hostAuditSummary names what a host catalog call was about, never an address or
// a secret.
func hostAuditSummary(name string, raw []byte) string {
	if name == tools.NameHostQuery {
		a, err := tools.DecodeHostQuery(raw)
		if err != nil {
			return ""
		}
		parts := []string{a.Action}
		if a.ID != "" {
			parts = append(parts, a.ID)
		}
		if a.Query != "" {
			parts = append(parts, a.Query)
		}
		return strings.Join(parts, " ")
	}
	a, err := tools.DecodeHostEdit(raw)
	if err != nil {
		return ""
	}
	parts := []string{a.Action}
	if a.HostID != "" {
		parts = append(parts, a.HostID)
	}
	if a.Name != nil {
		parts = append(parts, *a.Name)
	}
	if a.Label != nil {
		parts = append(parts, *a.Label)
	}
	return strings.Join(parts, " ")
}
