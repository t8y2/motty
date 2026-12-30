package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/portforward"
)

// Desktop-only port forward tools. Starting and stopping a forward needs the
// running window that owns its listener; the window-free server edits only the
// saved records through forward_list, forward_update, forward_create and
// forward_remove.
const (
	mcpForwardStart = "forward_start"
	mcpForwardStop  = "forward_stop"
)

func desktopForwardRuntimeTools() []tools.Spec {
	schema := json.RawMessage(`{"type":"object","properties":{"forward_id":{"type":"integer","minimum":1,"description":"Forward id from forward_list."}},"required":["forward_id"],"additionalProperties":false}`)
	return []tools.Spec{
		{
			Name: mcpForwardStart, Kind: tools.HostWrite, Schema: schema,
			Description: "Start a saved port forward by forward_id from forward_list. Uses a connected session or forward tunnel to its SSH host, or connects one in the background; the returned status may be waiting or starting, so call forward_list to see when it runs. Follows the HTTP MCP access level and requires an SSH host open to agents.",
		},
		{
			Name: mcpForwardStop, Kind: tools.HostWrite, Schema: schema,
			Description: "Stop a running, waiting or starting port forward by forward_id from forward_list and close its listener. The saved forward stays in the list. Follows the HTTP MCP access level and requires an SSH host open to agents.",
		},
	}
}

