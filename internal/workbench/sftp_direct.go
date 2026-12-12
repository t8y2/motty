package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path"
	"strconv"
	"strings"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// directCopyRunner is the part of a connection a server-run copy needs:
// commands whose session can reach this computer's ssh-agent, so the source
// server can authenticate to the destination with the user's own keys without
// those keys ever being copied to the server. AgentForwardAvailable reports
// whether that agent is actually reachable, so a copy that would need it is
// never queued on a machine that has none.
type directCopyRunner interface {
	ExecAgentForwarded(context.Context, string, int) (sshconn.ExecResult, error)
	StreamCommandAgentForwarded(context.Context, string, int, func([]byte) bool) error
	RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
	AgentForwardAvailable() bool
}

// directCopyKey names one queued server-run copy, waiting to fall back.
type directCopyKey struct {
	view *sftpView
	id   uint64
}

// directCopier answers whether a view's server could run copies itself, and
// which session represents it.
func (state *State) directCopier(view *sftpView) (directCopyRunner, *Session, bool) {
	if view == nil || view.transport == nil || view.local {
		return nil, nil, false
	}
	session, live := state.sftpSession(view)
	if !live || session.host.Protocol != protocolSSH {
		return nil, nil, false
	}
	runner, ok := view.transport.connection().(directCopyRunner)
	if !ok {
		return nil, nil, false
	}
	// The direct route authenticates to the destination through this computer's
	// ssh-agent. Without a reachable agent it can only fail with "connect to the
	// ssh-agent", so the copy belongs on the relayed path instead of being
	// queued as a direct attempt that leaves a failed card behind.
	if !runner.AgentForwardAvailable() {
		return nil, nil, false
	}
	return runner, session, true
}

// directTarget is what another server dials to reach this view's server: the
// user and address motty itself used, and the port beside it.
func (state *State) directTarget(view *sftpView) (target string, host string, port int, ok bool) {
	session, live := state.sftpSession(view)
	if !live || session.host.Protocol != protocolSSH {
		return "", "", 0, false
	}
	user := session.host.User
	if user == "" {
		user = state.login(session.host)
	}
	host = strings.TrimSuffix(strings.TrimPrefix(session.host.Address, "["), "]")
	if user == "" || host == "" {
		return "", "", 0, false
	}
	port = int(session.host.Port)
	if port == 0 {
		port = 22
	}
	dialHost := host
	if strings.ContainsRune(host, ':') {
		dialHost = "[" + host + "]"
	}
	return user + "@" + dialHost, host, port, true
}

// directKnownHosts are the trusted records for one address, the host keys the
// user already accepted, so a copy that leaves this computer still lands on a
// verified server. Empty means the destination's key is not on file.
func (state *State) directKnownHosts(host string, port int) string {
	if state.options.KnownHostsPath == "" {
		return ""
	}
	records := sshconn.TrustedHostRecords(state.options.KnownHostsPath, net.JoinHostPort(host, strconv.Itoa(port)))
	if len(records) == 0 {
		return ""
	}
	return strings.Join(records, "\n") + "\n"
}

