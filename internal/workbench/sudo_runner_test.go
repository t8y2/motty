package workbench

import (
	"context"
	"testing"

	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

type sudoInputTestConn struct {
	archiveSudoTestConn
	gotRunCmd       string
	gotRunInput     string
	gotRunPassword  string
	gotStreamCmd    string
	gotStreamInput  string
	gotStreamPasswd string
}

func (conn *sudoInputTestConn) RunSudoCommandInput(_ context.Context, command string, input []byte, password string, _ int) ([]byte, error) {
	conn.gotRunCmd = command
	conn.gotRunInput = string(input)
	conn.gotRunPassword = password
	return []byte("ok"), nil
}

func (conn *sudoInputTestConn) StreamSudoCommandInput(_ context.Context, command string, input []byte, password string, _ int, _ func([]byte) bool) error {
	conn.gotStreamCmd = command
	conn.gotStreamInput = string(input)
	conn.gotStreamPasswd = password
	return nil
}

func TestCommandRunnerForSudoInputSupport(t *testing.T) {
	t.Run("forwards input when connection supports sudo stdin", func(t *testing.T) {
		conn := &sudoInputTestConn{}
		session := &Session{conn: conn, sudoCommands: true, sudoPassword: "pw"}
		runner := commandRunnerFor(session)
		detail, ok := runner.(interface {
			RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
		})
		if !ok {
			t.Fatal("runner does not implement RunCommandInput")
		}
		if out, err := detail.RunCommandInput(context.Background(), "exec /bin/sh -s", []byte("details\n"), 64); err != nil || string(out) != "ok" {
			t.Fatalf("RunCommandInput = %q, %v", out, err)
		}
		if conn.gotRunCmd != "exec /bin/sh -s" || conn.gotRunInput != "details\n" || conn.gotRunPassword != "pw" {
			t.Fatalf("unexpected RunSudoCommandInput args: %q %q %q", conn.gotRunCmd, conn.gotRunInput, conn.gotRunPassword)
		}
		stream, ok := runner.(interface {
			StreamCommandInput(context.Context, string, []byte, int, func([]byte) bool) error
		})
		if !ok {
			t.Fatal("runner does not implement StreamCommandInput")
		}
		if err := stream.StreamCommandInput(context.Background(), "exec /bin/sh -s", []byte("sample\n"), 64, func([]byte) bool { return true }); err != nil {
			t.Fatalf("StreamCommandInput: %v", err)
		}
		if conn.gotStreamCmd != "exec /bin/sh -s" || conn.gotStreamInput != "sample\n" || conn.gotStreamPasswd != "pw" {
			t.Fatalf("unexpected StreamSudoCommandInput args: %q %q %q", conn.gotStreamCmd, conn.gotStreamInput, conn.gotStreamPasswd)
		}
	})

	t.Run("falls back without input interface when connection lacks sudo stdin", func(t *testing.T) {
		conn := &archiveSudoTestConn{}
		session := &Session{conn: conn, sudoCommands: true, sudoPassword: "pw"}
		runner := commandRunnerFor(session)
		if _, ok := runner.(interface {
			RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
		}); ok {
			t.Fatal("runner unexpectedly exposes RunCommandInput")
		}
		if _, ok := runner.(interface {
			StreamCommandInput(context.Context, string, []byte, int, func([]byte) bool) error
		}); ok {
			t.Fatal("runner unexpectedly exposes StreamCommandInput")
		}
		if _, ok := runner.(remotestats.Runner); !ok {
			t.Fatal("runner lost remotestats.Runner")
		}
		if _, ok := runner.(remotestats.DetailRunner); !ok {
			t.Fatal("runner lost remotestats.DetailRunner")
		}
		// Compile-time check that realConn satisfies both sudo stdin methods.
		var _ interface {
			RunSudoCommandInput(context.Context, string, []byte, string, int) ([]byte, error)
			StreamSudoCommandInput(context.Context, string, []byte, string, int, func([]byte) bool) error
		} = realConn{&sshconn.Conn{}}
	})
}
