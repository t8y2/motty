//go:build linux || windows

package main

import (
	"context"
	"flag"

	"motty/internal/workbench"
)

func mcpReload(context.Context, *flag.FlagSet, workbench.AgentOptions) workbench.AgentReload {
	return workbench.AgentReload{}
}
