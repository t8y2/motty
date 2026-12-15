package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/configstore"
)

// desktopMCPForwardHost finds the authorized plain SSH host that carries
// forward. A forward belongs to a destination, not to one host profile, so any
// matching host that is open to agents authorizes it.
func (state *State) desktopMCPForwardHost(forward forwardRecord) (Host, error) {
	for _, host := range state.hosts {
		if !forward.matchesHost(host) || !state.agentHosts[host.CatalogID] {
			continue
		}
		if host.isSSH() && !host.mosh() && !host.et() {
			return host, nil
		}
	}
	return Host{}, errors.New("the SSH host of this port forward is not open to agents")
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
	tunnelID := forward.sessionID
	forward.stop()
	forward.DestinationHost, forward.DestinationPort = updated.DestinationHost, updated.DestinationPort
	forward.lastError = ""
	forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	state.releaseForwardTunnel(tunnelID)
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

func desktopForwardResult(result any) gate.Result {
	data, err := json.Marshal(result)
	if err != nil {
		return desktopHostFailure(err)
	}
	return gate.Result{Text: string(data), Structured: data}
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
	a, err := tools.DecodeForwardUpdate(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return gate.Result{Text: "this connection is read-only", IsError: true, Denied: true}
	}
	type forwardPlan struct {
		forward forwardRecord
		next    forwardRecord
		host    Host
		changed bool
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
		return forwardPlan{forward: forward, next: next, host: host, changed: changed}, nil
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
	summary := fmt.Sprintf("Change port forward destination\nForward: %s\nSSH host: %s (%s:%d)\n%s -> %s",
		plan.forward.Label, plan.host.Label, mcpDisplayAddress(plan.host.Address), plan.host.Port,
		destination(plan.forward), destination(plan.next))
	access.Approver = func(ctx context.Context, request gate.Request) (bool, string, error) {
		if window.show != nil {
			state.aiPost(func(*State) { window.show() })
		}
		return state.aiApprover(ctx, request)
	}
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.HostWrite, SessionLabel: plan.forward.Label,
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
