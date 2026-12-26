package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

const maxAgentTransfers = 32
const maxActiveAgentTransfers = 4

var errAgentNoTransferOwner = errors.New("a file transfer needs an MCP client session that can check it later")

var _ gate.FileTransfers = (*agentBackend)(nil)

type agentTransfer struct {
	protocol hostProtocol
	mu       sync.Mutex
	owner    string
	value    gate.Transfer
	worker   *sftpclient.Worker
	cancel   context.CancelFunc
	done     bool
	finished time.Time
}

// workingLocked reports whether the transfer can still touch its paths, which is
// what the overlap check and the active count ask. A terminal state answers that
// on its own, and it is published before done is set: the finishing goroutine
// writes the terminal state, then records the audit, and only then marks done. A
// caller that has already been told "completed" must not be told that the same
// path is still busy, so done alone cannot decide this.
func (task *agentTransfer) workingLocked() bool {
	if task.done {
		return false
	}
	switch task.value.State {
	case "completed", "failed", "canceled":
		return false
	}
	return true
}

type agentTransferRoot struct {
	// configured is absolute on this computer. The setting keeps the user's
	// original spelling separately; validation expands a leading ~ before this
	// runtime value is published.
	configured   string
	resolved     string
	verifyTarget bool // supervised saved roots can go offline or be retargeted
	retargeted   bool // confirmed pointing at a target other than its pinned one
}

// Keep the backend and CLI error text stable. The settings form can render
// these two application-defined validation reasons in its selected language.
type transferRootProblem string

const (
	transferRootNotAbsolute  transferRootProblem = "transfer root must be absolute"
	transferRootNotDirectory transferRootProblem = "transfer root is not a directory"
)

type transferRootValidationError struct {
	reason transferRootProblem
	path   string
}

func (err *transferRootValidationError) Error() string {
	return fmt.Sprintf("%s: %s", err.reason, err.path)
}

// expandTransferRoot gives settings and the running services the same local
// path, without changing the spelling stored in the settings database.
func expandTransferRoot(root string) (string, error) {
	if root == "~" || strings.HasPrefix(root, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(root, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve transfer root %s: %w", root, err)
		}
		root = filepath.Join(home, root[1:])
	}
	if !filepath.IsAbs(root) {
		return "", &transferRootValidationError{reason: transferRootNotAbsolute, path: root}
	}
	return root, nil
}

func validateTransferRoots(roots []string) ([]agentTransferRoot, error) {
	validated := make([]agentTransferRoot, 0, len(roots))
	for _, directory := range roots {
		root, err := validateTransferRoot(directory)
		if err != nil {
			return nil, err
		}
		validated = append(validated, root)
	}
	return validated, nil
}

func validateTransferRoot(directory string) (agentTransferRoot, error) {
	root, err := expandTransferRoot(directory)
	if err != nil {
		return agentTransferRoot{}, err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return agentTransferRoot{}, fmt.Errorf("resolve transfer root %s: %w", root, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return agentTransferRoot{}, err
	}
	if !info.IsDir() {
		return agentTransferRoot{}, &transferRootValidationError{reason: transferRootNotDirectory, path: root}
	}
	return agentTransferRoot{configured: filepath.Clean(root), resolved: filepath.Clean(resolved)}, nil
}

func (b *agentBackend) transferPath(local string, upload, recursive bool) (string, error) {
	if b.transferRootError != nil {
		return "", b.transferRootError
	}
	return resolveTransferPath(b.currentAccess().roots, local, upload, recursive)
}

// relativePath only matches names. resolveTransferPath checks the target
// and each path component before allowing a transfer.
func (root agentTransferRoot) relativePath(local string) (string, bool) {
	for _, base := range []string{root.configured, root.resolved} {
		if base != "" {
			if rel, err := filepath.Rel(base, local); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return rel, true
			}
		}
	}
	return "", false
}

