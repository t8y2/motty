package workbench

import (
	"encoding/json"
	"strings"
	"testing"

	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

func mustDecodeHostEdit(t *testing.T, raw string) tools.HostEditArgs {
	t.Helper()
	args, err := tools.DecodeHostEdit([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return args
}

func hostEditResult(t *testing.T, state *State, raw string) (status, hostID string) {
	t.Helper()
	value, err := state.editHostCatalog(mustDecodeHostEdit(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Status string `json:"status"`
		HostID string `json:"host_id"`
	}
	if err := json.Unmarshal([]byte(value), &result); err != nil {
		t.Fatalf("result %q: %v", value, err)
	}
	return result.Status, result.HostID
}

func savedCatalogOnDisk(t *testing.T, state *State) savedState {
	t.Helper()
	entries, local, err := state.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := joinState(entries, local[localKey])
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestAIHostCatalogEditsLiveCatalogAndPersists(t *testing.T) {
	state := newTestState(t, testOptions(t))
	status, hostID := hostEditResult(t, state, `{"action":"create","label":"Lab SSH","address":"192.168.14.138","user":"root","group":"Lab/Prod"}`)
	if status != "saved" || hostID == "" {
		t.Fatalf("create result = %q, %q", status, hostID)
	}
	host, ok := state.hostByCatalogID(hostID)
	if !ok || host.Label != "Lab SSH" || host.Address != "192.168.14.138" || host.User != "root" || host.Group != "Lab/Prod" {
		t.Fatalf("created host = %+v, %v", host, ok)
	}
	if state.agentHosts[hostID] {
		t.Fatal("a host created by the assistant was opened to agents")
	}
	if saved := savedCatalogOnDisk(t, state); !savedHostExists(saved.Hosts, hostID) {
		t.Fatal("created host was not persisted")
	}
	if state.hostGroupIndex("Lab/Prod") < 0 || state.hostGroupIndex("Lab") < 0 {
		t.Fatalf("group paths were not created: %+v", state.hostGroups)
	}
	read := queryHostCatalog(state.snapshot(), tools.HostQueryArgs{Action: "read", ID: hostID})
	if !strings.Contains(read, `"status":"ok"`) || !strings.Contains(read, `"label":"Lab SSH"`) || strings.Contains(read, "password") {
		t.Fatalf("query read = %s", read)
	}
	groups := queryHostCatalog(state.snapshot(), tools.HostQueryArgs{Action: "groups", Limit: 50})
	if !strings.Contains(groups, `"name":"Lab/Prod"`) {
		t.Fatalf("query groups = %s", groups)
	}

	status, _ = hostEditResult(t, state, `{"action":"update","host_id":"`+hostID+`","label":"Lab SSH 2","port":2222,"group":""}`)
	if status != "saved" {
		t.Fatalf("update status = %q", status)
	}
	host, ok = state.hostByCatalogID(hostID)
	if !ok || host.Label != "Lab SSH 2" || host.Port != 2222 || host.Group != "" {
		t.Fatalf("updated host = %+v, %v", host, ok)
	}
	saved := savedCatalogOnDisk(t, state)
	updated, ok := savedHostByID(saved.Hosts, hostID)
	if !ok || updated.Label != "Lab SSH 2" || updated.Port != 2222 || updated.Group != "" {
		t.Fatalf("updated saved host = %+v, %v", updated, ok)
	}

	status, _ = hostEditResult(t, state, `{"action":"delete","host_id":"`+hostID+`"}`)
	if status != "saved" {
		t.Fatalf("delete status = %q", status)
	}
	if _, ok := state.hostByCatalogID(hostID); ok || savedHostExists(savedCatalogOnDisk(t, state).Hosts, hostID) {
		t.Fatal("deleted host remained in the live or saved catalog")
	}
}

func savedHostByID(hosts []savedHost, id string) (savedHost, bool) {
	for _, host := range hosts {
		if host.ID == id {
			return host, true
		}
	}
	return savedHost{}, false
}

func savedHostExists(hosts []savedHost, id string) bool {
	_, ok := savedHostByID(hosts, id)
	return ok
}

func TestAIHostCatalogRefusesDeletingConnectedHost(t *testing.T) {
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("unused") }}
	state, _ := assistantTestSession(t, model)
	host := state.hosts[0]
	status, _ := hostEditResult(t, state, `{"action":"delete","host_id":"`+host.CatalogID+`"}`)
	if status != "conflict" {
		t.Fatalf("delete connected host status = %q", status)
	}
	if _, ok := state.hostByCatalogID(host.CatalogID); !ok {
		t.Fatal("connected host was removed")
	}
}

func TestAIHostCreationAsksAndSavesConnection(t *testing.T) {
	model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
		if index == 0 {
			return []llm.Event{{Kind: llm.EventToolCall, ToolCall: &llm.ToolCall{ID: "q1", Name: tools.NameHostQuery, Arguments: `{"action":"hosts","query":"192.168.14.138"}`}}}
		}
		if index == 1 {
			return []llm.Event{{Kind: llm.EventToolCall, ToolCall: &llm.ToolCall{ID: "e1", Name: tools.NameHostEdit, Arguments: `{"action":"create","label":"Lab SSH","address":"192.168.14.138","user":"root"}`}}}
		}
		return textTurn("Saved the connection.")
	}}
	state, _ := assistantTestSession(t, model)
	state.setAIPanelVisibility(true)
	before := len(state.hosts)
	ask(state, "帮我新建一个ssh连接，192.168.14.138 root admin", agent.ModeAgent)
	pumpUntil(t, state, "host edit approval", func() bool { return len(state.ai.approvals) > 0 })
	approval := state.ai.approvals[0]
	if approval.request.Tool != tools.NameHostEdit || approval.request.Kind != tools.HostWrite ||
		approval.request.Assessment.Level != risk.Medium || !strings.Contains(approval.request.Summary, "Create saved host: Lab SSH") ||
		!strings.Contains(approval.request.Summary, "192.168.14.138") {
		t.Fatalf("approval request = %+v", approval.request)
	}
	if len(state.hosts) != before {
		t.Fatal("host was created before the user approved")
	}
	if len(model.requests) == 0 || !hasToolSpec(model.requests[0].Tools, tools.NameHostQuery) || !hasToolSpec(model.requests[0].Tools, tools.NameHostEdit) {
		t.Fatalf("Agent request did not offer host tools: %+v", model.requests)
	}
	queried := false
	for _, item := range state.ai.items {
		if item.kind == aiTool && item.call.Name == tools.NameHostQuery && item.status == aiToolDone {
			queried = true
		}
	}
	if !queried {
		t.Fatalf("host_query did not run before the edit: %+v", state.ai.items)
	}
	state.aiAnswerApproval(true)
	pumpUntil(t, state, "host edit finished", func() bool { return state.ai.run == nil })
	if len(state.hosts) != before+1 {
		t.Fatalf("hosts after approval = %d, want %d", len(state.hosts), before+1)
	}
	var created *Host
	for index := range state.hosts {
		if state.hosts[index].Label == "Lab SSH" {
			created = &state.hosts[index]
			break
		}
	}
	if created == nil || created.Address != "192.168.14.138" || created.User != "root" {
		t.Fatalf("created host missing or wrong: %+v", state.hosts)
	}
	if state.agentHosts[created.CatalogID] {
		t.Fatal("created host was opened to agents")
	}
}

func hasToolSpec(specs []llm.ToolSpec, name string) bool {
	for _, spec := range specs {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func TestAIHostToolLabelsAreLocalized(t *testing.T) {
	for _, messages := range []i18n.AIPanelMessages{i18n.For(i18n.English).AIPanel, i18n.For(i18n.Chinese).AIPanel, i18n.For(i18n.TraditionalChinese).AIPanel} {
		if messages.ToolHostsQuery == "" || messages.ToolHostsEdit == "" {
			t.Fatalf("missing localized host tool: %+v", messages)
		}
	}
	for _, name := range []string{tools.NameHostQuery, tools.NameHostEdit} {
		if aiToolTitle(i18n.For(i18n.English).AIPanel, name) == name {
			t.Fatalf("%s has no localized title", name)
		}
		if aiToolIcon(name) == iconFile {
			t.Fatalf("%s has no host icon", name)
		}
	}
}
