package remotetools

import (
	"context"
	"strconv"
)

// BatchItemOutcome records the result for one target inside a batch operation.
type BatchItemOutcome struct {
	Key   string
	Label string
	Err   error
}

// BatchResult aggregates per-item outcomes so one failure never aborts or hides
// the remaining items.
type BatchResult struct {
	Outcomes  []BatchItemOutcome
	Succeeded int
	Failed    int
}

func (r *BatchResult) add(key, label string, err error) {
	r.Outcomes = append(r.Outcomes, BatchItemOutcome{Key: key, Label: label, Err: err})
	if err != nil {
		r.Failed++
	} else {
		r.Succeeded++
	}
}

// FirstError returns the first item error, or nil when every item succeeded.
func (r BatchResult) FirstError() error {
	for _, o := range r.Outcomes {
		if o.Err != nil {
			return o.Err
		}
	}
	return nil
}

// BatchContainerAction runs one container lifecycle action across a list of
// containers, resolving the container engine once upfront.
func BatchContainerAction(ctx context.Context, runner Runner, action Action, containers []Container) BatchResult {
	var result BatchResult
	if len(containers) == 0 {
		return result
	}
	resolved, _, err := ResolveEngine(ctx, runner)
	if err != nil {
		for _, c := range containers {
			result.add(c.ID, c.Name, err)
		}
		return result
	}
	for _, c := range containers {
		if ctx.Err() != nil {
			result.add(c.ID, c.Name, ctx.Err())
			continue
		}
		label := c.Name
		if label == "" {
			label = c.ID
		}
		result.add(c.ID, label, Do(ctx, resolved, action, c.ID))
	}
	return result
}

// BatchRemoveResources removes multiple images, volumes, or networks,
// continuing past individual engine refusals (e.g. resource in use).
func BatchRemoveResources(ctx context.Context, runner Runner, kind Kind, resources []Resource) BatchResult {
	var result BatchResult
	if len(resources) == 0 {
		return result
	}
	resolved, _, err := ResolveEngine(ctx, runner)
	if err != nil {
		for _, res := range resources {
			result.add(res.Key, resourceLabel(res), err)
		}
		return result
	}
	for _, res := range resources {
		if ctx.Err() != nil {
			result.add(res.Key, resourceLabel(res), ctx.Err())
			continue
		}
		result.add(res.Key, resourceLabel(res), RemoveResource(ctx, resolved, kind, res.Key))
	}
	return result
}

func resourceLabel(res Resource) string {
	if len(res.Cells) > 0 && res.Cells[0] != "" {
		return res.Cells[0]
	}
	return res.Key
}

// BatchSignalProcesses signals each verified process via SendSignalToProcess so
// every target keeps its StartIdentity PID-reuse guard.
func BatchSignalProcesses(ctx context.Context, runner Runner, processes []Process, signal Signal) BatchResult {
	var result BatchResult
	for _, proc := range processes {
		key := ProcessKey(proc)
		label := "PID " + strconv.Itoa(proc.PID)
		if ctx.Err() != nil {
			result.add(key, label, ctx.Err())
			continue
		}
		result.add(key, label, SendSignalToProcess(ctx, runner, proc, signal))
	}
	return result
}