// waitPendingTransferRoot waits briefly for an already-scheduled probe that
// could authorize local, such as a newly added directory or a slow mount still
// settling after restore. Transfers already authorized by a command-line root
// or another active directory do not wait.
func (b *agentBackend) waitPendingTransferRoot(ctx context.Context, local string) (bool, error) {
	if !filepath.IsAbs(local) {
		return false, nil
	}
	local = filepath.Clean(local)
	waited := make(map[*savedRootCheck]bool)
	waitedAny := false
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		b.accessMu.Lock()
		var pending *savedRootCheck
		pendingDirect := false
		updates := b.savedRootUpdates
		if b.currentAccess().writes() {
			coveredByCommand := false
			for _, root := range b.commandRoots {
				if _, matches := root.relativePath(local); matches {
					coveredByCommand = true
					break
				}
			}
			for _, root := range b.savedDirs {
				if coveredByCommand {
					break
				}
				if root.resolved != "" {
					if _, matches := root.relativePath(local); matches {
						// An active root already covers local. Only wait if an
						// earlier unverified root directly names local's prefix
						// (such as a symlink configured ahead of its parent).
						if !pendingDirect {
							pending = nil
						}
						break
					}
					continue
				}
				if pendingDirect {
					continue
				}
				_, direct := (agentTransferRoot{configured: root.configured}).relativePath(local)
				matches := direct
				if !matches {
					if pin := b.savedRootPins[root.configured]; pin != "" {
						_, matches = (agentTransferRoot{resolved: pin}).relativePath(local)
					}
				}
				if !matches || (pending != nil && !direct) {
					continue
				}
				if check := b.scheduledSavedRootLocked(root.configured); check != nil && !waited[check] {
					pending = check
					pendingDirect = direct
				}
			}
		}
		b.accessMu.Unlock()
		if pending == nil {
			return waitedAny, nil
		}
		waitedAny = true
		select {
		case <-pending.done:
			waited[pending] = true
		case <-updates:
		case <-ctx.Done():
			return true, ctx.Err()
		case <-b.transferCtx.Done():
			return true, errAgentClosed
		case <-timer.C:
			return true, errors.New("transfer directory verification timed out before the transfer started")
		}
	}
}

func resolveTransferPath(roots []agentTransferRoot, local string, upload, recursive bool) (string, error) {
	if !filepath.IsAbs(local) {
		return "", errors.New("local_path must be absolute")
	}
	local = filepath.Clean(local)
	for _, allowed := range roots {
		relative, matches := allowed.relativePath(local)
		if !matches {
			continue
		}
		// The catalog only reflects the last background check. Verify the
		// original binding here, both when queuing and after dialing, even
		// if the caller supplied the resolved path directly.
		if allowed.verifyTarget {
			current, err := validateTransferRoot(allowed.configured)
			if err != nil || current.resolved != allowed.resolved {
				continue
			}
		}
		root := allowed.resolved
		local = filepath.Join(root, relative)
		current := root
		parts := []string{""}
		if relative != "." {
			parts = append(parts, strings.Split(relative, string(filepath.Separator))...)
		}
		var info os.FileInfo
		var err error
		for _, part := range parts {
			current = filepath.Join(current, part)
			info, err = os.Lstat(current)
			if errors.Is(err, os.ErrNotExist) && !upload && current != root {
				return local, nil
			}
			if err != nil {
				return "", err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("local symbolic links are refused: %s", current)
			}
			if current != local && !info.IsDir() {
				return "", fmt.Errorf("local parent is not a directory: %s", current)
			}
		}
		if upload && !info.Mode().IsRegular() && (!recursive || !info.IsDir()) {
			return "", errors.New("upload source must be a regular file, or a directory with recursive=true")
		}
		return local, nil
	}
	return "", errors.New("local_path is outside the directories allowed for transfers")
}

func (b *agentBackend) StartTransfer(ctx context.Context, args tools.TransferArgs, upload bool) (gate.Transfer, error) {
	if !args.Wait {
		return b.queueTransfer(ctx, args, upload, nil)
	}
	settled := make(chan gate.Transfer, 1)
	if _, err := b.queueTransfer(ctx, args, upload, settled); err != nil {
		return gate.Transfer{}, err
	}
	return <-settled, nil
}

