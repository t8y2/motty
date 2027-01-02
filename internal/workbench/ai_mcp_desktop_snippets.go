package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

// Desktop-only snippet tools. They list the window's saved library and type
// chosen entries into specified desktop sessions. The window-free server has
// no sessions to type into.
const (
	mcpSnippetList    = "snippet_list"
	mcpSnippetExecute = "snippet_execute"

	mcpSnippetMaxBatch    = 8
	mcpSnippetMaxInterval = 60_000

	mcpSnippetChangedReason = "snippet changed after approval"
)

func desktopSnippetTools() []tools.Spec {
	listSchema := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	executeSchema := json.RawMessage(`{"type":"object","properties":{` +
		`"session_ids":{"type":"array","minItems":1,"maxItems":8,"uniqueItems":true,"items":{"type":"string","minLength":1,"maxLength":256},"description":"Session ids from list_sessions, one to eight."},` +
		`"snippet_ids":{"type":"array","minItems":1,"maxItems":8,"uniqueItems":true,"items":{"type":"string","minLength":1},"description":"Snippet ids from snippet_list, one to eight."},` +
		`"interval_ms":{"type":"integer","minimum":0,"maximum":60000,"description":"Delay after each successful send on a session before the next snippet. Default 0. Does not wait for remote command completion."},` +
		`"variables":{"type":"object","additionalProperties":{"type":"string"},"description":"Values for snippet placeholders. Names only; values are not returned."}` +
		`},"required":["session_ids","snippet_ids"],"additionalProperties":false}`)
	return []tools.Spec{
		{
			Name: mcpSnippetList, Kind: tools.Read, Schema: listSchema,
			Description: "List saved snippets the desktop library can send: id, name, group, bound_host, run, lines, background and variable names. Does not return command text, notes, default values or shortcuts. Observe, Ask and Allow all may call it. Desktop HTTP MCP only.",
		},
		{
			Name: mcpSnippetExecute, Kind: tools.Exec, Schema: executeSchema,
			Description: "Send one to eight saved snippets to one to eight desktop sessions from list_sessions. Each session runs the snippets in order; sessions run in parallel. interval_ms waits after that session's last successful send and does not wait for the remote command. Host-bound snippets send only to a matching saved host and never open a tab. Skips background snippets, Go-template control snippets, missing required variables, and sessions that cannot take input. One approval covers the batch. Follows the HTTP MCP access level. Desktop HTTP MCP only.",
		},
	}
}

func isDesktopSnippetTool(name string) bool {
	return name == mcpSnippetList || name == mcpSnippetExecute
}

func snippetHasGoTemplateControl(command string) bool {
	_, offsets := collectVariableMatches(command)
	return len(offsets) > 0
}

type desktopSnippetView struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Group         string   `json:"group"`
	BoundHost     string   `json:"bound_host"`
	Run           bool     `json:"run"`
	Lines         bool     `json:"lines"`
	Background    bool     `json:"background"`
	VariableNames []string `json:"variable_names"`
}

type desktopSnippetOutcome struct {
	SessionID string `json:"session_id"`
	SnippetID string `json:"snippet_id"`
	Status    string `json:"status"`
	At        string `json:"at"`
	Reason    string `json:"reason,omitempty"`
}

type desktopSnippetExecuteArgs struct {
	SessionIDs []string
	SnippetIDs []string
	Interval   time.Duration
	Variables  map[string]string
}

func decodeDesktopSnippetJSON(raw []byte, v any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid arguments: " + err.Error())
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("invalid arguments: trailing data after the JSON object")
	}
	return nil
}

func decodeDesktopSnippetList(raw []byte) error {
	return decodeDesktopSnippetJSON(raw, &struct{}{})
}

