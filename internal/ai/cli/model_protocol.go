package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"time"
)

var errModelDiscovery = ErrModelDiscovery

// ErrModelsUnsupported means the installed CLI cannot provide a complete catalog.
var ErrModelsUnsupported = errors.New("cli: model_discovery_unsupported")

// queryModelProtocol exchanges metadata only. It never sends a prompt, starts a
// thread or exposes tools. On success as well as failure, the private process
// group is stopped and reaped before its working directory is removed.
func queryModelProtocol(ctx context.Context, spec command, first any, receive func([]byte, func(any) error) (bool, error)) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, spec.program, spec.args...)
	cmd.Dir, cmd.Env = spec.dir, processEnv(spec.env)
	cmd.WaitDelay = 2 * time.Second
	configureProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errModelDiscovery
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errModelDiscovery
	}
	cmd.Stderr = &boundedWriter{limit: maxStderr}
	if err = cmd.Start(); err != nil {
		return errModelDiscovery
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	send := func(value any) error {
		if json.NewEncoder(stdin).Encode(value) != nil {
			return errModelDiscovery
		}
		return nil
	}
	if err = send(first); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), maxLine)
	total := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		total += len(line) + 1
		if total > maxOutput {
			return errors.New("cli: output_limit")
		}
		if !json.Valid(line) {
			return errModelDiscovery
		}
		done, err := receive(line, send)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errModelDiscovery
}
