package workbench

import (
	"context"
	"errors"

	"motty/internal/localshell"
	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

var errSudoCommandUnavailable = errors.New("sshconn: sudo is unavailable for this connection")

type sudoCommandRunner struct {
	connection Connection
	password   string
}

type sudoInputCommandRunner struct {
	sudoCommandRunner
	runInput    func(context.Context, string, []byte, string, int) ([]byte, error)
	streamInput func(context.Context, string, []byte, string, int, func([]byte) bool) error
}

func (runner sudoInputCommandRunner) RunCommandInput(ctx context.Context, command string, input []byte, limit int) ([]byte, error) {
	return runner.runInput(ctx, command, input, runner.password, limit)
}

func (runner sudoInputCommandRunner) StreamCommandInput(ctx context.Context, command string, input []byte, limit int, line func([]byte) bool) error {
	return runner.streamInput(ctx, command, input, runner.password, limit, line)
}

// commandRunnerFor is where a session's fixed commands run: this computer for a
// local terminal, the distribution for a WSL terminal (the processes and
// containers the tools list live there), and the authenticated connection for a
// server, with the sudo switch applied when it is on.
func commandRunnerFor(session *Session) sessionRunner {
	return commandRunnerForConnection(session, session.conn)
}

// commandRunnerForConnection wraps an explicit SSH connection (such as an
// independent auxiliary transport) with the session's local/WSL and sudo
// settings.
func commandRunnerForConnection(session *Session, conn Connection) sessionRunner {
	if session.isLocal() {
		if distro := session.wslDistro(); distro != "" {
			local := session.conn.(*localConn) // wslDistro only reports a local connection
			return remotestats.WSL{Exe: localshell.WSLExecutable(), Distro: distro, User: local.wslUser}
		}
		return remotestats.Local{}
	}
	if !session.sudoCommands {
		return conn
	}
	base := sudoCommandRunner{connection: conn, password: session.sudoPassword}
	runConn, canRunInput := conn.(interface {
		RunSudoCommandInput(context.Context, string, []byte, string, int) ([]byte, error)
	})
	streamConn, canStreamInput := conn.(interface {
		StreamSudoCommandInput(context.Context, string, []byte, string, int, func([]byte) bool) error
	})
	if canRunInput && canStreamInput {
		return sudoInputCommandRunner{
			sudoCommandRunner: base,
			runInput:          runConn.RunSudoCommandInput,
			streamInput:       streamConn.StreamSudoCommandInput,
		}
	}
	return base
}

// monitorCommandRunnerFor returns the runner used by the resource monitor
// panel: the panel's independent auxiliary connection when active, otherwise
// the session's own runner.
func monitorCommandRunnerFor(session *Session) sessionRunner {
	if session != nil && session.stats != nil && session.stats.aux != nil && session.stats.aux.ready && session.stats.aux.conn != nil {
		return commandRunnerForConnection(session, session.stats.aux.conn)
	}
	return commandRunnerFor(session)
}

func (runner sudoCommandRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	connection, ok := runner.connection.(interface {
		RunSudoCommand(context.Context, string, string, int) ([]byte, error)
	})
	if !ok {
		return nil, errSudoCommandUnavailable
	}
	return connection.RunSudoCommand(ctx, command, runner.password, limit)
}

func (runner sudoCommandRunner) Exec(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
	connection, ok := runner.connection.(interface {
		ExecSudo(context.Context, string, string, int) (sshconn.ExecResult, error)
	})
	if !ok {
		return sshconn.ExecResult{}, errSudoCommandUnavailable
	}
	return connection.ExecSudo(ctx, command, runner.password, limit)
}

func (runner sudoCommandRunner) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	connection, ok := runner.connection.(interface {
		StreamSudoCommand(context.Context, string, string, int, func([]byte) bool) error
	})
	if !ok {
		return errSudoCommandUnavailable
	}
	return connection.StreamSudoCommand(ctx, command, runner.password, limit, line)
}

// StreamCommandSkippingLongLines keeps a privileged stream alive over a line
// longer than limit, as the connection's own tolerant stream does.
func (runner sudoCommandRunner) StreamCommandSkippingLongLines(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	connection, ok := runner.connection.(interface {
		StreamSudoCommandSkippingLongLines(context.Context, string, string, int, func([]byte) bool) error
	})
	if !ok {
		return errSudoCommandUnavailable
	}
	return connection.StreamSudoCommandSkippingLongLines(ctx, command, runner.password, limit, line)
}