func decodeDesktopSnippetExecute(raw []byte) (desktopSnippetExecuteArgs, error) {
	var w struct {
		SessionIDs []string          `json:"session_ids"`
		SnippetIDs []string          `json:"snippet_ids"`
		IntervalMS *int              `json:"interval_ms"`
		Variables  map[string]string `json:"variables"`
	}
	if err := decodeDesktopSnippetJSON(raw, &w); err != nil {
		return desktopSnippetExecuteArgs{}, err
	}
	if err := uniqueNamedIDs("session_ids", w.SessionIDs, "list_sessions"); err != nil {
		return desktopSnippetExecuteArgs{}, err
	}
	if err := uniqueNamedIDs("snippet_ids", w.SnippetIDs, "snippet_list"); err != nil {
		return desktopSnippetExecuteArgs{}, err
	}
	for _, id := range w.SessionIDs {
		if len(id) > tools.MaxSessionLen {
			return desktopSnippetExecuteArgs{}, fmt.Errorf("session_ids entry is longer than %d bytes", tools.MaxSessionLen)
		}
	}
	interval := 0
	if w.IntervalMS != nil {
		interval = *w.IntervalMS
	}
	if interval < 0 || interval > mcpSnippetMaxInterval {
		return desktopSnippetExecuteArgs{}, fmt.Errorf("interval_ms must be between 0 and %d", mcpSnippetMaxInterval)
	}
	vars := w.Variables
	if vars == nil {
		vars = map[string]string{}
	}
	return desktopSnippetExecuteArgs{
		SessionIDs: w.SessionIDs,
		SnippetIDs: w.SnippetIDs,
		Interval:   time.Duration(interval) * time.Millisecond,
		Variables:  vars,
	}, nil
}

func uniqueNamedIDs(field string, ids []string, source string) error {
	if len(ids) < 1 || len(ids) > mcpSnippetMaxBatch {
		return fmt.Errorf("%s must name between 1 and %d distinct values from %s", field, mcpSnippetMaxBatch, source)
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" {
			return fmt.Errorf("%s contains an empty id; take them from %s", field, source)
		}
		if seen[id] {
			return fmt.Errorf("%s lists %q twice", field, id)
		}
		seen[id] = true
	}
	return nil
}

func (state *State) desktopMCPSnippetList() []desktopSnippetView {
	views := make([]desktopSnippetView, 0, len(state.snippets.list))
	for _, entry := range state.snippets.list {
		if entry.recordID == "" {
			continue
		}
		names := make([]string, 0, len(parseSnippetVariables(entry.Command)))
		for _, def := range parseSnippetVariables(entry.Command) {
			names = append(names, def.Name)
		}
		views = append(views, desktopSnippetView{
			ID:            entry.recordID,
			Name:          entry.Name,
			Group:         entry.Group,
			BoundHost:     entry.BoundHost,
			Run:           entry.Run,
			Lines:         entry.Lines,
			Background:    entry.Background,
			VariableNames: names,
		})
	}
	return views
}

func desktopSnippetOutcomeAt(sessionID, snippetID, status, reason string) desktopSnippetOutcome {
	return desktopSnippetOutcome{
		SessionID: sessionID,
		SnippetID: snippetID,
		Status:    status,
		At:        time.Now().UTC().Format(time.RFC3339),
		Reason:    reason,
	}
}

type desktopSnippetSessionPlan struct {
	handle    string
	local     string
	window    *hubWindow
	id        uint32
	label     string
	catalogID string
}

type desktopSnippetExecPlan struct {
	language i18n.Language
	sessions []desktopSnippetSessionPlan
	snippets []snippet
	sendable []desktopSnippetPair
}

type desktopSnippetPair struct {
	session desktopSnippetSessionPlan
	entry   snippet
	command string
}

func (hub *AIHub) runDesktopSnippetTool(ctx context.Context, name string, raw []byte) gate.Result {
	window, _, err := hub.resolve(ctx, "")
	if err != nil {
		return desktopHostFailure(err)
	}
	state := window.state
	if name == mcpSnippetList {
		if err := decodeDesktopSnippetList(raw); err != nil {
			return desktopHostFailure(err)
		}
		views, err := aiCall(state, ctx, func() ([]desktopSnippetView, error) {
			return state.desktopMCPSnippetList(), nil
		})
		if err != nil {
			return desktopHostFailure(err)
		}
		return desktopForwardResult(map[string]any{"status": "ok", "snippets": views})
	}
	if name != mcpSnippetExecute {
		return desktopHostFailure(errors.New("unknown snippet tool " + name))
	}
	return hub.runDesktopSnippetExecute(ctx, window, raw)
}