func (b *agentBackend) queueTransfer(ctx context.Context, args tools.TransferArgs, upload bool, settled chan<- gate.Transfer) (gate.Transfer, error) {
	if err := ctx.Err(); err != nil {
		return gate.Transfer{}, err
	}
	owner := gate.OutputOwner(ctx)
	if owner == "" {
		return gate.Transfer{}, errAgentNoTransferOwner
	}
	if !b.currentAccess().writes() {
		return gate.Transfer{}, errors.New("transfers require full access and at least one allowed directory")
	}
	if b.options.Reload.Supervised && len(b.currentAccess().roots) == 0 {
		if _, err := b.waitPendingTransferRoot(ctx, args.LocalPath); err != nil {
			return gate.Transfer{}, err
		}
	}
	if access := b.currentAccess(); !access.writes() || len(access.roots) == 0 {
		return gate.Transfer{}, errors.New("transfers require full access and at least one allowed directory")
	}
	host, err := b.resolve(args.Session)
	if err != nil {
		return gate.Transfer{}, err
	}
	resolved, err := b.transferPath(args.LocalPath, upload, args.Recursive)
	if err != nil && b.options.Reload.Supervised {
		waited, waitErr := b.waitPendingTransferRoot(ctx, args.LocalPath)
		if waitErr != nil {
			return gate.Transfer{}, waitErr
		}
		if waited {
			resolved, err = b.transferPath(args.LocalPath, upload, args.Recursive)
		}
	}
	if err != nil {
		return gate.Transfer{}, err
	}
	args.LocalPath = resolved
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return gate.Transfer{}, errAgentClosed
	}
	// resolve read a snapshot; a close since then must refuse the transfer.
	if !b.view.Load().permitsProtocol(host.CatalogID, host.Protocol) {
		return gate.Transfer{}, errAgentNoHost
	}
	// So must a level lowered or a folder removed since the check above: the
	// sweep that cancels transfers has already run.
	if access := b.currentAccess(); !access.writes() || !withinTransferRoots(args.LocalPath, access.roots) {
		return gate.Transfer{}, errAgentLowered
	}
	active, oldestDone := 0, -1
	for index, task := range b.transfers {
		task.mu.Lock()
		if task.workingLocked() {
			conflict := (task.value.Direction == "download" || !upload) && localTransferOverlap(task.value.LocalPath, args.LocalPath)
			if task.value.Session == host.CatalogID && (task.value.Direction == "upload" || upload) {
				conflict = conflict || remoteTransferOverlap(task.value.RemotePath, args.RemotePath)
			}
			if conflict {
				id := task.value.ID
				task.mu.Unlock()
				return gate.Transfer{}, fmt.Errorf("paths overlap active transfer %s; wait for it to settle", id)
			}
			active++
		} else if oldestDone < 0 {
			oldestDone = index
		}
		task.mu.Unlock()
	}
	if active >= maxActiveAgentTransfers {
		return gate.Transfer{}, errors.New("four transfers are already active; wait for one to settle")
	}
	if len(b.transfers) >= maxAgentTransfers {
		if oldestDone < 0 {
			return gate.Transfer{}, errors.New("transfer history is full")
		}
		b.transfers = slices.Delete(b.transfers, oldestDone, oldestDone+1)
	}
	b.nextTransfer++
	direction := "download"
	if upload {
		direction = "upload"
	}
	value := gate.Transfer{ID: b.transferPrefix + "-" + strconv.FormatUint(b.nextTransfer, 10), Session: host.CatalogID, Direction: direction, LocalPath: args.LocalPath, RemotePath: args.RemotePath, State: "queued"}
	if b.auditLog != nil {
		if err := b.auditLog.RecordAudit(store.AuditEntry{At: time.Now(), HostID: host.CatalogID, HostLabel: host.Label, Tool: "transfer_queued", Summary: value.ID + " " + direction + " " + args.LocalPath + " <-> " + args.RemotePath, Outcome: store.AuditOK}); err != nil {
			return gate.Transfer{}, fmt.Errorf("cannot audit transfer; nothing was started: %w", err)
		}
	}
	taskCtx, cancel := context.WithCancel(b.transferCtx)
	task := &agentTransfer{protocol: host.Protocol, owner: owner, value: value, cancel: cancel}
	b.transfers = append(b.transfers, task)
	b.transferGroup.Add(1)
	go func() {
		defer b.transferGroup.Done()
		defer cancel()
		if settled != nil {
			// A queued transfer outlives its reply. A waiting call owns its
			// transfer until it settles, including cancellation and timeout.
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
		}
		err := b.runTransfer(taskCtx, task, host, args, upload)
		task.mu.Lock()
		if task.value.State != "completed" {
			switch {
			case taskCtx.Err() != nil:
				task.value.State, task.value.Error = "canceled", taskCtx.Err().Error()
			case err != nil:
				task.value.State, task.value.Error = "failed", err.Error()
			}
		}
		task.value.BytesPerSecond = 0
		finished := task.value
		task.worker = nil
		task.mu.Unlock()
		if b.auditLog != nil {
			outcome := store.AuditOK
			if finished.State != "completed" {
				outcome = store.AuditFailed
			}
			if auditErr := b.auditLog.RecordAudit(store.AuditEntry{At: time.Now(), HostID: host.CatalogID, HostLabel: host.Label, Tool: "transfer_finished", Summary: finished.ID + " " + direction + " " + args.LocalPath + " <-> " + args.RemotePath + " [" + finished.State + "]", Outcome: outcome}); auditErr != nil {
				task.mu.Lock()
				task.value.Error = strings.TrimSpace(task.value.Error + " audit failed: " + auditErr.Error())
				task.mu.Unlock()
			}
		}
		task.mu.Lock()
		task.done = true
		if settled != nil {
			settled <- task.value
		} else {
			task.finished = time.Now()
		}
		task.mu.Unlock()
	}()
	return value, nil
}

