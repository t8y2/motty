package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func testAgentDispatch(t *testing.T, world *agentWorld) (*agentBackend, func(context.Context, string, []byte) gate.Result) {
	t.Helper()
	saveAgentState(t, world, true)
	log, err := store.Open(world.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	if err := log.SetSetting(agentModeSetting, "allow-all"); err != nil {
		t.Fatal(err)
	}
	b := world.backend()
	b.auditLog = log
	if err := b.limitToHosts(world.options.HostSelectors); err != nil {
		t.Fatal(err)
	}
	return b, b.dispatch(gate.Gate{Backend: b}, log)
}

func TestAgentClientLimits(t *testing.T) {
	world := newAgentWorld(t)
	world.options.AccessLimit = "observe"
	world.options.AllowedTools = []string{"list_hosts", "terminal_exec"}
	world.options.HostSelectors = []string{"web"}
	world.options.AllowSudo = true
	world.options.AllowShell = true
	_, call := testAgentDispatch(t, world)
	ctx := context.Background()
	for _, name := range []string{"terminal_exec", "terminal_shell_open", "terminal_sudo_exec", "sftp_list", "host_query", "note_query"} {
		if !call(ctx, name, []byte("{}")).Denied {
			t.Fatal("permitted", name)
		}
	}
	list := serveAgent(t, world.options,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(list[2], `"name":"list_hosts"`) || strings.Count(list[2], `"name":`) != 1 {
		t.Fatalf("unexpected tools: %v", list)
	}
	for _, options := range []AgentOptions{{AllowSudo: true}, {AccessLimit: "typo"}, {AllowedTools: []string{"missing"}}} {
		if options.validateAccess() == nil {
			t.Fatal("invalid client policy accepted")
		}
	}
}

func TestAgentSudo(t *testing.T) {
	world := newAgentWorld(t)
	world.options.HostSelectors = []string{"host_web"}
	world.options.AllowSudo = true
	world.server.commandHandler = func(ch ssh.Channel, command string, closed <-chan struct{}) {
		defer ch.Close()
		if !strings.HasPrefix(command, "sudo -S ") || strings.Contains(command, world.server.password) {
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-password:")
		line, err := bufio.NewReader(ch).ReadString('\n')
		if err != nil || line != world.server.password+"\n" {
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-ready:diagnostic\n")
		io.WriteString(ch, "privileged\n"+line)
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{3}))
	}
	b, call := testAgentDispatch(t, world)
	ctx := context.Background()
	for _, args := range []string{`{"command":"id","password":"invalid"}`, `{"command":"id","session":"other"}`} {
		if !call(ctx, tools.NameTerminalSudoExec, []byte(args)).IsError {
			t.Fatal("invalid sudo call succeeded")
		}
	}
	result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`))
	var response gate.CommandResult
	if result.IsError || json.Unmarshal(result.Structured, &response) != nil || response.ExitCode == nil || *response.ExitCode != 3 || !strings.Contains(response.Stdout, "privileged") || !strings.Contains(response.Stderr, "diagnostic") {
		t.Fatalf("unexpected sudo result: %s", result.Text)
	}
	if strings.Contains(result.Text+string(result.Structured), world.server.password) {
		t.Fatal("password leaked in reply")
	}
	audit, err := b.auditLog.Audit(1)
	if err != nil || len(audit) != 1 || audit[0].Summary != "id" {
		t.Fatal("invalid sudo audit")
	}
	if err := b.auditLog.SetSetting(agentModeSetting, "ask"); err != nil {
		t.Fatal(err)
	}
	if !call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`)).Denied {
		t.Fatal("sudo survived downgrade")
	}
}

func TestAgentPasswordlessSudo(t *testing.T) {
	world := newAgentWorld(t)
	world.options.SudoNoPassword = true
	world.server.commandHandler = func(ch ssh.Channel, command string, closed <-chan struct{}) {
		defer ch.Close()
		if strings.Contains(command, "prompt-test") {
			io.WriteString(ch.Stderr(), "motty-sudo-password:")
			if data, _ := io.ReadAll(ch); len(data) != 0 {
				t.Error("password sent in passwordless mode")
			}
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-ready:")
		io.WriteString(ch, "ok")
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	}
	_, call := testAgentDispatch(t, world)
	ctx := context.Background()
	if result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`)); result.IsError || !strings.Contains(result.Text, "ok") {
		t.Fatal(result.Text)
	}
	if result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"prompt-test"}`)); !result.IsError || !strings.Contains(result.Text, "requires a password") {
		t.Fatal(result.Text)
	}
}

func TestAgentPersistentShell(t *testing.T) {
	world := newAgentWorld(t)
	world.options.AllowShell = true
	world.server.shellHandler = func(ch ssh.Channel) {
		reader := bufio.NewReader(ch)
		for i := 1; ; i++ {
			line, err := reader.ReadString('\r')
			if err != nil {
				return
			}
			fmt.Fprintf(ch, "line %d: %s\n", i, strings.TrimSuffix(line, "\r"))
		}
	}
	b, call := testAgentDispatch(t, world)
	ctx := gate.WithOutputOwner(context.Background(), "first")
	other := gate.WithOutputOwner(context.Background(), "second")
	open := func() string {
		result := call(ctx, tools.NameTerminalShellOpen, []byte("{}"))
		var job struct {
			ID string `json:"job_id"`
		}
		if result.IsError || json.Unmarshal(result.Structured, &job) != nil || job.ID == "" {
			t.Fatalf("open: %s", result.Text)
		}
		return job.ID
	}
	id := open()
	job := []byte(fmt.Sprintf(`{"job_id":%q}`, id))
	input := []byte(fmt.Sprintf(`{"job_id":%q,"data":"hello","enter":true}`, id))
	if !call(other, tools.NameTerminalShellSend, input).IsError || !call(other, tools.NameTerminalPoll, job).IsError || !call(other, tools.NameTerminalStop, job).IsError {
		t.Fatal("shell shared between clients")
	}
	for i := 0; i < 2; i++ {
		if result := call(ctx, tools.NameTerminalShellSend, input); result.IsError {
			t.Fatal(result.Text)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		result := call(ctx, tools.NameTerminalPoll, job)
		if strings.Contains(result.Text, "line 2: hello") {
			break
		}
		if result.IsError || time.Now().After(deadline) {
			t.Fatal(result.Text)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if call(ctx, tools.NameTerminalStop, job).IsError || !call(ctx, tools.NameTerminalShellSend, input).IsError {
		t.Fatal("shell not stopped")
	}
	id = open()
	active := b.findJob(id)
	job = []byte(fmt.Sprintf(`{"job_id":%q}`, id))
	if err := b.auditLog.SetSetting(agentModeSetting, "ask"); err != nil {
		t.Fatal(err)
	}
	if !call(ctx, tools.NameTerminalShellOpen, []byte("{}")).Denied {
		t.Fatal("shell survived downgrade")
	}
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("job still running")
	}
	if !call(ctx, tools.NameTerminalPoll, job).IsError {
		t.Fatal("shell output readable after access downgrade")
	}
	if err := b.auditLog.SetSetting(agentModeSetting, "allow-all"); err != nil {
		t.Fatal(err)
	}
	id = open()
	active = b.findJob(id)
	saveAgentState(t, world, false)
	job = []byte(fmt.Sprintf(`{"job_id":%q}`, id))
	if !call(ctx, tools.NameTerminalPoll, job).IsError {
		t.Fatal("shell output readable after host revocation")
	}
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("shell still running on a revoked host")
	}
}
