package workbench

import (
	"context"
	"io"

	"motty/internal/sshconn"
)

// sftpCommands uses the file panel's own SSH transport and privilege level.
// Elevating the subsystem alone would leave host commands running as the
// login user (#3821). A missing sudo channel must never fall back silently.
type sftpCommands struct {
	connection   Connection
	elevated     bool
	sudoPassword string
}

func (state *State) sftpCommands(session *Session, view *sftpView) sftpCommands {
	return sftpCommands{
		connection:   view.fileConnection(session),
		elevated:     view.sudo,
		sudoPassword: view.sudoPassword,
	}
}

func (commands sftpCommands) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	if commands.connection == nil {
		return nil, sshconn.ErrCommandRefused
	}
	if !commands.elevated {
		return commands.connection.RunCommand(ctx, command, limit)
	}
	connection, ok := commands.connection.(interface {
		RunSudoCommand(context.Context, string, string, int) ([]byte, error)
	})
	if !ok {
		return nil, errSudoCommandUnavailable
	}
	return connection.RunSudoCommand(ctx, command, commands.sudoPassword, limit)
}

func (commands sftpCommands) RunCommandInput(ctx context.Context, command string, input []byte, limit int) ([]byte, error) {
	if commands.connection == nil {
		return nil, sshconn.ErrCommandRefused
	}
	if commands.elevated {
		conn, ok := commands.connection.(interface {
			RunSudoCommandInput(context.Context, string, []byte, string, int) ([]byte, error)
		})
		if !ok {
			return nil, errSudoCommandUnavailable
		}
		return conn.RunSudoCommandInput(ctx, command, input, commands.sudoPassword, limit)
	}
	conn, ok := commands.connection.(interface {
		RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
	})
	if !ok {
		return nil, sshconn.ErrCommandRefused
	}
	return conn.RunCommandInput(ctx, command, input, limit)
}

// ExecStream hands a command's combined output to write as it arrives. A
// connection that cannot stream a privileged command still runs it privileged
// and writes its output once, so packing only loses incremental progress.
func (commands sftpCommands) ExecStream(ctx context.Context, command string, write io.Writer) (sshconn.ExecResult, error) {
	if commands.connection == nil {
		return sshconn.ExecResult{}, sshconn.ErrCommandRefused
	}
	if commands.elevated {
		if stream, ok := commands.connection.(interface {
			ExecStreamSudo(context.Context, string, string, io.Writer) (sshconn.ExecResult, error)
		}); ok {
			return stream.ExecStreamSudo(ctx, command, commands.sudoPassword, write)
		}
	} else if stream, ok := commands.connection.(interface {
		ExecStream(context.Context, string, io.Writer) (sshconn.ExecResult, error)
	}); ok {
		return stream.ExecStream(ctx, command, write)
	}
	output, err := commands.RunCommand(ctx, command, maxExtractOutput)
	if len(output) > 0 {
		_, _ = write.Write(output)
	}
	if err != nil {
		return sshconn.ExecResult{}, err
	}
	return sshconn.ExecResult{}, nil
}
