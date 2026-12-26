package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"motty/internal/ai/mcp"
	"motty/internal/buildinfo"
	"motty/internal/selfupdate"
	"motty/internal/update"
	"motty/internal/workbench"
)

const (
	mcpResumeState = "MOTTY_MCP_RESUME_STATE" // also set by pre-supervisor builds
	mcpWorkerMode  = "MOTTY_MCP_WORKER"
	mcpSavedRoots  = "MOTTY_MCP_SAVED_ROOTS"
)

// A replacement needs the original target bindings even when the directories
// are offline. Keep them out of the command line and the client's protocol.
func mcpWorkerEnv(resume string, previous *mcp.WorkerState) []string {
	mode := "start"
	env := os.Environ()
	if previous != nil {
		mode, resume = "restore", previous.Resume
		roots, _ := json.Marshal(previous.SavedRoots) // map[string]string
		env = append(env, mcpSavedRoots+"="+string(roots))
	}
	return append(env, mcpWorkerMode+"="+mode, mcpResumeState+"="+resume)
}

func serveMCP(ctx context.Context, flags *flag.FlagSet, options workbench.AgentOptions) error {
	resume, mode := os.Getenv(mcpResumeState), os.Getenv(mcpWorkerMode)
	roots := os.Getenv(mcpSavedRoots)
	os.Unsetenv(mcpResumeState)
	os.Unsetenv(mcpWorkerMode)
	os.Unsetenv(mcpSavedRoots)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	current, err := os.Lstat(exe)
	if err != nil {
		return err
	}
	changed := func() bool {
		now, err := os.Lstat(exe)
		return err == nil && !os.SameFile(current, now)
	}
	if mode != "" {
		if mode != "start" && mode != "restore" {
			return errors.New("invalid MCP worker mode")
		}
		options.Reload = workbench.AgentReload{
			Supervised: true, Restoring: mode == "restore",
			Resume: resume, Changed: changed,
		}
		if options.Reload.Restoring {
			if err := json.Unmarshal([]byte(roots), &options.Reload.SavedRoots); err != nil || options.Reload.SavedRoots == nil {
				return errors.New("missing or invalid MCP transfer directory bindings")
			}
		}
		return workbench.ServeAgentMCP(ctx, os.Stdin, os.Stdout, options)
	}

	var watch *selfupdate.MacReplacement
	if !buildinfo.Development {
		check, cancel := context.WithTimeout(ctx, 3*time.Second)
		watch, err = selfupdate.New("").WatchMacReplacement(check)
		cancel()
		if err != nil && !errors.Is(err, selfupdate.ErrUnsupported) {
			fmt.Fprintln(os.Stderr, "motty mcp-serve: automatic updates unavailable:", err)
		}
	}

	supervisor := mcp.Supervisor{
		Log:     os.Stderr,
		Pending: func() bool { return watch != nil && changed() },
		Command: func(ctx context.Context, previous *mcp.WorkerState) (*exec.Cmd, func(mcp.WorkerState) error, error) {
			verified := current
			version := buildinfo.Version
			ids := options.HostSelectors
			if previous != nil {
				ids, version = previous.HostIDs, previous.Version
			}
			if len(options.HostSelectors) != 0 && len(ids) == 0 {
				return nil, nil, errors.New("missing MCP host scope")
			}
			// Even crash recovery may encounter a different binary. Retain
			// the original signer and compare against the last accepted build.
			if changed() {
				if watch == nil || previous == nil {
					return nil, nil, errors.New("MCP executable changed unexpectedly")
				}
				_, candidate, err := watch.VerifiedExecutable(ctx, applicationID, version)
				if err != nil {
					return nil, nil, err
				}
				verified = candidate
			}
			if err := checkMCPExecutable(exe, verified); err != nil {
				return nil, nil, err
			}
			cmd := exec.Command(exe, mcpReloadArgs(flags, options, ids)[1:]...)
			cmd.Stderr = os.Stderr
			cmd.Env = mcpWorkerEnv(resume, previous)
			commit := func(ready mcp.WorkerState) error {
				if err := checkMCPExecutable(exe, verified); err != nil {
					return err
				}
				if os.SameFile(current, verified) {
					if ready.Version != version {
						return errors.New("unexpected MCP worker version")
					}
				} else if !update.Newer(version, ready.Version) {
					return errors.New("MCP worker did not upgrade")
				}
				current = verified
				return nil
			}
			return cmd, commit, nil
		},
	}
	return supervisor.Serve(ctx, os.Stdin, os.Stdout)
}

func checkMCPExecutable(exe string, verified os.FileInfo) error {
	now, err := os.Lstat(exe)
	if err != nil {
		return err
	}
	if !now.Mode().IsRegular() || !os.SameFile(verified, now) {
		return errors.New("MCP executable changed after verification")
	}
	return nil
}
