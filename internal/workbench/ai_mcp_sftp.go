package workbench

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

const desktopTransferRootEnv = "MOTTY_HTTP_MCP_TRANSFER_ROOT"

type desktopSFTPTarget struct {
	connection    Connection
	done          <-chan struct{}
	hostID, title string
}

type desktopSFTPTask struct {
	*agentTransfer
	owner, hostID string
	period        context.Context
}

func desktopTransferRoots() []agentTransferRoot {
	if dir := os.Getenv(desktopTransferRootEnv); dir != "" {
		roots, err := validateTransferRoots([]string{dir})
		if err == nil {
			return roots
		}
	}
	return nil
}

func desktopSFTPTools() []tools.Spec {
	const schema = `{"type":"object","properties":{"session":{"type":"string","description":"Desktop SSH session ID from list_sessions."},"local_path":{"type":"string","description":"Absolute path under the configured Motty transfer root."},"remote_path":{"type":"string","description":"Absolute path on the SSH server."}},"required":["session","local_path","remote_path"],"additionalProperties":false}`
	return []tools.Spec{
		{Name: tools.NameSFTPUpload, Kind: tools.Write, Schema: json.RawMessage(schema), Description: "Queue a binary-safe SFTP upload over an authorized, connected desktop SSH session. Single files only. Never overwrites. Returns a transfer_id; use transfer_status to check completion."},
		{Name: tools.NameSFTPDownload, Kind: tools.Write, Schema: json.RawMessage(schema), Description: "Queue a binary-safe SFTP download over an authorized, connected desktop SSH session. Single files only. Never overwrites. Returns a transfer_id; use transfer_status to check completion."},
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
		return desktopSFTPTarget{s.conn, s.term.shell.Done(), id, s.Title}, nil
	})
}

func (hub *AIHub) runDesktopSFTPTool(ctx context.Context, name string, raw []byte) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve || len(hub.fileRoots) == 0 {
		return gate.Result{Text: "desktop SFTP transfer requires Ask or Allow all and a configured local transfer directory", IsError: true, Denied: true}
	}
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
		args.Recursive || args.Wait || args.Existing != "fail" {
		return desktopHostFailure(errors.New("provide an explicit session, an absolute normalized remote file path, and no transfer options"))
	}
	target, err := hub.desktopSFTPTarget(ctx, args.Session)
	if err != nil {
		return desktopHostFailure(err)
	}
	upload := name == tools.NameSFTPUpload
	args.LocalPath, err = resolveTransferPath(hub.fileRoots, args.LocalPath, upload, false)
	if err != nil {
		return desktopHostFailure(err)
	}
	direction := "Download"
	if upload {
		direction = "Upload"
	}
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.Write, Session: args.Session, SessionLabel: target.title,
		Summary:    fmt.Sprintf("%s one file over SFTP\nLocal: %s\nRemote: %s\nExisting files will not be overwritten.", direction, args.LocalPath, args.RemotePath),
		Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	current, err := hub.desktopSFTPTarget(ctx, args.Session)
	if err != nil {
		return desktopHostFailure(err)
	}
	if current.done != target.done || current.hostID != target.hostID {
		return desktopHostFailure(errors.New("target connection changed during approval; start a new transfer"))
	}
	if callEnded(ctx) {
		return desktopHostFailure(context.Canceled)
	}
	value, err := hub.queueDesktopSFTP(ctx, current, args, upload)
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
		if task.value.ID == id && task.owner == gate.OutputOwner(ctx) && task.period == hub.calls {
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

func (hub *AIHub) queueDesktopSFTP(ctx context.Context, target desktopSFTPTarget, args tools.TransferArgs, upload bool) (gate.Transfer, error) {
	period, _ := ctx.Value(hubCallsKey{}).(context.Context)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if period == nil || period != hub.calls || callEnded(ctx) {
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
	workCtx, cancel := context.WithCancel(period)
	task := &desktopSFTPTask{agentTransfer: &agentTransfer{value: value}, owner: gate.OutputOwner(ctx), hostID: target.hostID, period: period}
	hub.fileTasks = append(hub.fileTasks, task)
	go func() {
		defer cancel()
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
		case workCtx.Err() != nil:
			task.value.State, task.value.Error = "canceled", workCtx.Err().Error()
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

func (hub *AIHub) runDesktopSFTP(ctx context.Context, task *desktopSFTPTask, target desktopSFTPTarget, args tools.TransferArgs, upload bool) error {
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
	case realConn:
		client, clientErr := conn.Conn.SessionClient(ctx)
		if clientErr != nil {
			return clientErr
		}
		remote, err = sftpclient.Open(client)
	default:
		remote, err = target.connection.OpenSFTP()
	}
	if err != nil {
		return fmt.Errorf("could not open SFTP on the selected SSH connection: %w", err)
	}
	defer remote.Close()
	checked, err := resolveTransferPath(hub.fileRoots, args.LocalPath, upload, false)
	if err != nil {
		return err
	}
	current, err := hub.desktopSFTPTarget(ctx, args.Session)
	if err != nil {
		return err
	}
	if current.done != target.done || current.hostID != target.hostID {
		return errors.New("target connection changed before the transfer started")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	worker.SetParallel(1)
	defer func() { worker.Close(); <-worker.Done() }()
	var queued bool
	if upload {
		_, queued = worker.QueueUpload(checked, args.RemotePath, false, sftpclient.ExistingFail)
	} else {
		_, queued = worker.QueueDownload(args.RemotePath, checked, false, sftpclient.ExistingFail)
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