// queueDirectCopies copies entries straight between the two servers, so no
// file bytes travel over this computer. It reports whether the batch was
// queued; a false means a step this computer cannot arrange for is missing
// (no agent-capable connection, no trusted key, a local or non-SSH view) and
// the caller should use the streamed copy instead.
func (state *State) queueDirectCopies(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry) bool {
	if dest == nil || dest.worker == nil || dest.busy || source.open == nil || source.view == nil ||
		sourceDir == "" || targetDir == "" || len(entries) == 0 {
		return false
	}
	runner, _, ok := state.directCopier(source.view)
	if !ok {
		return false
	}
	target, host, port, ok := state.directTarget(dest)
	if !ok {
		return false
	}
	records := state.directKnownHosts(host, port)
	if records == "" {
		return false
	}
	sources := make([]string, 0, len(entries))
	recursive := false
	for _, entry := range entries {
		if entry.LinkBroken || !safeSFTPName(entry.Name) {
			return false // let the streamed path report the broken item itself
		}
		sources = append(sources, path.Join(sourceDir, entry.Name))
		recursive = recursive || entry.IsDir()
	}
	sourceRoot := sources[0]
	if len(sources) != 1 {
		sourceRoot = sourceDir
	}
	plan := directCopyPlan{runner: runner, sources: sources, target: target, port: port, records: records}
	id, ok := dest.worker.QueueDirectCopy(sftpclient.DirectCopyRequest{
		SourceRoot: sourceRoot, Sources: sources, Destination: targetDir, Recursive: recursive,
		Job: sftpclient.DirectJob{Run: func(ctx context.Context, report func(sftpclient.DirectProgress)) error {
			return plan.run(ctx, targetDir, report)
		}},
	})
	if !ok {
		return false
	}
	if dest.remoteCopies == nil {
		dest.remoteCopies = make(map[uint64]remoteCopyOrigin)
	}
	dest.remoteCopies[id] = remoteCopyOrigin{server: source.server, address: source.address, source: source.view}
	source.view.outgoingCopies = append(source.view.outgoingCopies, remoteCopyLink{state: state, dest: dest, id: id})
	if state.directCopies == nil {
		state.directCopies = make(map[directCopyKey]func())
	}
	state.directCopies[directCopyKey{dest, id}] = func() {
		state.queueStreamedCopies(dest, source, sourceDir, targetDir, entries)
	}
	dest.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, targetDir)
	dest.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(dest)
	return true
}

// settleDirectCopy ends one server-run copy's bookkeeping. A copy that failed
// before moving a byte left nothing behind on the destination, so it is queued
// again through the streamed route and the panel says why; any other ending
// just releases the fallback.
func (state *State) settleDirectCopy(view *sftpView, snapshot sftpclient.TransferSnapshot) {
	if snapshot.Operation != sftpclient.OperationDirectCopy {
		return
	}
	key := directCopyKey{view, snapshot.ID}
	fallback, ok := state.directCopies[key]
	if !ok {
		return
	}
	delete(state.directCopies, key)
	if snapshot.State == sftpclient.TransferFailed && snapshot.BytesDone == 0 && snapshot.FilesDone == 0 {
		fallback()
		view.status = state.messages.SFTPDirectFallback
	}
}

// directCopyPlan is everything one queued server-run copy needs.
type directCopyPlan struct {
	runner  directCopyRunner
	sources []string
	target  string
	port    int
	records string
}

