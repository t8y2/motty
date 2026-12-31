package gate

import (
	"context"
	"strings"
	"testing"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

func TestMCPCommandBlocklistRechecksAfterApproval(t *testing.T) {
	backend := &fakeBackend{}
	var policy CommandBlocklist
	approvals := 0
	g := Gate{
		Backend:          backend,
		Policy:           risk.Policy{Enabled: true, AutoUpTo: risk.Low},
		CommandBlocklist: func() CommandBlocklist { return policy },
		Approver: func(context.Context, Request) (bool, string, error) {
			approvals++
			var err error
			policy, err = ParseCommandBlocklist("(?m)^touch\\b\r\n\r\n")
			if err != nil {
				t.Fatal(err)
			}
			return true, "", nil
		},
	}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		result := g.Run(ctx, tools.NameTerminalExec, []byte(`{"command":"echo ready\ntouch blocked"}`))
		if !result.Denied || !strings.Contains(result.Text, ErrCommandBlocked.Error()) {
			t.Fatalf("call %d: %+v", i, result)
		}
	}
	if approvals != 1 || backend.execs.Load() != 0 {
		t.Fatalf("approvals=%d commands=%d", approvals, backend.execs.Load())
	}
	if result := g.Run(ctx, tools.NameTerminalExec, []byte(`{"command":"echo ready"}`)); result.IsError {
		t.Fatal(result.Text)
	}
}

func TestMCPInvalidCommandBlocklistFailsClosed(t *testing.T) {
	backend := &fakeBackend{}
	policy, err := ParseCommandBlocklist("[")
	if err == nil {
		t.Fatal("invalid rule accepted")
	}
	g := Gate{Backend: backend, Mode: ModeAllowAll, CommandBlocklist: func() CommandBlocklist { return policy }}
	ctx := context.Background()
	if result := g.Run(ctx, tools.NameTerminalExec, []byte(`{"command":"echo ready"}`)); !result.Denied {
		t.Fatalf("invalid policy allowed command: %+v", result)
	}
	if result := g.Run(ctx, tools.NameTerminalSend, []byte(`{"data":"x"}`)); !result.Denied {
		t.Fatalf("invalid policy allowed raw input: %+v", result)
	}
	if result := g.Run(ctx, tools.NameListSessions, []byte(`{}`)); result.IsError {
		t.Fatalf("invalid policy blocked session listing: %+v", result)
	}
}
