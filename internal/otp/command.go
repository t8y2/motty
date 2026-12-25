package otp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/ai/cli"
)

const (
	commandPrefix = "cmd:"
	// commandTimeout bounds how long a helper may run before its process tree
	// is terminated. Helpers run off the UI thread.
	commandTimeout = 10 * time.Second
)

// commandSource reads the cmd:<command> form. The prefix is case-insensitive,
// as otpauth: is, and the command is kept verbatim after one trim.
func commandSource(input string) (string, bool) {
	if len(input) < len(commandPrefix) || !strings.EqualFold(input[:len(commandPrefix)], commandPrefix) {
		return "", false
	}
	return strings.TrimSpace(input[len(commandPrefix):]), true
}

type Result struct {
	Code string
	Err  error
}

// commandCache is guarded: command helpers run on their own goroutines while
// the UI may ask for the same code window from several terminals. pending
// coalesces concurrent requests for one (command, window).
var commandCache = struct {
	sync.Mutex
	entries map[string]Result
	pending map[string]*commandPending
	changed chan struct{}
}{
	entries: map[string]Result{},
	pending: map[string]*commandPending{},
}

type commandPending struct {
	done   chan struct{}
	result Result
}

// commandTimeoutValue can be shortened by a test.
var commandTimeoutValue atomic.Int64

// commandNotify, when set by the workbench, asks the event loop to run Wake
// after a background command completes. It must never block.
var commandNotify atomic.Value // func() callback; nil when no workbench is attached

// SetCommandNotify registers a nonblocking wake callback for completed helpers.
func SetCommandNotify(notify func()) {
	commandNotify.Store(notify)
}

func commandDuration() time.Duration {
	if value := commandTimeoutValue.Load(); value > 0 {
		return time.Duration(value)
	}
	return commandTimeout
}

func commandKey(secret Secret, now time.Time) string {
	period := secret.Period
	if period <= 0 {
		period = defaultPeriod
	}
	return fmt.Sprintf("%d\x00%s", now.Unix()/int64(period), secret.Command)
}

// RequestAsync starts a command-source lookup without waiting for it. The
// returned channel delivers one Result; TOTP secrets are answered immediately.
func (secret Secret) RequestAsync(now time.Time) <-chan Result {
	out := make(chan Result, 1)
	if secret.Command == "" {
		out <- Result{Code: secret.code(now)}
		close(out)
		return out
	}
	key := commandKey(secret, now)
	commandCache.Lock()
	if cached, ok := commandCache.entries[key]; ok {
		commandCache.Unlock()
		out <- cached
		close(out)
		return out
	}
	p := commandCache.pending[key]
	if p == nil {
		p = &commandPending{done: make(chan struct{})}
		commandCache.pending[key] = p
		commandCache.Unlock()
		go func() {
			output, err := runCommandWithTimeout(secret.Command, commandEnv(), commandDuration())
			result := Result{Code: strings.TrimSpace(output), Err: err}
			if result.Err == nil && result.Code == "" {
				result.Err = ErrCommandOutput
			}
			if result.Err == nil && strings.ContainsAny(result.Code, "\r\n") {
				result.Err = fmt.Errorf("%w: output has more than one line", ErrCommandOutput)
				result.Code = ""
			}
			commandCache.Lock()
			delete(commandCache.pending, key)
			if len(commandCache.entries) >= 128 {
				commandCache.entries = map[string]Result{}
			}
			commandCache.entries[key] = result
			p.result = result
			close(p.done)
			commandCache.Unlock()
			if notify, ok := commandNotify.Load().(func()); ok && notify != nil {
				go notify()
			}
		}()
	} else {
		commandCache.Unlock()
	}
	go func() {
		<-p.done
		out <- p.result
		close(out)
	}()
	return out
}

// TryResult starts or joins a command request and reports a completed result
// without blocking. The returned channel can be polled again on each Wake.
func (secret Secret) TryResult(now time.Time) (*Result, <-chan Result) {
	ch := secret.RequestAsync(now)
	select {
	case result := <-ch:
		return &result, nil
	default:
		return nil, ch
	}
}

func commandCode(secret Secret, now time.Time) (string, error) {
	// Synchronous callers (MCP, host tests and compatibility entry points)
	// wait for the same async request; UI prompt paths use requestCommand
	// directly and poll from Wake instead of blocking.
	result := <-secret.RequestAsync(now)
	return result.Code, result.Err
}

// CodeAsync starts any OTP source without blocking the calling thread.
// WaitCode is the synchronous form for callers that have no UI event loop.
func (secret Secret) WaitCode(now time.Time) (string, error) {
	result := <-secret.RequestAsync(now)
	return result.Code, result.Err
}

// pollCommand returns a completed response without blocking. nil means the
// helper is still running and the caller should retry after Wake.
func pollCommand(ch <-chan Result) (*Result, bool) {
	select {
	case result, ok := <-ch:
		if !ok {
			return nil, true
		}
		return &result, true
	default:
		return nil, false
	}
}

// commandEnv gives helpers the same login-shell PATH as the other local CLIs
// Motty starts, so Homebrew or version-manager commands work when launched
// from Finder or Dock rather than an interactive terminal.
func commandEnv() []string {
	env := append([]string(nil), osEnviron()...)
	if path := cli.PathEnv(); len(path) > 0 {
		env = append(env, path...)
	}
	return env
}

// context import kept for command_exec.go? command.go itself starts background
// work through requestCommand; command_exec.go owns timeout cancellation.
var _ = context.Background