// run performs the copy on the source server and reports progress as rsync
// delivers it.
func (plan directCopyPlan) run(ctx context.Context, targetDir string, report func(sftpclient.DirectProgress)) error {
	if !path.IsAbs(targetDir) {
		// The existence checks below rely on every destination path starting
		// with '/' so no quoted operand can read as an option.
		return fmt.Errorf("%w: the destination path is not absolute", sftpclient.ErrDirectUnsupported)
	}
	// The servers run the copy with bash: rsync's status has to survive the
	// pipe that turns its carriage-return progress into whole lines.
	probe, err := plan.runner.ExecAgentForwarded(ctx,
		`command -v bash >/dev/null && command -v rsync >/dev/null && command -v tr >/dev/null && echo motty-direct-ok`, 64)
	if err != nil {
		return err
	}
	if probe.ExitCode != 0 || !strings.Contains(string(probe.Stdout), "motty-direct-ok") {
		return fmt.Errorf("%w: bash and rsync are needed on the source server", sftpclient.ErrDirectUnsupported)
	}
	written, err := plan.runner.RunCommandInput(ctx,
		`umask 077; file=$(mktemp "${TMPDIR:-/tmp}/.motty-known_hosts.XXXXXX") && cat >"$file" && printf '%s\n' "$file"`,
		[]byte(plan.records), 512)
	if err != nil {
		return err
	}
	knownHosts := strings.TrimSpace(string(written))
	if knownHosts == "" || strings.ContainsRune(knownHosts, '\n') {
		return errors.New("ssh: the source server could not store the destination host keys")
	}
	// The relayed copy refuses an existing destination (ExistingFail); a
	// server-run copy must say the same thing rather than skip it quietly. One
	// ssh round checks every top-level name first, so a clash ends the attempt
	// before a byte moves and the automatic fallback reports it per file; a
	// folder that exists on the target merges under the relayed route, so the
	// direct route simply declines the batch when any top-level name is taken.
	// rsync still runs with --ignore-existing: a file created on the
	// destination between the check and the transfer is left alone instead of
	// silently overwritten.
	targets := make([]string, 0, len(plan.sources))
	for _, source := range plan.sources {
		targets = append(targets, path.Join(targetDir, path.Base(source)))
	}
	conflictProbe := "ssh -p " + strconv.Itoa(plan.port) +
		` -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$motty_known_hosts"` +
		" -- " + shellQuote(plan.target) + " " + shellQuote(directExistChecks(targets))
	var command strings.Builder
	command.WriteString(`rsync -a --ignore-existing --info=progress2 --timeout=300`)
	fmt.Fprintf(&command, ` -e "ssh -p %d -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$motty_known_hosts" --`, plan.port)
	for _, source := range plan.sources {
		command.WriteString(" ")
		command.WriteString(shellQuote(source))
	}
	command.WriteString(" ")
	command.WriteString(shellQuote(plan.target + ":" + shellQuote(targetDir)))
	script := `set -u
motty_known_hosts=` + shellQuote(knownHosts) + `
trap 'rm -f "$motty_known_hosts"' EXIT
export LC_ALL=C
` + conflictProbe + ` || { rc=$?; if [ "$rc" -eq 1 ]; then echo motty-direct-exists; fi; exit "$rc"; }
` + command.String() + ` 2>&1 | tr '\r' '\n'
exit ${PIPESTATUS[0]}`
	conflict := false
	if err := plan.runner.StreamCommandAgentForwarded(ctx, "bash "+shellQuote(script), 4096, func(line []byte) bool {
		if strings.Contains(string(line), "motty-direct-exists") {
			conflict = true
		}
		if progress, ok := parseRsyncProgress(string(line)); ok {
			report(progress)
		}
		return ctx.Err() == nil
	}); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if conflict {
			return fmt.Errorf("direct copy: %w: the destination already holds one of these names", sftpclient.ErrDestinationExists)
		}
		return err
	}
	return nil
}

// directExistChecks is the command a destination shell runs to refuse taken
// names: it succeeds only when none of the paths exists. The check uses the
// plain POSIX form because bash and dash implement 'test' as a builtin that
// rejects or misreads the GNU-style 'test -e -- path', which would fail the
// pre-check and fall the copy back to the relay. The paths themselves keep the
// form safe: they are under an absolute directory, so no quoted operand can
// begin with a dash and read as an option.
func directExistChecks(paths []string) string {
	checks := make([]string, 0, len(paths))
	for _, p := range paths {
		checks = append(checks, "test ! -e "+shellQuote(p))
	}
	return strings.Join(checks, " && ")
}

// parseRsyncProgress reads one rsync --info=progress2 line: the cumulative
// byte count, the percentage, and the (xfr#n, to-chk=remaining/total) counters.
func parseRsyncProgress(line string) (sftpclient.DirectProgress, bool) {
	if !strings.Contains(line, "%") || !strings.Contains(line, "xfr#") {
		return sftpclient.DirectProgress{}, false
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return sftpclient.DirectProgress{}, false
	}
	progress := sftpclient.DirectProgress{}
	bytes, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return progress, false
	}
	progress.BytesDone = bytes
	percent, err := strconv.ParseFloat(strings.TrimSuffix(fields[1], "%"), 64)
	if err != nil {
		return progress, false
	}
	switch {
	case percent >= 100:
		progress.BytesTotal = bytes
	case percent > 0:
		progress.BytesTotal = int64(float64(bytes) * 100 / percent)
	}
	for _, field := range fields {
		switch {
		case strings.HasPrefix(field, "(xfr#"):
			count := strings.TrimSuffix(strings.TrimPrefix(field, "(xfr#"), ",")
			if n, err := strconv.Atoi(count); err == nil {
				progress.FilesDone = n
			}
		case strings.Contains(field, "to-chk="):
			total := field[strings.Index(field, "to-chk=")+len("to-chk="):]
			total = strings.Trim(total, ",)")
			if slash := strings.IndexByte(total, '/'); slash >= 0 {
				if n, err := strconv.Atoi(total[slash+1:]); err == nil {
					progress.FilesTotal = n
				}
			}
		}
	}
	return progress, true
}