func (hub *AIHub) runDesktopSnippetExecute(ctx context.Context, window *hubWindow, raw []byte) gate.Result {
	args, err := decodeDesktopSnippetExecute(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	sessions, err := hub.desktopSnippetSessions(ctx, args.SessionIDs)
	if err != nil {
		return desktopHostFailure(err)
	}
	plan, err := aiCall(window.state, ctx, func() (desktopSnippetExecPlan, error) {
		return window.state.desktopSnippetExecPlan(sessions, args.SnippetIDs, args.Variables)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	plan.sessions = sessions
	if len(plan.sendable) > 0 {
		desktopSetApprover(&access, window)
		if denied := access.AuthorizeAction(ctx, gate.Request{
			Tool: mcpSnippetExecute, Kind: tools.Exec, Session: plan.sendable[0].session.handle,
			SessionLabel: strings.Join(desktopSnippetLabels(plan.sendable), ", "),
			Summary:      desktopSnippetExecuteSummary(plan.language, plan.sendable),
			Assessment:   desktopSnippetAssessment(plan.sendable),
		}); denied != nil {
			return *denied
		}
	}
	results := hub.runDesktopSnippetBatch(ctx, window.state, plan, args)
	return desktopForwardResult(map[string]any{"status": "ok", "results": results})
}

func (hub *AIHub) desktopSnippetSessions(ctx context.Context, ids []string) ([]desktopSnippetSessionPlan, error) {
	sessions := make([]desktopSnippetSessionPlan, 0, len(ids))
	for _, handle := range ids {
		if handle == "" {
			return nil, errors.New("session_ids must name sessions from list_sessions")
		}
		window, local, err := hub.resolve(ctx, handle)
		if err != nil || local == "" {
			return nil, errors.New("provide complete desktop session_ids from list_sessions")
		}
		plan, err := aiCall(window.state, ctx, func() (desktopSnippetSessionPlan, error) {
			session, err := window.state.aiSession(local)
			if err != nil {
				return desktopSnippetSessionPlan{}, errors.New("provide complete desktop session_ids from list_sessions")
			}
			label := session.Title
			if label == "" {
				label = handle
			} else {
				label = label + " (" + handle + ")"
			}
			return desktopSnippetSessionPlan{
				handle: handle, local: local, window: window, id: session.ID, label: label,
				catalogID: session.savedCatalogID(),
			}, nil
		})
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, plan)
	}
	return sessions, nil
}

func (state *State) desktopSnippetExecPlan(sessions []desktopSnippetSessionPlan, snippetIDs []string, variables map[string]string) (desktopSnippetExecPlan, error) {
	plan := desktopSnippetExecPlan{language: state.language, sessions: sessions}
	for _, id := range snippetIDs {
		index := state.snippetIndexByRecordID(id)
		if index < 0 {
			return desktopSnippetExecPlan{}, errors.New("no snippet has that snippet_id")
		}
		plan.snippets = append(plan.snippets, state.snippets.list[index])
	}
	for _, session := range sessions {
		for _, entry := range plan.snippets {
			command, reason := desktopSnippetSkipReason(entry, session, variables)
			if reason != "" {
				continue
			}
			plan.sendable = append(plan.sendable, desktopSnippetPair{session: session, entry: entry, command: command})
		}
	}
	return plan, nil
}

func desktopSnippetSkipReason(entry snippet, session desktopSnippetSessionPlan, variables map[string]string) (command, reason string) {
	if entry.Background {
		return "", "background snippet"
	}
	if snippetHasGoTemplateControl(entry.Command) {
		return "", "Go template control snippet"
	}
	resolved, ok := applySnippetVariables(entry.Command, variables)
	if !ok {
		return "", "required variable missing"
	}
	if entry.BoundHost != "" && session.catalogID != entry.BoundHost {
		return "", "snippet is bound to a different host"
	}
	return resolved, ""
}

func desktopSnippetLabels(pairs []desktopSnippetPair) []string {
	var labels []string
	seen := make(map[string]bool)
	for _, pair := range pairs {
		if seen[pair.session.label] {
			continue
		}
		seen[pair.session.label] = true
		labels = append(labels, pair.session.label)
	}
	return labels
}

func desktopSnippetExecuteSummary(lang i18n.Language, pairs []desktopSnippetPair) string {
	var names []string
	seenName := make(map[string]bool)
	var commands []string
	seenCmd := make(map[string]bool)
	for _, pair := range pairs {
		if !seenName[pair.entry.Name] {
			seenName[pair.entry.Name] = true
			names = append(names, pair.entry.Name)
		}
		if !seenCmd[pair.command] {
			seenCmd[pair.command] = true
			commands = append(commands, agent.Redact(pair.command))
		}
	}
	format := "Send saved snippets to desktop sessions\nSessions: %s\nSnippets: %s\n%s"
	if lang == i18n.Russian {
		format = "Отправить фрагменты в сеансы\nСеансы: %s\nФрагменты: %s\n%s"
	}
	return fmt.Sprintf(format, strings.Join(desktopSnippetLabels(pairs), ", "), strings.Join(names, ", "), strings.Join(commands, "\n"))
}

func desktopSnippetAssessment(pairs []desktopSnippetPair) risk.Assessment {
	var highest risk.Assessment
	for _, pair := range pairs {
		next := risk.Classify(pair.command)
		if next.Level > highest.Level {
			highest = next
		}
	}
	if highest.Level < risk.Medium {
		highest.Level = risk.Medium
	}
	return highest
}

func desktopSnippetPairOf(sendable []desktopSnippetPair, sessionHandle, snippetID string) (desktopSnippetPair, bool) {
	for _, pair := range sendable {
		if pair.session.handle == sessionHandle && pair.entry.recordID == snippetID {
			return pair, true
		}
	}
	return desktopSnippetPair{}, false
}

// currentDesktopSnippetSession refreshes the session's host from state. Local
// handles are only unique within a window, so a session that belongs to another
// window keeps the host it was planned with.
func currentDesktopSnippetSession(state *State, session desktopSnippetSessionPlan) desktopSnippetSessionPlan {
	if session.window == nil || session.window.state != state {
		return session
	}
	if sess, err := state.aiSession(session.local); err == nil {
		session.catalogID = sess.savedCatalogID()
		session.id = sess.ID
	}
	return session
}

func desktopSnippetApprovedCommand(state *State, pair desktopSnippetPair, variables map[string]string) (command, reason string) {
	index := state.snippetIndexByRecordID(pair.entry.recordID)
	if index < 0 {
		return "", "snippet no longer exists"
	}
	live := state.snippets.list[index]
	session := currentDesktopSnippetSession(state, pair.session)
	resolved, reason := desktopSnippetSkipReason(live, session, variables)
	if reason != "" {
		return "", reason
	}
	if resolved != pair.command || live.Run != pair.entry.Run || live.Lines != pair.entry.Lines || live.BoundHost != pair.entry.BoundHost {
		return "", mcpSnippetChangedReason
	}
	return pair.command, ""
}

func desktopSnippetUnapprovedReason(state *State, session desktopSnippetSessionPlan, entry snippet, variables map[string]string) string {
	index := state.snippetIndexByRecordID(entry.recordID)
	if index < 0 {
		return "snippet no longer exists"
	}
	session = currentDesktopSnippetSession(state, session)
	_, reason := desktopSnippetSkipReason(state.snippets.list[index], session, variables)
	if reason == "" {
		return mcpSnippetChangedReason
	}
	return reason
}

func (hub *AIHub) runDesktopSnippetBatch(ctx context.Context, library *State, plan desktopSnippetExecPlan, args desktopSnippetExecuteArgs) []desktopSnippetOutcome {
	nSess, nSnip := len(plan.sessions), len(plan.snippets)
	results := make([]desktopSnippetOutcome, nSess*nSnip)
	var wg sync.WaitGroup
	workers := make(chan struct{}, mcpSnippetMaxBatch)
	for si, session := range plan.sessions {
		wg.Add(1)
		workers <- struct{}{}
		go func(si int, session desktopSnippetSessionPlan) {
			defer wg.Done()
			defer func() { <-workers }()
			stopReason := ""
			var own desktopSendPendingOwner
			for pi, entry := range plan.snippets {
				idx := si*nSnip + pi
				if ctx.Err() != nil {
					results[idx] = desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", ctx.Err().Error())
					continue
				}
				if stopReason != "" {
					results[idx] = desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", stopReason)
					continue
				}
				pair, ok := desktopSnippetPairOf(plan.sendable, session.handle, entry.recordID)
				if !ok {
					results[idx] = hub.skipUnapprovedDesktopSnippet(ctx, library, session, entry, args.Variables)
					continue
				}
				outcome, stop, nextOwn := hub.sendDesktopSnippet(ctx, library, pair, args.Variables, own)
				results[idx] = outcome
				if stop != "" {
					stopReason = stop
					continue
				}
				if outcome.Status == "sent" {
					own = nextOwn
					if pi+1 < nSnip && args.Interval > 0 {
						if err := waitDesktopSnippetInterval(ctx, args.Interval); err != nil {
							stopReason = err.Error()
						}
					}
				}
			}
		}(si, session)
	}
	wg.Wait()
	return results
}

func waitDesktopSnippetInterval(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (hub *AIHub) skipUnapprovedDesktopSnippet(ctx context.Context, library *State, session desktopSnippetSessionPlan, entry snippet, variables map[string]string) desktopSnippetOutcome {
	reason, err := aiCall(library, ctx, func() (string, error) {
		return desktopSnippetUnapprovedReason(library, session, entry, variables), nil
	})
	if err != nil {
		status := "failed"
		if errors.Is(err, errNoShell) || errors.Is(err, errAppLocked) {
			status = "skipped"
		}
		return desktopSnippetOutcomeAt(session.handle, entry.recordID, status, err.Error())
	}
	return desktopSnippetOutcomeAt(session.handle, entry.recordID, "skipped", reason)
}

type desktopSnippetSent struct {
	outcome       desktopSnippetOutcome
	stop          string
	own           desktopSendPendingOwner
	wait          chan pasteQueueResult
	waitSessionID uint32
	waitTerm      *terminal
}

type desktopSnippetPrepared struct {
	command string
	reason  string
}

func desktopSnippetCallError(session desktopSnippetSessionPlan, snippetID string, err error) (desktopSnippetOutcome, string, desktopSendPendingOwner) {
	status := "failed"
	stop := ""
	if errors.Is(err, errNoShell) || errors.Is(err, errAppLocked) {
		status = "skipped"
		if errors.Is(err, errNoShell) {
			stop = "session disconnected"
		}
	}
	return desktopSnippetOutcomeAt(session.handle, snippetID, status, err.Error()), stop, desktopSendPendingOwner{}
}

func desktopSnippetPasteOutcome(sessionHandle, snippetID string, term *terminal, res pasteQueueResult) (desktopSnippetOutcome, string, desktopSendPendingOwner) {
	switch res.outcome {
	case pasteQueueCompleted:
		return desktopSnippetOutcomeAt(sessionHandle, snippetID, "sent", ""), "", desktopSendPendingOwner{
			term:        term,
			inputSeq:    res.inputSeq,
			pendingText: res.pendingText,
			autofill:    res.autofill,
		}
	case pasteQueueUserTakeover:
		reason := errDesktopUserTakeover.Error()
		return desktopSnippetOutcomeAt(sessionHandle, snippetID, "failed", reason), reason, desktopSendPendingOwner{}
	case pasteQueueDisconnected:
		const reason = "session disconnected"
		return desktopSnippetOutcomeAt(sessionHandle, snippetID, "failed", reason), reason, desktopSendPendingOwner{}
	case pasteQueueCancelled:
		const reason = "snippet paste was cancelled"
		return desktopSnippetOutcomeAt(sessionHandle, snippetID, "failed", reason), reason, desktopSendPendingOwner{}
	default:
		const reason = "could not send snippet"
		return desktopSnippetOutcomeAt(sessionHandle, snippetID, "failed", reason), reason, desktopSendPendingOwner{}
	}
}

func (state *State) cancelDesktopSnippetPasteQueue(sessionID uint32, term *terminal, done chan pasteQueueResult) {
	state.aiPost(func(st *State) {
		session, ok := st.sessionByIDPointer(sessionID)
		if !ok || session.term != term || !term.pasteQueue.active || term.pasteQueue.done != done {
			return
		}
		term.endPasteQueue(pasteQueueCancelled)
	})
}

func (hub *AIHub) sendDesktopSnippet(ctx context.Context, library *State, pair desktopSnippetPair, variables map[string]string, own desktopSendPendingOwner) (desktopSnippetOutcome, string, desktopSendPendingOwner) {
	session := pair.session
	state := session.window.state
	write := func(command string, check bool) (desktopSnippetSent, error) {
		return aiCall(state, ctx, func() (desktopSnippetSent, error) {
			if check {
				var reason string
				command, reason = desktopSnippetApprovedCommand(state, pair, variables)
				if reason != "" {
					return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, pair.entry.recordID, "skipped", reason)}, nil
				}
			}
			return hub.finishDesktopSnippet(state, pair, command, own), nil
		})
	}
	var (
		result desktopSnippetSent
		err    error
	)
	if library != state {
		prep, prepErr := aiCall(library, ctx, func() (desktopSnippetPrepared, error) {
			command, reason := desktopSnippetApprovedCommand(library, pair, variables)
			return desktopSnippetPrepared{command: command, reason: reason}, nil
		})
		if prepErr != nil {
			return desktopSnippetCallError(session, pair.entry.recordID, prepErr)
		}
		if prep.reason != "" {
			return desktopSnippetOutcomeAt(session.handle, pair.entry.recordID, "skipped", prep.reason), "", desktopSendPendingOwner{}
		}
		result, err = write(prep.command, false)
	} else {
		result, err = write("", true)
	}
	if err != nil {
		return desktopSnippetCallError(session, pair.entry.recordID, err)
	}
	if result.wait != nil {
		select {
		case res := <-result.wait:
			return desktopSnippetPasteOutcome(session.handle, pair.entry.recordID, result.waitTerm, res)
		case <-ctx.Done():
			state.cancelDesktopSnippetPasteQueue(result.waitSessionID, result.waitTerm, result.wait)
			errText := ctx.Err().Error()
			return desktopSnippetOutcomeAt(session.handle, pair.entry.recordID, "failed", errText), errText, desktopSendPendingOwner{}
		}
	}
	return result.outcome, result.stop, result.own
}

func (hub *AIHub) finishDesktopSnippet(state *State, pair desktopSnippetPair, command string, own desktopSendPendingOwner) desktopSnippetSent {
	session := pair.session
	entry := pair.entry
	var ownPtr *desktopSendPendingOwner
	if own.term != nil {
		ownPtr = &own
	}
	target, err := state.desktopSendTargetFor(session.local, ownPtr)
	if err != nil {
		if errors.Is(err, errDesktopUserTakeover) {
			reason := err.Error()
			return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", reason), stop: reason}
		}
		if errors.Is(err, errDesktopTerminalChanged) {
			return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", err.Error()), stop: "session disconnected"}
		}
		status := "skipped"
		stop := ""
		if errors.Is(err, errNoShell) {
			stop = "session disconnected"
		}
		return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, status, err.Error()), stop: stop}
	}
	if entry.BoundHost != "" && target.hostID != entry.BoundHost {
		return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "skipped", "snippet is bound to a different host")}
	}
	if err := hub.commandBlocklist().Check(mcpSnippetExecute, command); err != nil {
		return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "blocked", err.Error())}
	}
	sess, err := state.aiSession(session.local)
	if err != nil {
		return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", err.Error()), stop: "session disconnected"}
	}
	if sess.ID != session.id {
		return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", errDesktopTerminalChanged.Error()), stop: "session disconnected"}
	}
	var pasteDone chan pasteQueueResult
	if entry.Lines && strings.Contains(command, "\n") {
		pasteDone = make(chan pasteQueueResult, 1)
	}
	if !state.deliverSnippetInputWithDone(entry, command, sess, true, pasteDone) {
		return desktopSnippetSent{outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "failed", "could not send snippet"), stop: "session disconnected"}
	}
	if pasteDone != nil {
		select {
		case res := <-pasteDone:
			outcome, stop, nextOwn := desktopSnippetPasteOutcome(session.handle, entry.recordID, sess.term, res)
			return desktopSnippetSent{outcome: outcome, stop: stop, own: nextOwn}
		default:
			return desktopSnippetSent{wait: pasteDone, waitSessionID: sess.ID, waitTerm: sess.term}
		}
	}
	return desktopSnippetSent{
		outcome: desktopSnippetOutcomeAt(session.handle, entry.recordID, "sent", ""),
		own: desktopSendPendingOwner{
			term:        sess.term,
			inputSeq:    sess.term.execInputSeq,
			pendingText: sess.term.execPendingText,
			autofill:    sess.term.autofill.HasInput(),
		},
	}
}
