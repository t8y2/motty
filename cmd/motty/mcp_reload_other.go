//go:build linux || windows

package main

import (
	"context"
	"flag"
	"os"

	"motty/internal/workbench"
)

func serveMCP(ctx context.Context, _ *flag.FlagSet, options workbench.AgentOptions) error {
	return workbench.ServeAgentMCP(ctx, os.Stdin, os.Stdout, options)
}
