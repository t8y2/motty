package workbench

import (
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
)

func (b *agentBackend) ShellOpen(ctx context.Context, session string) (gate.JobStatus, error) {
	if !b.currentAccess().allows(tools.NameTerminalShellOpen) {
		return gate.JobStatus{}, errAgentNotOffered
	}
	return b.startJob(ctx, tools.TerminalStartArgs{Session: session}, true)
}

func (b *agentBackend) ShellSend(ctx context.Context, id string, input []byte) error {
	if !b.currentAccess().allows(tools.NameTerminalShellSend) {
		return errAgentNotOffered
	}
	job, err := b.job(gate.OutputOwner(ctx), id)
	if err != nil {
		return err
	}
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	if b.currentAccess().blocklist.Enabled() {
		return gate.ErrRawTerminalInputBlocked
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	select {
	case <-job.done:
		return gate.ErrNoJob
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if job.shell == nil || job.state != gate.JobRunning || !b.currentAccess().writes() || !b.view.Load().permitsProtocol(job.entry.host.CatalogID, protocolSSH) {
		return gate.ErrNoJob
	}
	if !job.shell.Write(input) {
		return errors.New("shell closed or its input queue is full")
	}
	job.touchLocked()
	return nil
}

func (j *agentJob) openShell(request, lifetime context.Context) error {
	open, cancel := context.WithTimeout(request, agentDialLimit)
	defer cancel()
	stop := context.AfterFunc(lifetime, cancel)
	defer stop()
	wake := make(chan struct{}, 1)
	shell, err := j.connect.OpenShellContext(open, sshconn.ShellConfig{
		Cols: 120, Rows: 32, Erase: j.entry.host.DeleteKeys.EraseByte(),
		Notify: func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		return err
	}
	if err := open.Err(); err != nil {
		shell.Close()
		return err
	}
	j.mu.Lock()
	j.shell = shell
	j.touchLocked()
	j.mu.Unlock()
	go j.readShell(lifetime, shell, wake)
	return nil
}

func (j *agentJob) readShell(ctx context.Context, shell *sshconn.Shell, wake <-chan struct{}) {
	defer j.backend.jobGroup.Done()
	defer j.cancel()
	defer j.entry.release()
	defer shell.Close()
	idle := j.backend.shellIdle()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	var buf []byte
	for {
		select {
		case <-ctx.Done():
			j.finish(sshconn.ErrCanceled, -1)
			return
		case <-timer.C:
			j.mu.Lock()
			remaining := idle - time.Since(j.lastActivity)
			j.mu.Unlock()
			if remaining <= 0 {
				j.finish(errAgentShellIdle, -1)
				return
			}
			timer.Reset(remaining)
			continue
		case <-wake:
		case <-shell.Done():
		}
		buf = shell.Drain(buf[:0])
		jobOutput{j}.Write(buf)
		select {
		case <-shell.Done():
			jobOutput{j}.Write(shell.Drain(buf[:0]))
			err := shell.Err()
			code := 0
			var exit *ssh.ExitError
			if errors.As(err, &exit) && exit.Signal() == "" {
				err, code = nil, exit.ExitStatus()
			}
			j.finish(err, code)
			return
		default:
		}
	}
}