func decodeDesktopForwardID(raw []byte) (uint32, error) {
	var w struct {
		ForwardID *uint32 `json:"forward_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return 0, errors.New("invalid arguments: forward_id must be an integer from forward_list")
	}
	if w.ForwardID == nil || *w.ForwardID == 0 {
		return 0, errors.New("forward_id is required (from forward_list)")
	}
	return *w.ForwardID, nil
}

// desktopMCPForwardHost is the host that carries forward, the same one
// forwardHost dials, if agents may use it. When several hosts could be meant,
// all of them must be open to agents.
func (state *State) desktopMCPForwardHost(forward forwardRecord) (Host, error) {
	refused := errors.New("the SSH host of this port forward is not open to agents")
	hosts := state.forwardHostCandidates(forward)
	if len(hosts) == 0 || !hosts[0].isSSH() || hosts[0].mosh() || hosts[0].et() {
		return Host{}, refused
	}
	for _, host := range hosts {
		if !state.agentHosts[host.CatalogID] {
			return Host{}, refused
		}
	}
	return hosts[0], nil
}

// desktopMCPForward returns a saved forward and its carrying host, refusing
// forwards whose SSH host is not open to agents.
func (state *State) desktopMCPForward(id uint32) (forwardRecord, Host, error) {
	forward, ok := state.forwardByID(id)
	if !ok {
		return forwardRecord{}, Host{}, errors.New("no port forward has that forward_id")
	}
	host, err := state.desktopMCPForwardHost(forward)
	if err != nil {
		return forwardRecord{}, Host{}, err
	}
	return forward, host, nil
}

// desktopMCPForwardList lists the saved forwards whose SSH host is open to
// agents, with their runtime status.
func (state *State) desktopMCPForwardList() []forwardView {
	state.syncSharedForwards()
	views := make([]forwardView, 0, len(state.forwards))
	for _, forward := range state.forwards {
		if _, err := state.desktopMCPForwardHost(forward); err != nil {
			continue
		}
		views = append(views, forwardViewOf(forward, true))
	}
	return views
}

// desktopMCPUpdateForward applies a destination change to a saved forward. Like
// editing it in the Motty dialog, a running forward is stopped and saved fresh
// so its listener does not stay on the old destination.
func (state *State) desktopMCPUpdateForward(previous forwardRecord, a tools.ForwardUpdateArgs) (map[string]any, error) {
	if state.modal == modalNewForward && state.forwardEditor.editing && state.forwardEditor.forwardID == previous.ID {
		return nil, errors.New("finish editing this forward in the desktop before updating it through MCP")
	}
	index := -1
	for i := range state.forwards {
		if state.forwards[i].ID == previous.ID {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, errors.New("the forward no longer exists; list forwards again")
	}
	forward := &state.forwards[index]
	updated := *forward
	changed, err := applyForwardDestination(&updated, a)
	if err != nil {
		return nil, err
	}
	if !changed {
		return map[string]any{"status": "saved", "forward": forwardViewOf(*forward, true)}, nil
	}
	oldRecord := savedForwardOf(*forward)
	state.stopForwardRuntime(forward)
	forward.DestinationHost, forward.DestinationPort = updated.DestinationHost, updated.DestinationPort
	forward.lastError = ""
	forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	state.syncLinkWatch()
	state.status = state.messages.ForwardUpdated + forward.Label
	oldKey := configstore.Key{Kind: "forward", ID: savedForwardRecordID(oldRecord)}
	if err := state.saveWithResultModeRecovery(true, false, true, oldKey); err != nil {
		_ = state.refreshShared()
		state.invalidateWindow()
		if errors.Is(err, configstore.ErrConflict) {
			return nil, errors.New("forward update conflict; list forwards again before retrying")
		}
		return nil, errors.New("could not save the forward; check the desktop")
	}
	state.invalidateWindow()
	return map[string]any{"status": "saved", "forward": forwardViewOf(*forward, true)}, nil
}

// desktopMCPCreateForward adds a saved forward for an authorized host, leaving
// it stopped until start is requested or it auto-starts with its host.
func (state *State) desktopMCPCreateForward(a tools.ForwardCreateArgs) (map[string]any, error) {
	host, err := state.desktopMCPHost(a.HostID)
	if err != nil {
		return nil, err
	}
	forward := forwardRecordFromCreate(a, host, state.nextForwardID)
	if err := validateNewForward(state.forwards, forward); err != nil {
		return nil, err
	}
	forward.refresh(state.messages, true)
	state.forwards = append(state.forwards, forward)
	state.selectedForwardID = forward.ID
	state.nextForwardID++
	state.refreshForwardCount()
	state.status = state.messages.ForwardAdded + forward.Label
	if err := state.saveWithResultModeRecovery(true, false, true); err != nil {
		_ = state.refreshShared()
		state.invalidateWindow()
		if errors.Is(err, configstore.ErrConflict) {
			return nil, errors.New("forward create conflict; list forwards again before retrying")
		}
		return nil, errors.New("could not save the forward; check the desktop")
	}
	state.invalidateWindow()
	return map[string]any{"status": "saved", "forward": forwardViewOf(forward, true)}, nil
}

// desktopMCPRemoveForward removes a saved forward, stopping its listener first
// as the Forwards page does.
func (state *State) desktopMCPRemoveForward(previous forwardRecord) (map[string]any, error) {
	if state.modal == modalNewForward && state.forwardEditor.editing && state.forwardEditor.forwardID == previous.ID {
		return nil, errors.New("finish editing this forward in the desktop before removing it through MCP")
	}
	index := -1
	for i := range state.forwards {
		if state.forwards[i].ID == previous.ID {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, errors.New("the forward no longer exists; list forwards again")
	}
	forward := &state.forwards[index]
	oldRecord := savedForwardOf(*forward)
	oldKey := configstore.Key{Kind: "forward", ID: savedForwardRecordID(oldRecord)}
	id, label := forward.ID, forward.Label
	view := forwardViewOf(*forward, false)
	state.stopForwardRuntime(forward)
	state.forwards = slices.Delete(state.forwards, index, index+1)
	state.syncLinkWatch()
	if state.selectedForwardID == id {
		state.selectedForwardID = 0
		if len(state.forwards) > 0 {
			state.selectedForwardID = state.forwards[min(index, len(state.forwards)-1)].ID
		}
	}
	state.refreshForwardCount()
	state.status = state.messages.ForwardRemoved + label
	if err := state.saveWithResultModeRecovery(true, false, true, oldKey); err != nil {
		_ = state.refreshShared()
		state.invalidateWindow()
		if errors.Is(err, configstore.ErrConflict) {
			return nil, errors.New("forward remove conflict; list forwards again before retrying")
		}
		return nil, errors.New("could not save the forward; check the desktop")
	}
	state.invalidateWindow()
	return map[string]any{"status": "saved", "forward": view}, nil
}

// desktopMCPStartForward starts a saved forward unless it is already active.
// An error that fails synchronously is returned as a tool error; a forward that
// is still connecting or waiting asks the caller to check forward_list.
func (state *State) desktopMCPStartForward(previous forwardRecord) (map[string]any, error) {
	forward, ok := state.forwardByIDPointer(previous.ID)
	if !ok {
		return nil, errors.New("the forward no longer exists; list forwards again")
	}
	if savedForwardOf(*forward) != savedForwardOf(previous) {
		return nil, errors.New("forward changed during this request; list forwards and try again")
	}
	if !state.forwardActive(forward) {
		state.beginForwardStart(forward, nil)
		if forward.status == forwardStoppedError || forward.status == forwardHostUnavailable {
			if forward.lastError != "" {
				return nil, errors.New("could not start forward: " + forward.lastError)
			}
			return nil, errors.New("could not start forward")
		}
	}
	state.invalidateWindow()
	return map[string]any{"status": "ok", "forward": forwardViewOf(*forward, true)}, nil
}

// desktopMCPStopForward stops whatever the forward is doing, leaving its saved
// record in place.
func (state *State) desktopMCPStopForward(previous forwardRecord) (map[string]any, error) {
	forward, ok := state.forwardByIDPointer(previous.ID)
	if !ok {
		return nil, errors.New("the forward no longer exists; list forwards again")
	}
	if savedForwardOf(*forward) != savedForwardOf(previous) {
		return nil, errors.New("forward changed during this request; list forwards and try again")
	}
	state.stopForwardRecord(forward)
	state.status = state.messages.ForwardStoppedStatus + forward.Label
	state.invalidateWindow()
	return map[string]any{"status": "ok", "forward": forwardViewOf(*forward, true)}, nil
}

func isDesktopForwardTool(name string) bool {
	switch name {
	case tools.NameForwardList, tools.NameForwardUpdate, tools.NameForwardCreate, tools.NameForwardRemove, mcpForwardStart, mcpForwardStop:
		return true
	}
	return false
}

func desktopForwardResult(result any) gate.Result {
	data, err := json.Marshal(result)
	if err != nil {
		return desktopHostFailure(err)
	}
	return gate.Result{Text: string(data), Structured: data}
}

func desktopForwardReadOnly() gate.Result {
	return gate.Result{Text: "this connection is read-only", IsError: true, Denied: true}
}

// desktopForwardSummary describes what an approval will do with a forward.
func desktopForwardSummary(lang i18n.Language, tool string, forward forwardRecord, host Host) string {
	var action, actionRU string
	switch tool {
	case tools.NameForwardCreate:
		action, actionRU = "Create port forward", "Создать проброс портов"
	case tools.NameForwardRemove:
		action, actionRU = "Remove port forward", "Удалить проброс портов"
	case mcpForwardStart:
		action, actionRU = "Start port forward", "Запустить проброс портов"
	case mcpForwardStop:
		action, actionRU = "Stop port forward", "Остановить проброс портов"
	}
	listenerLabel, serverListener := "Listener", "Server listener"
	destination := "client-chosen destination"
	format := "%s\nForward: %s\nSSH host: %s (%s:%d)\nMode: %s\n%s: %s\nDestination: %s"
	if lang == i18n.Russian {
		action = actionRU
		listenerLabel, serverListener = "Адрес прослушивания", "Адрес прослушивания на сервере"
		destination = "выбирает клиент"
		format = "%s\nПроброс: %s\nХост SSH: %s (%s:%d)\nРежим: %s\n%s: %s\nНазначение: %s"
	}
	if !portforward.UsesClientDestination(forward.Mode) {
		destination = net.JoinHostPort(forward.DestinationHost, strconv.Itoa(int(forward.DestinationPort)))
	}
	if portforward.ListensRemotely(forward.Mode) {
		listenerLabel = serverListener
	}
	return fmt.Sprintf(format,
		action, forward.Label, host.Label, mcpDisplayAddress(host.Address), host.Port,
		forwardViewMode(forward.Mode), listenerLabel,
		net.JoinHostPort(forward.listenHost(), strconv.Itoa(int(forward.LocalPort))), destination)
}

func desktopSetApprover(access *gate.Gate, window *hubWindow, state *State) {
	access.Approver = func(ctx context.Context, request gate.Request) (bool, string, error) {
		if window.show != nil {
			state.aiPost(func(*State) { window.show() })
		}
		return state.aiApprover(ctx, request)
	}
}

// runDesktopForwardTool runs only on the HTTP hub, where the forwards are
// saved and run. It follows the HTTP access level: Observe can list forwards
// and nothing else, Ask requests approval in the desktop for a change, and
// Allow All saves without asking.
func (hub *AIHub) runDesktopForwardTool(ctx context.Context, name string, raw []byte) gate.Result {
	window, _, err := hub.resolve(ctx, "")
	if err != nil {
		return desktopHostFailure(err)
	}
	state := window.state
	if name == tools.NameForwardList {
		if _, err := tools.DecodeForwardList(raw); err != nil {
			return desktopHostFailure(err)
		}
		views, err := aiCall(state, ctx, func() ([]forwardView, error) { return state.desktopMCPForwardList(), nil })
		if err != nil {
			return desktopHostFailure(err)
		}
		return desktopForwardResult(map[string]any{"status": "ok", "forwards": views})
	}
	access := hub.gate()
	switch name {
	case tools.NameForwardUpdate:
		return hub.runDesktopForwardUpdate(ctx, state, window, access, raw)
	case tools.NameForwardCreate:
		return hub.runDesktopForwardCreate(ctx, state, window, access, raw)
	case tools.NameForwardRemove:
		return hub.runDesktopForwardRemove(ctx, state, window, access, raw)
	case mcpForwardStart, mcpForwardStop:
		return hub.runDesktopForwardRuntime(ctx, state, window, access, name, raw)
	}
	return desktopHostFailure(errors.New("unknown port forward tool " + name))
}

func (hub *AIHub) runDesktopForwardUpdate(ctx context.Context, state *State, window *hubWindow, access gate.Gate, raw []byte) gate.Result {
	a, err := tools.DecodeForwardUpdate(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	type forwardPlan struct {
		forward  forwardRecord
		language i18n.Language
		next     forwardRecord
		host     Host
		changed  bool
	}
	plan, err := aiCall(state, ctx, func() (forwardPlan, error) {
		forward, host, err := state.desktopMCPForward(a.ForwardID)
		if err != nil {
			return forwardPlan{}, err
		}
		next := forward
		changed, err := applyForwardDestination(&next, a)
		if err != nil {
			return forwardPlan{}, err
		}
		return forwardPlan{language: state.language, forward: forward, next: next, host: host, changed: changed}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	if !plan.changed {
		return desktopForwardResult(map[string]any{"status": "saved", "forward": forwardViewOf(plan.forward, true)})
	}
	destination := func(forward forwardRecord) string {
		return net.JoinHostPort(forward.DestinationHost, strconv.Itoa(int(forward.DestinationPort)))
	}
	format := "Change port forward destination\nForward: %s\nSSH host: %s (%s:%d)\n%s -> %s"
	if plan.language == i18n.Russian {
		format = "Изменить назначение проброса портов\nПроброс: %s\nХост SSH: %s (%s:%d)\n%s -> %s"
	}
	summary := fmt.Sprintf(format,
		plan.forward.Label, plan.host.Label, mcpDisplayAddress(plan.host.Address), plan.host.Port,
		destination(plan.forward), destination(plan.next))
	desktopSetApprover(&access, window, state)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: tools.NameForwardUpdate, Kind: tools.HostWrite, SessionLabel: plan.forward.Label,
		Summary: summary, Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	result, err := aiCall(state, ctx, func() (map[string]any, error) {
		current, _, err := state.desktopMCPForward(a.ForwardID)
		if err != nil {
			return nil, err
		}
		if savedForwardOf(current) != savedForwardOf(plan.forward) {
			return nil, errors.New("forward changed during this request; list forwards and try again")
		}
		return state.desktopMCPUpdateForward(current, a)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	return desktopForwardResult(result)
}

func (hub *AIHub) runDesktopForwardCreate(ctx context.Context, state *State, window *hubWindow, access gate.Gate, raw []byte) gate.Result {
	a, err := tools.DecodeForwardCreate(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	type createPlan struct {
		forward  forwardRecord
		language i18n.Language
		host     Host
	}
	plan, err := aiCall(state, ctx, func() (createPlan, error) {
		host, err := state.desktopMCPHost(a.HostID)
		if err != nil {
			return createPlan{}, err
		}
		forward := forwardRecordFromCreate(a, host, 0)
		if err := validateNewForward(state.forwards, forward); err != nil {
			return createPlan{}, err
		}
		return createPlan{language: state.language, forward: forward, host: host}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	desktopSetApprover(&access, window, state)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: tools.NameForwardCreate, Kind: tools.HostWrite, SessionLabel: plan.forward.Label,
		Summary:    desktopForwardSummary(plan.language, tools.NameForwardCreate, plan.forward, plan.host),
		Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	result, err := aiCall(state, ctx, func() (map[string]any, error) {
		return state.desktopMCPCreateForward(a)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	return desktopForwardResult(result)
}

func (hub *AIHub) runDesktopForwardRemove(ctx context.Context, state *State, window *hubWindow, access gate.Gate, raw []byte) gate.Result {
	id, err := decodeDesktopForwardID(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	type forwardPlan struct {
		forward  forwardRecord
		language i18n.Language
		host     Host
	}
	plan, err := aiCall(state, ctx, func() (forwardPlan, error) {
		forward, host, err := state.desktopMCPForward(id)
		if err != nil {
			return forwardPlan{}, err
		}
		return forwardPlan{language: state.language, forward: forward, host: host}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	desktopSetApprover(&access, window, state)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: tools.NameForwardRemove, Kind: tools.HostWrite, SessionLabel: plan.forward.Label,
		Summary:    desktopForwardSummary(plan.language, tools.NameForwardRemove, plan.forward, plan.host),
		Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	result, err := aiCall(state, ctx, func() (map[string]any, error) {
		current, _, err := state.desktopMCPForward(id)
		if err != nil {
			return nil, err
		}
		if savedForwardOf(current) != savedForwardOf(plan.forward) {
			return nil, errors.New("forward changed during this request; list forwards and try again")
		}
		return state.desktopMCPRemoveForward(current)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	return desktopForwardResult(result)
}

func (hub *AIHub) runDesktopForwardRuntime(ctx context.Context, state *State, window *hubWindow, access gate.Gate, name string, raw []byte) gate.Result {
	id, err := decodeDesktopForwardID(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	type forwardPlan struct {
		forward  forwardRecord
		language i18n.Language
		host     Host
	}
	plan, err := aiCall(state, ctx, func() (forwardPlan, error) {
		forward, host, err := state.desktopMCPForward(id)
		if err != nil {
			return forwardPlan{}, err
		}
		return forwardPlan{language: state.language, forward: forward, host: host}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}

	desktopSetApprover(&access, window, state)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.HostWrite, SessionLabel: plan.forward.Label,
		Summary:    desktopForwardSummary(plan.language, name, plan.forward, plan.host),
		Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	result, err := aiCall(state, ctx, func() (map[string]any, error) {
		current, host, err := state.desktopMCPForward(id)
		if err != nil {
			return nil, err
		}
		// The approval named plan.host: do not dial through another one.
		if savedForwardOf(current) != savedForwardOf(plan.forward) || host.CatalogID != plan.host.CatalogID {
			return nil, errors.New("forward changed during this request; list forwards and try again")
		}
		if name == mcpForwardStart {
			return state.desktopMCPStartForward(current)
		}
		return state.desktopMCPStopForward(current)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	return desktopForwardResult(result)
}
