package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"motty/internal/ai/llm"
)

type scriptProvider struct {
	turns [][]llm.Event
	idx   int
}

func (p *scriptProvider) Models(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func (p *scriptProvider) Stream(context.Context, llm.Request) (<-chan llm.Event, error) {
	ch := make(chan llm.Event, len(p.turns[p.idx]))
	for _, ev := range p.turns[p.idx] {
		ch <- ev
	}
	p.idx++
	close(ch)
	return ch, nil
}

func TestRunRetriesOnceOnInvalidToolArgs(t *testing.T) {
	badErr := fmt.Errorf("tool call %q: %w (12 bytes, unexpected end of JSON input)", "terminal_exec", llm.ErrInvalidToolArgs)
	p := &scriptProvider{
		turns: [][]llm.Event{
			{{Kind: llm.EventError, Err: badErr}},
			{
				{Kind: llm.EventText, Text: "recovered"},
				{Kind: llm.EventDone, StopReason: "stop", Usage: llm.Usage{InputTokens: 10, OutputTokens: 5}},
			},
		},
	}
	msgs, err := Run(context.Background(), Config{
		Provider: p,
		Model:    "test-model",
	}, nil, "run", nil)
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if p.idx != 2 {
		t.Fatalf("provider called %d times, want 2", p.idx)
	}
	if len(msgs) != 2 || msgs[0].Role != llm.RoleUser || msgs[1].Role != llm.RoleAssistant || msgs[1].Text != "recovered" {
		t.Fatalf("unexpected msgs: %+v", msgs)
	}
}

func TestRunStopsAfterInvalidToolArgsRetryExhausted(t *testing.T) {
	badErr := fmt.Errorf("tool call %q: %w (12 bytes, unexpected end of JSON input)", "terminal_exec", llm.ErrInvalidToolArgs)
	p := &scriptProvider{
		turns: [][]llm.Event{
			{{Kind: llm.EventError, Err: badErr}},
			{{Kind: llm.EventError, Err: badErr}},
		},
	}
	_, err := Run(context.Background(), Config{
		Provider: p,
		Model:    "test-model",
	}, nil, "run", nil)
	if !errors.Is(err, llm.ErrInvalidToolArgs) {
		t.Fatalf("got err=%v, want ErrInvalidToolArgs", err)
	}
	if p.idx != 2 {
		t.Fatalf("provider called %d times, want 2", p.idx)
	}
}

func TestRunDoesNotRetryInvalidToolArgsAfterText(t *testing.T) {
	badErr := fmt.Errorf("tool call %q: %w (12 bytes, unexpected end of JSON input)", "terminal_exec", llm.ErrInvalidToolArgs)
	p := &scriptProvider{
		turns: [][]llm.Event{
			{
				{Kind: llm.EventText, Text: "partial answer"},
				{Kind: llm.EventError, Err: badErr},
			},
			{{Kind: llm.EventText, Text: "should not run"}},
		},
	}
	_, err := Run(context.Background(), Config{
		Provider: p,
		Model:    "test-model",
	}, nil, "run", nil)
	if !errors.Is(err, llm.ErrInvalidToolArgs) {
		t.Fatalf("got err=%v, want ErrInvalidToolArgs", err)
	}
	if p.idx != 1 {
		t.Fatalf("provider called %d times, want 1", p.idx)
	}
}
