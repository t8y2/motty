package workbench

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

const desktopTransferRootSetting = "ai.mcp.transfer_root"

type desktopSFTPTarget struct {
	connection    Connection
	done          <-chan struct{}
	hostID, title string
	grant         *desktopSFTPHostGrant
}

type desktopSFTPTask struct {
	*agentTransfer
	owner, hostID string
	period        context.Context
	scope         *desktopSFTPScope
}

type desktopSFTPHostGrant struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func (hub *AIHub) desktopSFTPHostGrant(id string) *desktopSFTPHostGrant {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.fileHostGrants == nil {
		hub.fileHostGrants = make(map[string]*desktopSFTPHostGrant)
	}
	grant := hub.fileHostGrants[id]
	if grant == nil {
		ctx, cancel := context.WithCancel(hub.lifetime)
		grant = &desktopSFTPHostGrant{ctx, cancel}
		hub.fileHostGrants[id] = grant
	}
	return grant
}

// Host access is shared across desktop windows. A committed catalog change
// or reload from any of them invalidates the old grant, including in-flight
// transfers and approvals. Granting access again cannot revive old work.
func (hub *AIHub) revokeDesktopSFTPHostGrants(state *State) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for id, grant := range hub.fileHostGrants {
		if _, err := state.desktopMCPHost(id); err != nil {
			grant.cancel()
			delete(hub.fileHostGrants, id)
		}
	}
}

type desktopSFTPScope struct {
	root   agentTransferRoot
	ctx    context.Context
	cancel context.CancelFunc
}

// hub.mu must be held. Regranting a directory never revives requests admitted
// under a previous scope, and changing it does not interrupt terminal jobs.
func (hub *AIHub) setDesktopSFTPRootLocked(root agentTransferRoot) bool {
	if hub.fileScope != nil {
		if hub.fileScope.root == root {
			return false
		}
		hub.fileScope.cancel()
		hub.fileScope = nil
	} else if root.configured == "" {
		return false
	}
	if root.configured != "" {
		ctx, cancel := context.WithCancel(hub.lifetime)
		hub.fileScope = &desktopSFTPScope{root, ctx, cancel}
	}
	return true
}

func desktopSFTPTools() []tools.Spec {
	const schema = `{"type":"object","properties":{"session":{"type":"string","description":"Desktop SSH session ID from list_sessions."},"local_path":{"type":"string","description":"Absolute path under the configured Motty transfer root."},"remote_path":{"type":"string","description":"Absolute path on the SSH server."},"existing":{"type":"string","enum":["fail","replace"],"default":"fail","description":"Use replace to explicitly replace an existing destination after a successful copy."}},"required":["session","local_path","remote_path"],"additionalProperties":false}`
	return []tools.Spec{
		{Name: tools.NameSFTPUpload, Kind: tools.Write, Schema: json.RawMessage(schema), Description: "Queue a binary-safe SFTP upload over an authorized, connected desktop SSH session. Single files only. Set existing to replace to overwrite; defaults to fail. Returns a transfer_id; use transfer_status to check completion."},
		{Name: tools.NameSFTPDownload, Kind: tools.Write, Schema: json.RawMessage(schema), Description: "Queue a binary-safe SFTP download over an authorized, connected desktop SSH session. Single files only. Set existing to replace to overwrite; defaults to fail. Returns a transfer_id; use transfer_status to check completion."},
		{Name: tools.NameTransferStatus, Kind: tools.Read, Schema: json.RawMessage(`{"type":"object","properties":{"transfer_id":{"type":"string"}},"required":["transfer_id"],"additionalProperties":false}`), Description: "Check a desktop SFTP transfer from this MCP client session by its transfer_id."},
	}
}

func isDesktopSFTPTool(name string) bool {
	return name == tools.NameSFTPUpload || name == tools.NameSFTPDownload || name == tools.NameTransferStatus
}

