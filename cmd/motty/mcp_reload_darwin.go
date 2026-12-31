package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"motty/internal/buildinfo"
	"motty/internal/selfupdate"
	"motty/internal/workbench"
)

const mcpResumeState = "MOTTY_MCP_RESUME_STATE"

func mcpReload(ctx context.Context, flags *flag.FlagSet, options workbench.AgentOptions) workbench.AgentReload {
	reload := workbench.AgentReload{Resume: os.Getenv(mcpResumeState)}
	os.Unsetenv(mcpResumeState)
	if buildinfo.Development {
		return reload
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	watch, err := selfupdate.New("").WatchMacReplacement(check)
	if err != nil {
		if !errors.Is(err, selfupdate.ErrUnsupported) {
			fmt.Fprintln(os.Stderr, "motty mcp-serve: automatic updates unavailable:", err)
		}
		return reload
	}
	var retry time.Time
	reload.Changed = watch.Changed
	reload.Pending = func() bool {
		return mcpInputReady(os.Stdin) && time.Now().After(retry) && watch.Changed()
	}
	reload.Apply = func(resume string, hostIDs []string) {
		check, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		exe, verified, err := watch.VerifiedExecutable(check, applicationID, buildinfo.Version)
		if err == nil && check.Err() == nil {
			err = execMCP(check, exe, verified, resume, mcpReloadArgs(flags, options, hostIDs))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "motty mcp-serve: keeping the current server after update:", err)
			retry = time.Now().Add(time.Minute)
		}
	}
	return reload
}

// Wait without reading ahead: the next request belongs to the new server
// if an update arrived while the client was idle.
func mcpInputReady(in *os.File) bool {
	fds := []unix.PollFd{{Fd: int32(in.Fd()), Events: unix.POLLIN}}
	for {
		_, err := unix.Poll(fds, -1)
		if err != unix.EINTR {
			return err == nil && fds[0].Revents&unix.POLLIN != 0
		}
	}
}

// Probe the replacement on private pipes with the same restrictions. A
// missing transfer root, incompatible flag or unreadable database must not
// cost the client its connection. Never send a real request to the probe.
func execMCP(ctx context.Context, exe string, verified os.FileInfo, resume string, args []string) error {
	before, err := os.Lstat(exe)
	if err != nil {
		return err
	}
	if !os.SameFile(verified, before) {
		return errors.New("replacement changed after verification")
	}
	probe := exec.CommandContext(ctx, exe, args[1:]...)
	probe.Env = append(os.Environ(), mcpResumeState+"="+resume)
	probe.Stdin = strings.NewReader(`{"jsonrpc":"2.0","method":"ping","id":1}` + "\n")
	probe.Stderr = os.Stderr
	reply, err := probe.Output()
	if err != nil {
		return fmt.Errorf("starting the replacement: %w", err)
	}
	if !bytes.Contains(reply, []byte(`"notifications/tools/list_changed"`)) || !bytes.Contains(reply, []byte(`"result":{}`)) {
		return errors.New("replacement did not resume the MCP session")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if now, err := os.Lstat(exe); err != nil || !os.SameFile(verified, now) {
		return errors.New("replacement changed during startup")
	}
	// Retain the client's PID, stdin and stdout. Only exec failure returns.
	return syscall.Exec(exe, args, probe.Env)
}
