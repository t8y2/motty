package workbench

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// archiveSudoTestConn records the privileged commands an archive operation
// runs, as the real connection does through its sudo command channel.
type archiveSudoTestConn struct {
	*fakeConn
	remote sftpclient.Remote

	mu            sync.Mutex
	sudoCommands  []string
	sudoPasswords []string
	sudoStreams   []string
	streamWrites  []string
	calls         chan string
}

func (conn *archiveSudoTestConn) OpenSudoSFTP(string) (sftpclient.Remote, error) {
	return conn.remote, nil
}

func (conn *archiveSudoTestConn) RunSudoCommand(_ context.Context, command, password string, _ int) ([]byte, error) {
	conn.mu.Lock()
	conn.sudoCommands = append(conn.sudoCommands, command)
	conn.sudoPasswords = append(conn.sudoPasswords, password)
	conn.mu.Unlock()
	conn.calls <- command
	return nil, nil
}

func (conn *archiveSudoTestConn) ExecStreamSudo(_ context.Context, command, password string, write io.Writer) (sshconn.ExecResult, error) {
	conn.mu.Lock()
	conn.sudoStreams = append(conn.sudoStreams, command)
	conn.sudoPasswords = append(conn.sudoPasswords, password)
	conn.mu.Unlock()
	conn.calls <- command
	_, _ = io.WriteString(write, "packed\n")
	return sshconn.ExecResult{}, nil
}

func (conn *archiveSudoTestConn) recorded() (commands, streams, passwords []string) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return append([]string(nil), conn.sudoCommands...), append([]string(nil), conn.sudoStreams...), append([]string(nil), conn.sudoPasswords...)
}

func waitArchiveFinish(t *testing.T, state *State, session *Session, view *sftpView) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		state.pumpSFTPArchive(session, view)
		if !view.extracting {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("archive operation did not finish")
}

func TestSFTPExtractRunsUnderPanelSudo(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	conn := &archiveSudoTestConn{fakeConn: fake, remote: remote, calls: make(chan string, 1)}
	session.conn = conn
	view := session.files
	view.setSudo("secret", true)
	if !view.sudo || view.sudoPassword != "secret" {
		t.Fatal("enabling sudo did not retain the password for host commands")
	}

	command := extractCommand(archiveZip, "/home/test/guide.zip", "/home/test/guide")
	state.startSFTPArchive(session, view, "/home/test", []string{"guide.zip"}, "guide", command, false)
	select {
	case got := <-conn.calls:
		if got != command {
			t.Fatalf("extract command = %q, want %q", got, command)
		}
	case <-time.After(waitBudget()):
		t.Fatal("extraction did not run a sudo command")
	}
	waitArchiveFinish(t, state, session, view)

	sudoCommands, _, passwords := conn.recorded()
	if len(sudoCommands) != 1 || passwords[0] != "secret" {
		t.Fatalf("sudo commands = %q, passwords = %q", sudoCommands, passwords)
	}
	fake.mu.Lock()
	plain := append([]string(nil), fake.commandCalls...)
	fake.mu.Unlock()
	if len(plain) != 0 {
		t.Fatalf("elevated extraction also ran unprivileged commands: %q", plain)
	}
}

func TestSFTPCompressRunsUnderPanelSudo(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	conn := &archiveSudoTestConn{fakeConn: fake, remote: remote, calls: make(chan string, 1)}
	session.conn = conn
	view := session.files
	view.setSudo("secret", true)

	target := "/home/test/notes.tar.gz"
	command := compressCommand("/home/test", []string{"notes.txt"}, target)
	state.startSFTPArchive(session, view, "/home/test", []string{"notes.txt"}, "notes.tar.gz", command, true)
	select {
	case got := <-conn.calls:
		if !strings.Contains(got, command) {
			t.Fatalf("compress stream command = %q, want it to contain %q", got, command)
		}
	case <-time.After(waitBudget()):
		t.Fatal("compression did not run a privileged command stream")
	}
	waitArchiveFinish(t, state, session, view)

	_, streams, passwords := conn.recorded()
	if len(streams) != 1 || passwords[0] != "secret" {
		t.Fatalf("sudo streams = %q, passwords = %q", streams, passwords)
	}
	fake.mu.Lock()
	plain := append([]string(nil), fake.commandCalls...)
	fake.mu.Unlock()
	if len(plain) != 0 {
		t.Fatalf("elevated compression also ran unprivileged commands: %q", plain)
	}
}

func TestSFTPArchiveClearsSudoPasswordAndStaysUnprivilegedWhenOff(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	conn := &archiveSudoTestConn{fakeConn: fake, remote: remote, calls: make(chan string, 1)}
	session.conn = conn
	view := session.files
	view.setSudo("secret", true)
	view.setSudo("", false)
	if view.sudo || view.sudoPassword != "" {
		t.Fatal("disabling sudo kept its password")
	}

	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) { return []byte("done"), nil }
	fake.mu.Unlock()
	output, err := state.sftpArchiveCommands(session, view).RunCommand(context.Background(), "unzip archive.zip", maxExtractOutput)
	if err != nil || string(output) != "done" {
		t.Fatalf("unprivileged command = %q, %v", output, err)
	}
	sudoCommands, streams, _ := conn.recorded()
	if len(sudoCommands) != 0 || len(streams) != 0 {
		t.Fatalf("disabled sudo ran privileged commands: %q, %q", sudoCommands, streams)
	}
}