func (hub *AIHub) desktopSFTPTarget(ctx context.Context, handle string) (desktopSFTPTarget, error) {
	window, local, err := hub.resolve(ctx, handle)
	if err != nil || local == "" {
		return desktopSFTPTarget{}, errors.New("provide a session ID from list_sessions")
	}
	return aiCall(window.state, ctx, func() (desktopSFTPTarget, error) {
		state := window.state
		if state.appAccessBlocked() {
			return desktopSFTPTarget{}, errAppLocked
		}
		s, err := state.aiSession(local)
		if err != nil || s.conn == nil || s.term == nil || !aiSessionInfo(s).Ready || !s.hasServer() || s.phase != sshconn.PhaseConnected ||
			!s.host.isSSH() || s.host.mosh() || s.host.et() || s.host.Transfer == transferSCP {
			return desktopSFTPTarget{}, errors.New("SFTP transfers require a connected desktop SSH session with SFTP enabled")
		}
		id := s.savedCatalogID()
		if _, err := state.desktopMCPHost(id); err != nil {
			return desktopSFTPTarget{}, err
		}
		return desktopSFTPTarget{s.conn, s.term.shell.Done(), id, s.Title, hub.desktopSFTPHostGrant(id)}, nil
	})
}

func (hub *AIHub) runDesktopSFTPTool(ctx context.Context, name string, raw []byte) gate.Result {
	access := hub.gate()
	hub.mu.Lock()
	scope := hub.fileScope
	hub.mu.Unlock()
	if access.Mode == gate.ModeObserve || scope == nil {
		return gate.Result{Text: "desktop SFTP transfer requires Ask or Allow all and a configured local transfer directory", IsError: true, Denied: true}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(scope.ctx, cancel)()
	if name == tools.NameTransferStatus {
		query, err := tools.DecodeTransferQuery(raw, true)
		if err != nil {
			return desktopHostFailure(err)
		}
		return hub.desktopSFTPStatus(ctx, query.TransferID)
	}
	args, err := tools.DecodeTransfer(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	if args.Session == "" || !path.IsAbs(args.RemotePath) || path.Clean(args.RemotePath) != args.RemotePath || args.RemotePath == "/" ||
		args.Recursive || args.Wait || (args.Existing != "fail" && args.Existing != "replace") {
		return desktopHostFailure(errors.New("provide an explicit session, an absolute normalized remote file path, and existing=fail or existing=replace (no recursive or wait options)"))
	}
	target, err := hub.desktopSFTPTarget(ctx, args.Session)
	if err != nil {
		return desktopHostFailure(err)
	}
	defer context.AfterFunc(target.grant.ctx, cancel)()
	upload := name == tools.NameSFTPUpload
	args.LocalPath, err = resolveTransferPath([]agentTransferRoot{scope.root}, args.LocalPath, upload, false)
	if err != nil {
		return desktopHostFailure(err)
	}
	direction := "Download"
	if upload {
		direction = "Upload"
	}
	policy, level := "Existing files will not be overwritten.", risk.Medium
	if args.Existing == "replace" {
		policy, level = "Replace the existing destination after a successful copy.", risk.High
	}
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.Write, Session: args.Session, SessionLabel: target.title,
		Summary:    fmt.Sprintf("%s one file over SFTP\nLocal: %s\nRemote: %s\n%s", direction, args.LocalPath, args.RemotePath, policy),
		Assessment: risk.Assessment{Level: level},
	}); denied != nil {
		return *denied
	}
	current, err := hub.desktopSFTPTarget(ctx, args.Session)
	if err != nil {
		return desktopHostFailure(err)
	}
	if current.done != target.done || current.grant != target.grant {
		return desktopHostFailure(errors.New("target connection changed during approval; start a new transfer"))
	}
	if callEnded(ctx) {
		return desktopHostFailure(context.Canceled)
	}
	value, err := hub.queueDesktopSFTP(ctx, scope, current, args, upload)
	return desktopSFTPResult(value, err)
}

