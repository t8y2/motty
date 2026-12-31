package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/vivaui/viva/app"
	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

// The access level of `motty mcp-serve` follows the settings page while the
// server runs, the way the hosts opened to agents do: the client owns the
// process and may keep it for days, so a level read once at startup would leave
// a lowered level unenforced until the client happened to restart it. The level
// is read again before every tool call, which is what enforces it, and the
// directory of ai.db is watched so the client is told at once when the tools it
// may call changed (MCP notifications/tools/list_changed): a tool that is not
// listed is never called, so waiting for the next call would never offer it.

const mcpCommandBlocklistSetting = "ai.mcp.command_blocklist"

func reloadMCPCommandBlocklist(previous gate.CommandBlocklist, source string) gate.CommandBlocklist {
	if previous.Source() == source {
		return previous
	}
	// The parser returns a policy that refuses execution if the saved value
	// is invalid. The settings editor still lets the user repair the value.
	blocklist, _ := gate.ParseCommandBlocklist(source)
	return blocklist
}

// agentAccess is what the user allows agents to do, as last read: the level and
// the local directories file transfers may use. A value is never changed once
// published.
type agentAccess struct {
	mode      gate.Mode
	blocklist gate.CommandBlocklist
	catalog   []tools.Spec
	// roots are the --transfer-root directories, then those allowed on the
	// settings page that the command line does not already name.
	roots []agentTransferRoot
}

// writes reports whether files may be changed: only under full access.
func (access *agentAccess) writes() bool { return access.mode == gate.ModeAllowAll }

// offers is what decides the catalog the access offers.
func (access *agentAccess) offers(options AgentOptions) tools.HeadlessOptions {
	scoped := len(options.HostSelectors) > 0 || (options.httpClient != "" && options.httpClient != desktopHTTPClient)
	return tools.HeadlessOptions{
		Commands:   access.mode != gate.ModeObserve,
		WriteFiles: access.writes(),
		LocalFiles: len(access.roots) > 0,
		Sudo:       access.writes() && (options.AllowSudo || options.SudoNoPassword),
		Shell:      access.writes() && options.AllowShell && !access.blocklist.Enabled(),
		Notes:      !scoped,
		NoteWrites: access.writes(),
		Hosts:      access.writes() && !scoped,
		Forwards:   access.writes() && !scoped,
	}
}

func (options AgentOptions) validateAccess() error {
	switch options.AccessLimit {
	case "", "observe", "ask", "allow-all":
	default:
		return errors.New("--access must be observe, ask or allow-all")
	}
	if options.AllowSudo && options.SudoNoPassword {
		return errors.New("choose only one of --allow-sudo and --sudo-nopasswd")
	}
	if (options.AllowSudo || options.SudoNoPassword) && len(options.HostSelectors) == 0 && !options.AllHosts {
		return errors.New("--allow-sudo and --sudo-nopasswd require --all-hosts or an explicit --host")
	}
	return nil
}

func (access *agentAccess) allows(name string) bool {
	return slices.ContainsFunc(access.catalog, func(spec tools.Spec) bool { return spec.Name == name })
}

// agentModeRank orders the levels from least to most allowed.
func agentModeRank(mode gate.Mode) int {
	switch mode {
	case gate.ModeAsk:
		return 1
	case gate.ModeAllowAll:
		return 2
	}
	return 0
}

