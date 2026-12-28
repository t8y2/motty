//go:build darwin || windows || linux

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"motty/internal/datadir"
	"motty/internal/workbench"
)

// runMCPServe is the MCP server that needs no window: an MCP client starts
// `motty mcp-serve` as a child process and talks to it over stdio. It works on
// the saved hosts the user opened to agents, over connections of its own, and
// ends with its client. Only the protocol goes to stdout; what it has to say
// about itself goes to stderr.
func runMCPServe(args []string) int {
	flags := flag.NewFlagSet("mcp-serve", flag.ContinueOnError)
	dir := flags.String("data-dir", datadir.Current().Dir, "Motty configuration directory")
	client := flags.String("http-client", "", "Issue or replace a desktop HTTP client token for the selected hosts and exit")
	revoke := flags.String("revoke-http-client", "", "Revoke a named desktop HTTP client token and exit")
	allHosts := flags.Bool("all-hosts", false, "Grant a desktop HTTP client dynamic access to all authorized SSH or FTP/FTPS hosts (for --http-client)")
	var hosts []string
	flags.Func("host", "Limit this server to an authorized SSH or FTP/FTPS host by ID, name, user@address:port, or address (repeatable)", func(value string) error {
		hosts = append(hosts, value)
		return nil
	})
	access := flags.String("access", "", "Access ceiling: observe, ask, or allow-all (default observe for HTTP clients, allow-all for stdio)")
	allowSudo := flags.Bool("allow-sudo", false, "Enable sudo with the saved login password on the selected --host entries under full access; full-access servers without --host include it")
	sudoNoPassword := flags.Bool("sudo-nopasswd", false, "Offer passwordless sudo on the selected --host entries under full access")
	allowShell := flags.Bool("allow-shell", false, "Enable persistent SSH shells on the selected --host entries under full access; full-access servers without --host include it")
	var allowedTools []string
	flags.Func("allow-tool", "Restrict this client to the named MCP tools (repeatable)", func(name string) error {
		allowedTools = append(allowedTools, name)
		return nil
	})
	var transferRoots []string
	flags.Func("transfer-root", "Allow MCP file transfers within this local directory (repeatable; requires full access)", func(value string) error {
		transferRoots = append(transferRoots, value)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return 2
	}
	invalid := flags.NArg() > 0 || (*client != "" && *revoke != "")
	flags.Visit(func(f *flag.Flag) {
		if (f.Name == "http-client" || f.Name == "revoke-http-client" || f.Name == "access") && f.Value.String() == "" {
			invalid = true
		}
	})
	if invalid {
		flags.Usage()
		return 2
	}
	if *allHosts && *client == "" {
		fmt.Fprintln(os.Stderr, "motty mcp-serve: --all-hosts can only be used with --http-client")
		return 2
	}
	options := workbench.AgentOptions{
		KnownHostsPath: knownHostsPath(*dir),
		AIDatabasePath: aiDatabasePath(*dir),
		Keystore:       keystoreFor(*dir),
		Log:            os.Stderr,
		TransferRoots:  transferRoots,
		HostSelectors:  hosts,
		AllHosts:       *allHosts,
		AccessLimit:    *access,
		AllowedTools:   allowedTools,
		AllowSudo:      *allowSudo,
		SudoNoPassword: *sudoNoPassword,
		AllowShell:     *allowShell,
	}
	if *client != "" || *revoke != "" {
		name := *client
		if *revoke != "" {
			name = *revoke
		}
		token, err := workbench.ConfigureHTTPClient(options, name, *revoke != "")
		if err != nil {
			fmt.Fprintln(os.Stderr, "motty mcp-serve:", err)
			return 1
		}
		if token != "" {
			fmt.Fprintln(os.Stdout, token)
		}
		return 0
	}
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// On Windows the client's pipes are often inherited by other processes, so
	// stdin may never reach EOF once the client exits and the server would stay
	// alive holding motty.exe open; watchParent ends it with the client. Where
	// the pipe closes by itself, watchParent does nothing.
	defer watchParent(cancel)()
	options.Reload = mcpReload(ctx, flags, options)
	err := workbench.ServeAgentMCP(ctx, os.Stdin, os.Stdout, options)
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "motty mcp-serve:", err)
		return 1
	}
	return 0
}

// mcpReloadArgs keeps every startup restriction, replacing only the host
// selectors with the IDs they resolved to at the original launch. Func flags
// can occur more than once and have no String representation.
func mcpReloadArgs(flags *flag.FlagSet, options workbench.AgentOptions, hostIDs []string) []string {
	args := []string{os.Args[0], "mcp-serve"}
	flags.Visit(func(f *flag.Flag) {
		var values []string
		switch f.Name {
		case "host":
			values = hostIDs
		case "allow-tool":
			values = options.AllowedTools
		case "transfer-root":
			values = options.TransferRoots
		default:
			values = []string{f.Value.String()}
		}
		for _, value := range values {
			args = append(args, "--"+f.Name+"="+value)
		}
	})
	return args
}