func desktopSFTPResult(value gate.Transfer, err error) gate.Result {
	if err != nil {
		return desktopHostFailure(err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return desktopHostFailure(err)
	}
	return gate.Result{Text: string(data), Structured: data}
}

func (hub *AIHub) desktopSFTPStatus(ctx context.Context, id string) gate.Result {
	hub.mu.Lock()
	var found *desktopSFTPTask
	for _, task := range hub.fileTasks {
		if task.value.ID == id && task.owner == gate.OutputOwner(ctx) && task.period == hub.calls && task.scope == hub.fileScope {
			found = task
			break
		}
	}
	hub.mu.Unlock()
	if found != nil {
		// Session/catalog consent is checked again before exposing any local paths.
		if hub.desktopSFTPStatusAllowed(ctx, found) {
			found.mu.Lock()
			// Report a terminal state only when the worker has settled and
			// the destination is no longer reserved by this task.
			state, message := found.value.State, found.value.Error
			found.updateLocked()
			if !found.done {
				found.value.State, found.value.Error = state, message
			}
			value := found.value
			found.mu.Unlock()
			return desktopSFTPResult(value, nil)
		}
	}
	return desktopHostFailure(errors.New("unknown or inaccessible transfer_id"))
}

// The SSH tab may already be disconnected. Status still works if the
// owning window and the saved host's authorization are intact.
func (hub *AIHub) desktopSFTPStatusAllowed(ctx context.Context, task *desktopSFTPTask) bool {
	window, _, err := hub.resolve(ctx, task.value.Session)
	if err != nil {
		return false
	}
	allowed, err := aiCall(window.state, ctx, func() (bool, error) {
		if window.state.appAccessBlocked() {
			return false, nil
		}
		_, err := window.state.desktopMCPHost(task.hostID)
		return err == nil, nil
	})
	return err == nil && allowed && !callEnded(ctx)
}

func (hub *AIHub) queueDesktopSFTP(ctx context.Context, scope *desktopSFTPScope, target desktopSFTPTarget, args tools.TransferArgs, upload bool) (gate.Transfer, error) {
	period, _ := ctx.Value(hubCallsKey{}).(context.Context)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if period == nil || period != hub.calls || scope != hub.fileScope || target.grant.ctx.Err() != nil || callEnded(ctx) {
		return gate.Transfer{}, context.Canceled
	}
	active, oldestDone := 0, -1
	for i, t := range hub.fileTasks {
		t.mu.Lock()
		done := t.done
		conflict := !done && ((t.value.Direction == "download" || !upload) && localTransferOverlap(t.value.LocalPath, args.LocalPath) ||
			t.hostID == target.hostID && (t.value.Direction == "upload" || upload) && remoteTransferOverlap(t.value.RemotePath, args.RemotePath))
		t.mu.Unlock()
		if conflict {
			return gate.Transfer{}, errors.New("a transfer with an overlapping path is active")
		}
		if !done {
			active++
		} else if oldestDone < 0 {
			oldestDone = i
		}
	}
	if active >= maxActiveAgentTransfers {
		return gate.Transfer{}, errors.New("four transfers are active; wait for one to finish")
	}
	if len(hub.fileTasks) >= maxAgentTransfers {
		copy(hub.fileTasks[oldestDone:], hub.fileTasks[oldestDone+1:])
		hub.fileTasks[len(hub.fileTasks)-1] = nil
		hub.fileTasks = hub.fileTasks[:len(hub.fileTasks)-1]
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return gate.Transfer{}, err
	}
	direction := "download"
	if upload {
		direction = "upload"
	}
	value := gate.Transfer{ID: "http-" + hex.EncodeToString(nonce[:]), Session: args.Session, Direction: direction, LocalPath: args.LocalPath, RemotePath: args.RemotePath, State: "queued", Protocol: "sftp"}
	if err := hub.auditDesktopSFTP(target, value, "transfer_queued", store.AuditOK); err != nil {
		return gate.Transfer{}, fmt.Errorf("cannot audit transfer; nothing was started: %w", err)
	}
	workCtx, cancel := context.WithCancel(target.grant.ctx)
	stopPeriod := context.AfterFunc(period, cancel)
	stopScope := context.AfterFunc(scope.ctx, cancel)
	task := &desktopSFTPTask{agentTransfer: &agentTransfer{value: value}, owner: gate.OutputOwner(ctx), hostID: target.hostID, period: period, scope: scope}
	hub.fileTasks = append(hub.fileTasks, task)
	go func() {
		defer cancel()
		defer stopPeriod()
		defer stopScope()
		// An active transfer retains its authorized connection, never a reconnect.
		go func() {
			select {
			case <-target.done:
				cancel()
			case <-workCtx.Done():
			}
		}()
		err := hub.runDesktopSFTP(workCtx, task, target, args, upload)
		task.mu.Lock()
		task.worker = nil
		task.value.BytesPerSecond = 0
		switch {
		case err == nil:
			task.value.State = "completed"
		case workCtx.Err() != nil || errors.Is(err, context.Canceled):
			task.value.State, task.value.Error = "canceled", context.Canceled.Error()
		default:
			task.value.State, task.value.Error = "failed", err.Error()
		}
		finished := task.value
		task.done = true
		task.mu.Unlock()
		outcome := store.AuditOK
		if err != nil {
			outcome = store.AuditFailed
		}
		_ = hub.auditDesktopSFTP(target, finished, "transfer_finished", outcome)
	}()
	return value, nil
}

func (hub *AIHub) auditDesktopSFTP(t desktopSFTPTarget, value gate.Transfer, tool string, outcome string) error {
	db, err := store.Open(hub.path)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.RecordAudit(store.AuditEntry{At: time.Now(), HostID: t.hostID, HostLabel: t.title, Tool: tool,
		Summary: fmt.Sprintf("%s %s %s <-> %s [%s]", value.ID, value.Direction, value.LocalPath, value.RemotePath, value.State), Outcome: outcome})
}

func (conn realConn) openDesktopSFTP(ctx context.Context) (sftpclient.Remote, error) {
	client, err := conn.Conn.SessionClient(ctx)
	if err != nil {
		return nil, err
	}
	return sftpclient.OpenContext(ctx, client)
}

func (hub *AIHub) runDesktopSFTP(ctx context.Context, task *desktopSFTPTask, target desktopSFTPTarget, args tools.TransferArgs, upload bool) error {
	if err := errors.Join(ctx.Err(), task.scope.ctx.Err(), task.period.Err()); err != nil {
		return err
	}
	task.mu.Lock()
	task.value.State = "connecting"
	task.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Real desktop SSH connections open on their primary SSH transport here.
	// A fresh login could point at a different asset on an access gateway.
	var remote sftpclient.Remote
	var err error
	switch conn := target.connection.(type) {
	case interface {
		openDesktopSFTP(context.Context) (sftpclient.Remote, error)
	}:
		remote, err = conn.openDesktopSFTP(ctx)
	default:
		remote, err = target.connection.OpenSFTP()
	}
	if err != nil {
		return fmt.Errorf("could not open SFTP on the selected SSH connection: %w", err)
	}
	defer remote.Close()
	checked, err := resolveTransferPath([]agentTransferRoot{task.scope.root}, args.LocalPath, upload, false)
	if err != nil {
		return err
	}
	current, err := hub.desktopSFTPTarget(ctx, args.Session)
	if err != nil {
		return err
	}
	if current.done != target.done || current.grant != target.grant {
		return errors.New("target connection changed before the transfer started")
	}
	if err := errors.Join(ctx.Err(), task.scope.ctx.Err(), task.period.Err()); err != nil {
		return err
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	worker.SetParallel(1)
	defer func() { worker.Close(); <-worker.Done() }()
	policy := sftpclient.ExistingFail
	if args.Existing == "replace" {
		policy = sftpclient.ExistingReplace
	}
	var queued bool
	if upload {
		_, queued = worker.QueueIsolatedUpload(checked, args.RemotePath, policy)
	} else {
		_, queued = worker.QueueDownload(args.RemotePath, checked, false, policy)
	}
	if !queued {
		return errors.New("transfer worker refused the task")
	}
	task.mu.Lock()
	task.worker, task.value.State = worker, "running"
	task.mu.Unlock()
	select {
	case result := <-worker.Results():
		task.mu.Lock()
		task.updateLocked()
		task.mu.Unlock()
		return result.Err
	case <-ctx.Done():
		return ctx.Err()
	}
}