// agentInstructions do not depend on the level: a client reads them once, when
// it connects, and the level can change afterwards.
const agentInstructions = "Tools to work on the saved hosts the user opened to you in Motty. Call list_hosts or list_sessions to get a host id. " +
	"A host connects when you first use it. FTP/FTPS hosts accept only sftp_* file tools, never commands or shells. Ordinary commands keep no state. If offered, terminal_shell_open starts a private persistent shell; use terminal_shell_send, terminal_poll and terminal_stop with its job_id. Never send passwords. terminal_sudo_exec runs a separate privileged command. " +
	"What the tools may do follows the access level the user sets in Motty, and the tool list changes with it while this server runs. " +
	"Nobody can approve anything here: under the read-only and command levels a call that would need approval is refused; " +
	"under full access, commands, file changes and note edits run without approval, and a note edit also writes the Markdown file a linked note points to. " +
	"terminal_start, when offered, runs a command in the background and returns a job id at once; read it with terminal_poll and end it with terminal_stop, so a long command does not hold up the conversation. " +
	"note_query searches the user's local note library; note_edit changes it and is offered only with full access. " +
	"host_query reads the saved host catalog and host_edit creates, changes or removes hosts and groups; both are offered only with full access, never return a secret, and a host created through them is not opened to agents by default. " +
	"forward_list reads the saved port forwards; forward_update, forward_create and forward_remove change destinations and add or remove forwards; all are offered only with full access and save through the configuration store for Motty to apply. " +
	"File transfer tools (sftp_upload, sftp_download, transfer_cancel) are offered only under full access with a local directory allowed under Settings > MCP > Without Motty open (stdio), or with the server started with --transfer-root <local directory>."

// callAccessKey carries the access a call was let through under.
type callAccessKey struct{}

func withCallAccess(ctx context.Context, access *agentAccess) context.Context {
	return context.WithValue(ctx, callAccessKey{}, access)
}

// loweredSince reports whether the level is now below the one ctx's call was
// let through under.
func (b *agentBackend) loweredSince(ctx context.Context) bool {
	at, ok := ctx.Value(callAccessKey{}).(*agentAccess)
	return ok && agentModeRank(b.currentAccess().mode) < agentModeRank(at.mode)
}

// readOnlyAccess is the access of a backend that has read none.
var readOnlyAccess = &agentAccess{mode: gate.ModeObserve}

// currentAccess is the access as last read. A backend that never read one
// (tests that build it directly) allows reading only.
func (b *agentBackend) currentAccess() *agentAccess {
	if access := b.access.Load(); access != nil {
		return access
	}
	return readOnlyAccess
}

// refreshAccess reads the level and the allowed directories from ai.db and
// publishes them. An error leaves the last access in place for the caller to
// refuse on: a level that could not be read allows nothing new.
func (b *agentBackend) refreshAccess() error {
	if b.auditLog == nil {
		return errors.New("the settings cannot be read")
	}
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	if b.options.webToken != "" {
		return b.refreshWebAccessLocked()
	}
	modeKey, rootsKey := agentModeSetting, agentTransferRootsSetting
	if name := b.options.httpClient; name != "" {
		modeKey, rootsKey = "ai.mcp.mode", desktopTransferRootSetting
		if expected := b.options.httpRecord; expected != "" {
			record, _, err := b.auditLog.Setting(httpClientPrefix + name)
			if err != nil {
				return err
			}
			if record != expected {
				b.transferCancel()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeObserve})
				return errors.New("HTTP client authorization has changed")
			}
		}
	}
	settings, err := store.ReadSettingsFrom(b.auditLog, modeKey, rootsKey, mcpCommandBlocklistSetting)
	if err != nil {
		return err
	}
	saved := settings[rootsKey]
	// A saved list is checked when it changes, not on every call: a folder
	// that is gone is reported once, and a path is checked again when used.
	if b.savedRoots == nil || saved != *b.savedRoots {
		b.savedRoots = &saved
		if b.options.httpClient == "" {
			b.savedRootsUsable = savedTransferRoots(saved, b.options.Log)
		} else {
			b.savedRootsUsable, _ = validateTransferRoots([]string{saved})
		}
	}
	level := mcpModeFromSetting(settings[modeKey])
	if limit := b.options.AccessLimit; limit != "" && agentModeRank(mcpModeFromSetting(limit)) < agentModeRank(level) {
		level = mcpModeFromSetting(limit)
	}
	b.applyAccessLocked(&agentAccess{
		mode:      level,
		blocklist: reloadMCPCommandBlocklist(b.currentAccess().blocklist, settings[mcpCommandBlocklistSetting]),
		roots:     mergeTransferRoots(b.commandRoots, b.savedRootsUsable),
	})
	return nil
}