func localTransferOverlap(left, right string) bool {
	for _, pair := range [][2]string{{left, right}, {right, left}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err == nil && (relative == "." || filepath.IsLocal(relative)) {
			return true
		}
	}
	return false
}

func remoteTransferOverlap(left, right string) bool {
	left, right = path.Clean(left), path.Clean(right)
	return left == right || strings.HasPrefix(left, strings.TrimSuffix(right, "/")+"/") || strings.HasPrefix(right, strings.TrimSuffix(left, "/")+"/")
}

func (b *agentBackend) runTransfer(ctx context.Context, task *agentTransfer, host Host, args tools.TransferArgs, upload bool) error {
	task.mu.Lock()
	task.value.State = "connecting"
	task.mu.Unlock()
	var remote sftpclient.Remote
	var err error
	protocol := "sftp"
	if host.Protocol == protocolFTP {
		args.RemotePath, err = charset.EncodeFilename(args.RemotePath, host.Encoding)
		if err != nil {
			return err
		}
		remote, err = b.openAgentFTP(ctx, host)
		if err != nil {
			return err
		}
		defer remote.Close()
		protocol = host.ftpProtocol()
	} else {
		conn, err := b.dial(ctx, host)
		if err != nil {
			return err
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, conn.Close)
		defer stop()
		remote, err = openRemoteFiles(realConn{conn}, host.Transfer)
		if err != nil {
			return err
		}
	}
	if sftpclient.IsSCP(remote) {
		protocol = "scp"
	}
	if sftpclient.IsDevice(remote) {
		protocol = "adb"
	}
	if sftpclient.IsSCP(remote) && args.Existing == "resume" {
		return errors.New("SCP does not support resume; choose fail or replace explicitly")
	}
	// Re-check the path once the connection is up: the local tree may have
	// changed while dialing. The result is what the worker is given, so the
	// checked path is the transferred one.
	if args.LocalPath, err = b.transferPath(args.LocalPath, upload, args.Recursive); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	worker.SetParallel(1)
	if host.Protocol == protocolFTP {
		worker.SetFilenameEncoding(host.Encoding)
	}
	defer func() { worker.Close(); <-worker.Done() }()
	policy := sftpclient.ExistingFail
	switch args.Existing {
	case "replace":
		policy = sftpclient.ExistingReplace
	case "resume":
		policy = sftpclient.ExistingResume
	}
	var queued bool
	if upload {
		_, queued = worker.QueueUpload(args.LocalPath, args.RemotePath, args.Recursive, policy)
	} else {
		_, queued = worker.QueueDownload(args.RemotePath, args.LocalPath, args.Recursive, policy)
	}
	if !queued {
		return errors.New("transfer worker refused the task")
	}
	task.mu.Lock()
	task.worker = worker
	task.value.Protocol = protocol
	task.value.State = "running"
	task.mu.Unlock()
	var transferErr error
	select {
	case result := <-worker.Results():
		transferErr = result.Err
	case <-ctx.Done():
		worker.Close()
		<-worker.Done()
		transferErr = ctx.Err()
	}
	task.mu.Lock()
	task.updateLocked()
	task.mu.Unlock()
	return transferErr
}

