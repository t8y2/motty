package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"
)

const maxTriggerCommands = 4

type triggerCommandResult struct {
	ID   uint64
	Name string
	Err  error
}

type triggerCommands struct {
	next    uint64
	running map[uint64]context.CancelFunc
	results chan triggerCommandResult
	// Tests can substitute a runner without starting native programs.
	run func(context.Context, string) error
}

func (state *State) startTriggerCommand(name, command string) error {
	if state.closed {
		return errors.New("window is closed")
	}
	commands := &state.triggers.commands
	if len(commands.running) >= maxTriggerCommands {
		return errors.New(state.messages.Triggers.CommandBusy)
	}
	if commands.results == nil {
		commands.results = make(chan triggerCommandResult, maxTriggerCommands)
	}
	if commands.running == nil {
		commands.running = make(map[uint64]context.CancelFunc)
	}
	commands.next++
	id := commands.next
	ctx, cancel := context.WithCancel(context.Background())
	commands.running[id] = cancel
	run, results := commands.run, commands.results
	if run == nil {
		run = runTriggerLocalCommand
	}
	go func() {
		err := run(ctx, command)
		results <- triggerCommandResult{ID: id, Name: name, Err: err}
		state.postWake()
	}()
	return nil
}

func (state *State) drainTriggerCommands() {
	commands := &state.triggers.commands
	for {
		select {
		case result := <-commands.results:
			if cancel, ok := commands.running[result.ID]; ok {
				cancel()
				delete(commands.running, result.ID)
			}
			if state.appAccessBlocked() {
				continue
			}
			message := state.messages.Triggers.SentFmt
			if result.Err != nil {
				message = state.messages.Triggers.FailedFmt
			}
			state.status = fmt.Sprintf(message, result.Name)
			if result.Err != nil {
				state.status += " " + result.Err.Error()
			}
		default:
			return
		}
	}
}

func (state *State) stopTriggerCommands() {
	for _, cancel := range state.triggers.commands.running {
		cancel()
	}
}

func runTriggerLocalCommand(ctx context.Context, text string) error {
	var command *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := os.Getenv("COMSPEC")
		if shell == "" {
			shell = "cmd.exe"
		}
		command = exec.CommandContext(ctx, shell, "/D", "/S", "/C", text)
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		command = exec.CommandContext(ctx, shell, "-c", text)
	}
	command.Stdout, command.Stderr = io.Discard, io.Discard
	return runLocalShellCommand(command)
}

// A shell may launch children that keep the output pipes open. Cancel the
// process tree and bound the wait for any descriptors that outlive it.
func runLocalShellCommand(command *exec.Cmd) error {
	command.WaitDelay = 2 * time.Second
	prepareLocalShellCommand(command)
	return command.Run()
}