// applyAccessLocked publishes next. Lowering the level cancels the background
// work the earlier one started: a job or transfer that ran without approval
// must not keep running once the user took that away. A transfer whose folder
// was removed is canceled too. The caller holds accessMu.
func (b *agentBackend) applyAccessLocked(next *agentAccess) {
	previous := b.currentAccess()
	changed := previous.catalog == nil || previous.offers(b.options) != next.offers(b.options)
	next.catalog = previous.catalog
	if changed {
		next.catalog = b.toolCatalog(next.offers(b.options))
	}
	b.access.Store(next)
	lowered := agentModeRank(next.mode) < agentModeRank(previous.mode)
	b.mu.Lock()
	if lowered {
		for account := range b.ftpAccounts {
			account.cancel()
		}
	}
	rawDisabled := next.blocklist.Enabled() && !previous.blocklist.Enabled()
	if lowered || rawDisabled {
		for _, job := range b.jobs {
			if lowered || job.interactive {
				job.cancel()
			}
		}
	}
	for _, task := range b.transfers {
		task.mu.Lock()
		if task.cancel != nil && task.workingLocked() && (lowered || !withinTransferRoots(task.value.LocalPath, next.roots)) {
			task.value.CancelRequested = true
			task.cancel()
		}
		task.mu.Unlock()
	}
	b.mu.Unlock()
	if b.accessChanged != nil && changed {
		b.accessChanged(next)
	}
}

func (b *agentBackend) toolCatalog(options tools.HeadlessOptions) []tools.Spec {
	catalog := tools.Headless(options)
	if len(b.options.HostSelectors) == 0 && b.options.webToken == "" {
		catalog = append(catalog, tools.SettingsSpecs(false)...)
	}
	if allowed := b.options.AllowedTools; len(allowed) > 0 {
		catalog = slices.DeleteFunc(catalog, func(spec tools.Spec) bool {
			return !slices.Contains(allowed, spec.Name)
		})
	}
	return catalog
}

// withinTransferRoots reports whether a transfer's local path, which
// transferPath resolved under one of the roots, is still under one.
func withinTransferRoots(local string, roots []agentTransferRoot) bool {
	for _, root := range roots {
		relative, err := filepath.Rel(root.resolved, local)
		if err == nil && (relative == "." || filepath.IsLocal(relative)) {
			return true
		}
	}
	return false
}

// watchAccess reads the access again whenever ai.db changes, so a client is
// told about a new level without making a call first. It returns the function
// that stops watching. Where the system offers no directory watch, the level is
// still enforced on every call; only the list a client sees waits for the next
// one.
func (b *agentBackend) watchAccess() (stop func()) {
	database := filepath.Base(b.options.AIDatabasePath)
	wake := make(chan struct{}, 1)
	watch, err := app.WatchDirectory(filepath.Dir(b.options.AIDatabasePath), func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	if err != nil {
		fmt.Fprintln(b.options.Log, "motty mcp-serve: a changed access level reaches the tool list at the next call:", err)
		return func() {}
	}
	done := make(chan struct{})
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		var names []string
		for {
			select {
			case <-done:
				return
			case <-wake:
			}
			changes := watch.Changes(names[:0])
			names = changes.Names
			relevant := changes.Resync
			for _, name := range changes.Names {
				// ai.db, or its journal while a write is under way.
				relevant = relevant || strings.HasPrefix(name, database)
			}
			if changes.Resync || slices.ContainsFunc(changes.Names, func(name string) bool {
				return strings.HasPrefix(name, filepath.Base(b.options.StatePath))
			}) {
				_ = b.RefreshPermissions(b.transferCtx)
			}
			if !relevant {
				continue
			}
			if err := b.refreshAccess(); err != nil {
				fmt.Fprintln(b.options.Log, "motty mcp-serve: keeping the access level read earlier:", err)
			}
		}
	}()
	return func() {
		close(done)
		watch.Close()
		group.Wait()
	}
}