func (task *agentTransfer) updateLocked() {
	if task.worker == nil {
		return
	}
	snapshots := task.worker.Transfers(nil)
	if len(snapshots) == 0 {
		return
	}
	snapshot := snapshots[0]
	task.value.BytesDone, task.value.BytesTotal = snapshot.BytesDone, snapshot.BytesTotal
	task.value.FilesDone, task.value.FilesTotal = snapshot.FilesDone, snapshot.FilesTotal
	task.value.BytesPerSecond, task.value.Error = snapshot.BytesPerSecond, snapshot.Error
	switch snapshot.State {
	case sftpclient.TransferCompleted:
		task.value.State = "completed"
	case sftpclient.TransferFailed:
		task.value.State = "failed"
	case sftpclient.TransferCanceled:
		task.value.State = "canceling"
	}
}

func (b *agentBackend) Transfers(ctx context.Context, id string) ([]gate.Transfer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner := gate.OutputOwner(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	values := []gate.Transfer{}
	if owner != "" {
		for _, task := range b.transfers {
			task.mu.Lock()
			if (id == "" || id == task.value.ID) && task.owner == owner && b.readableHostHistory(task.value.Session) {
				task.updateLocked()
				value := task.value
				if value.CancelRequested && task.workingLocked() {
					value.State = "canceling"
				}
				values = append(values, value)
			}
			task.mu.Unlock()
		}
	}
	if id != "" && len(values) == 0 {
		return nil, fmt.Errorf("unknown transfer %q (history is local to this MCP process)", id)
	}
	return values, nil
}

func (b *agentBackend) CancelTransfer(ctx context.Context, id string) (gate.Transfer, error) {
	if err := ctx.Err(); err != nil {
		return gate.Transfer{}, err
	}
	if !b.currentAccess().writes() {
		return gate.Transfer{}, errAgentNotOffered
	}
	owner := gate.OutputOwner(ctx)
	if owner == "" {
		return gate.Transfer{}, fmt.Errorf("unknown transfer %q", id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, task := range b.transfers {
		task.mu.Lock()
		if task.value.ID != id || task.owner != owner || !b.readableHostHistory(task.value.Session) {
			task.mu.Unlock()
			continue
		}
		task.updateLocked()
		if task.workingLocked() {
			task.value.CancelRequested = true
			task.cancel()
		}
		value := task.value
		if value.CancelRequested && task.workingLocked() {
			value.State = "canceling"
		}
		task.mu.Unlock()
		return value, nil
	}
	return gate.Transfer{}, fmt.Errorf("unknown transfer %q", id)
}
