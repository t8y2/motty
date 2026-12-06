package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func TestServeAgentMCPHostScope(t *testing.T) {
	world := newAgentWorld(t)
	hosts := []savedHost{
		{ID: "host_web", Label: "web", Address: "127.0.0.1", User: "ops", Port: world.server.port, savedTransport: savedTransport{Authentication: "password"}},
		{ID: "host_other", Label: "other", Address: "example.test", User: "ops", Port: 22},
	}
	saveAgentHosts(t, world, hosts, []string{"host_web", "host_other"})
	if err := os.WriteFile(filepath.Join(world.server.root, "hello"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := store.Open(world.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range hosts {
		if err := log.RecordAudit(store.AuditEntry{At: time.Now(), HostID: host.ID, Tool: "terminal_exec", Summary: "activity-" + host.ID, Outcome: store.AuditOK}); err != nil {
			t.Fatal(err)
		}
	}
	log.Close()
	const listHosts = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`
	const listSessions = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_sessions","arguments":{}}}`
	const activity = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"host_activity","arguments":{}}}`
	const read = `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"sftp_read","arguments":{"path":"hello"}}}`
	const outside = `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"sftp_read","arguments":{"session":"host_other","path":"hello"}}}`
	for _, selector := range []string{"host_web", "web", "127.0.0.1", fmt.Sprintf("ops@127.0.0.1:%d", world.server.port)} {
		t.Run(selector, func(t *testing.T) {
			options := world.options
			options.HostSelectors = []string{selector, "host_web"}
			replies := serveAgent(t, options, listHosts, listSessions, activity, read, outside)
			for _, id := range []int{1, 2, 3} {
				if !strings.Contains(replies[id], "host_web") || strings.Contains(replies[id], "host_other") {
					t.Errorf("reply %d = %s", id, replies[id])
				}
			}
			if !strings.Contains(replies[4], "hello") || strings.Contains(replies[4], `"isError":true`) {
				t.Errorf("read without session = %s", replies[4])
			}
			if !strings.Contains(replies[5], `"isError":true`) || strings.Contains(replies[5], "example.test") {
				t.Errorf("read outside the scope = %s", replies[5])
			}
		})
	}
	options := world.options
	options.HostSelectors = []string{"web", "other"}
	replies := serveAgent(t, options, listHosts, read)
	if !strings.Contains(replies[1], "host_web") || !strings.Contains(replies[1], "host_other") || !strings.Contains(replies[4], `"isError":true`) {
		t.Fatalf("two selected hosts = %s, read without session = %s", replies[1], replies[4])
	}
}

func TestServeAgentMCPRejectsInvalidHostSelectorsBeforeServing(t *testing.T) {
	world := newAgentWorld(t)
	saveAgentHosts(t, world, []savedHost{
		{ID: "host_one", Label: "shared", Address: "one.test", User: "ops", Port: 22},
		{ID: "host_two", Label: "host_private", Address: "shared", User: "ops", Port: 22},
		{ID: "host_private", Label: "private-label", Address: "private.test", Port: 22},
	}, []string{"host_one", "host_two"})
	for _, selectors := range [][]string{{""}, {"  "}, {"unknown"}, {"one.test", "missing"}, {"host_private"}, {"shared"}} {
		options := world.options
		options.HostSelectors = selectors
		var output strings.Builder
		err := ServeAgentMCP(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &output, options)
		if err == nil || output.Len() != 0 {
			t.Errorf("selectors %q served a client, error = %v", selectors, err)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, "--host") || strings.Contains(msg, "private-label") || strings.Contains(msg, "private.test") {
			t.Errorf("selectors %q gave %v", selectors, err)
		}
		if selectors[0] == "shared" && (!strings.Contains(msg, "host_one") || !strings.Contains(msg, "host_two")) {
			t.Errorf("ambiguous selector did not suggest the matching authorized IDs: %v", err)
		}
	}
}

func TestAgentHostScopeFollowsPermissionChangesByStableID(t *testing.T) {
	world := newAgentWorld(t)
	selected := savedHost{ID: "host_web", Label: "web", Address: "web.test", User: "ops", Port: 22}
	other := savedHost{ID: "host_other", Label: "other", Address: "other.test", User: "ops", Port: 22}
	saveAgentHosts(t, world, []savedHost{selected, other}, []string{selected.ID})
	catalog, err := readAgentCatalog(world.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	b := newAgentBackend(catalog, world.options.withDefaults())
	t.Cleanup(b.Close)
	if err := b.limitToHosts([]string{"web"}); err != nil {
		t.Fatal(err)
	}
	list := func() []Host {
		t.Helper()
		if err := b.RefreshPermissions(context.Background()); err != nil {
			t.Fatal(err)
		}
		return b.currentHosts()
	}
	selected.Label = other.ID
	other.Label = "web"
	saveAgentHosts(t, world, []savedHost{selected, other}, []string{selected.ID, other.ID})
	if got := list(); len(got) != 1 || got[0].CatalogID != selected.ID || got[0].Label != selected.Label {
		t.Fatalf("selecting by label followed a different ID after a rename: %+v", got)
	}
	if _, err := b.resolve(other.ID); err == nil {
		t.Fatal("an out-of-scope ID was accepted as another host's label")
	}
	if _, err := b.resolve(other.Label); err == nil {
		t.Fatal("a newly authorized host inherited a selected label")
	}
	saveAgentHosts(t, world, []savedHost{selected, other}, []string{other.ID})
	if got := list(); len(got) != 0 {
		t.Fatalf("revocation left hosts visible: %+v", got)
	}
	if _, err := b.resolve(""); err == nil {
		t.Fatal("the empty intersection chose a default host")
	}
	saveAgentHosts(t, world, []savedHost{selected, other}, []string{selected.ID, other.ID})
	if got := list(); len(got) != 1 || got[0].CatalogID != selected.ID {
		t.Fatalf("restoring access to the selected ID: %+v", got)
	}
}

func TestAgentHostScopeCanSelectAnIPv6EndpointWithADomainLogin(t *testing.T) {
	world := newAgentWorld(t)
	world.catalog.hosts[0].Address = "2001:db8::1"
	world.catalog.hosts[0].User = "ops@example.test"
	b := world.backend()
	if err := b.limitToHosts([]string{fmt.Sprintf("ops@example.test@[2001:db8::1]:%d", world.server.port)}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentHostScopeHidesRetainedWorkAfterRevocation(t *testing.T) {
	world, root := newAgentTransferWorld(t)
	log, err := store.Open(world.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	b := world.backend()
	b.auditLog = log
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	if err := b.limitToHosts([]string{"web"}); err != nil {
		t.Fatal(err)
	}
	ctx := gate.WithOutputOwner(context.Background(), "client")
	local := filepath.Join(root, "report.txt")
	if err := os.WriteFile(local, []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	transfer, err := b.StartTransfer(ctx, tools.TransferArgs{LocalPath: local, RemotePath: "report.txt", Wait: true}, true)
	if err != nil || transfer.State != "completed" {
		t.Fatalf("transfer before revocation = %+v, %v", transfer, err)
	}
	job, err := b.JobStart(ctx, tools.TerminalStartArgs{Command: "echo hello"})
	if err != nil {
		t.Fatal(err)
	}
	saveAgentState(t, world, false)
	if err := b.RefreshPermissions(ctx); err != nil {
		t.Fatal(err)
	}
	if all, err := b.Transfers(ctx, ""); err != nil || len(all) != 0 {
		t.Errorf("transfer list after revocation = %+v, %v", all, err)
	}
	if _, err := b.Transfers(ctx, transfer.ID); err == nil {
		t.Error("the revoked host's transfer was still readable by ID")
	}
	if _, err := b.CancelTransfer(ctx, transfer.ID); err == nil {
		t.Error("a cancellation returned the revoked host's transfer")
	}
	if _, err := b.JobPoll(ctx, tools.TerminalPollArgs{JobID: job.ID}); !errors.Is(err, gate.ErrNoJob) {
		t.Errorf("poll after revocation = %v", err)
	}
	if _, err := b.JobStop(ctx, tools.TerminalStopArgs{JobID: job.ID}); !errors.Is(err, gate.ErrNoJob) {
		t.Errorf("stop after revocation = %v", err)
	}
}

func TestAgentHostScopeFiltersMixedAuditRecordsBeforeTheLimit(t *testing.T) {
	world := newAgentWorld(t)
	b := world.backend()
	log, err := store.Open(world.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	b.auditLog = log
	if err := b.limitToHosts([]string{"web"}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []store.AuditEntry{
		{HostID: "host_web", Tool: "sftp_read", Summary: "public.txt", Outcome: store.AuditOK},
		{HostID: "host_web,host_other", Tool: "terminal_exec_many", Summary: "inspect other-host-private-path", Outcome: store.AuditOK},
	} {
		if err := log.RecordAudit(item); err != nil {
			t.Fatal(err)
		}
	}
	for _, session := range []string{"", "host_web"} {
		got, err := b.Activity(context.Background(), tools.HostActivityArgs{Session: session, Limit: 1})
		if err != nil || len(got) != 1 || got[0].Summary != "public.txt" {
			t.Errorf("activity for %q = %+v, %v", session, got, err)
		}
	}
}
