package workbench

import (
	"context"
	"io"

	"motty/internal/sshconn"
)

// archiveCommands runs the shell commands an archive operation needs on the
// server. The panel's sudo switch elevates its SFTP subsystem, which carries
// file operations but not the commands that extract or pack archives; without
// running those with the same privileges they fail in a directory the login
// user cannot write (#3821).
type archiveCommands struct {
	connection   Connection
	elevated     bool
	sudoPassword string
}

func (state *State) sftpArchiveCommands(session *Session, view *sftpView) archiveCommands {
	return archiveCommands{
		connection:   view.fileConnection(session),
		elevated:     view.sudo,
		sudoPassword: view.sudoPassword,
	}
}

func (commands archiveCommands) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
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

// ExecStream hands a command's combined output to write as it arrives. A
// connection that cannot stream a privileged command still runs it privileged
// and writes its output once, so packing only loses incremental progress.
func (commands archiveCommands) ExecStream(ctx context.Context, command string, write io.Writer) (sshconn.ExecResult, error) {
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
