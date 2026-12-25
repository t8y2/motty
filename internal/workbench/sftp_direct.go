package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path"
	"strconv"
	"strings"
	"time"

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
	if view == nil || view.container || view.transport == nil || view.local {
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
	if view == nil || view.container {
		return "", "", 0, false
	}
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

// queueDirectCopies copies entries straight between the two servers (or
// locally on the same server via cp), so no file bytes travel over this
// computer. It reports whether the batch was queued; a false means a step this
// computer cannot arrange for is missing (no agent-capable connection, no
// trusted key, a local or non-SSH view) and the caller should use the streamed
// copy instead.
func (state *State) queueDirectCopies(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry) bool {
	if dest == nil || dest.container || dest.worker == nil || dest.busy || source.open == nil ||
		sourceDir == "" || targetDir == "" || len(entries) == 0 {
		return false
	}
	if source.view != nil && source.view.container {
		return false
	}
	if sameRemoteCopyServer(state, source, dest) {
		return state.queueSameServerCopies(dest, source, sourceDir, targetDir, entries)
	}
	if source.view == nil {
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
	var knownBytes int64
	for _, entry := range entries {
		if entry.LinkBroken || !safeSFTPName(entry.Name) {
			return false // let the streamed path report the broken item itself
		}
		if entry.IsLink() && state.sftpSymlinkMode != sftpclient.SymlinkPreserve {
			return false // direct copy always preserves symlinks; relay honors Follow/Skip
		}
		sources = append(sources, path.Join(sourceDir, entry.Name))
		if entry.IsDir() {
			recursive = true
		} else if entry.Size > 0 {
			knownBytes += entry.Size
		}
	}
	sourceRoot := sources[0]
	if len(sources) != 1 {
		sourceRoot = sourceDir
	}
	plan := directCopyPlan{
		runner:      runner,
		sourceDir:   sourceDir,
		sources:     sources,
		recursive:   recursive,
		knownBytes:  knownBytes,
		target:      target,
		port:        port,
		records:     records,
		symlinkMode: state.sftpSymlinkMode,
	}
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
		state.directCopies = make(map[directCopyKey]func() bool)
	}
	state.directCopies[directCopyKey{dest, id}] = func() bool {
		queued, _ := state.queueStreamedCopies(dest, source, sourceDir, targetDir, entries)
		return queued > 0
	}
	dest.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, targetDir)
	dest.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(dest)
	return true
}

func sameRemoteCopyServer(state *State, source remoteCopySource, dest *sftpView) bool {
	if dest == nil || dest.container || dest.local || source.view == nil || source.view.container || source.view.local {
		return false
	}
	destSession, destLive := state.sftpSession(dest)
	if !destLive || destSession == nil || destSession.host.Protocol != protocolSSH || destSession.host.System == sshconn.SystemWindows {
		return false
	}
	if source.view == dest {
		return true
	}
	srcSession, srcLive := state.sftpSession(source.view)
	if !srcLive || srcSession == nil || srcSession.host.Protocol != protocolSSH {
		return false
	}
	// Copying on the destination's shell can only stand in for a copy between
	// two views when they are the same live SSH connection, or when both were
	// dialed to the exact same endpoint over the same route. A host can be
	// edited and reconnected while another tab keeps the old connection, and
	// two hosts in the catalog can share an address or be reached through
	// different proxies or jump chains.
	srcConn, destConn := source.view.fileConnection(srcSession), dest.fileConnection(destSession)
	if srcConn != nil && destConn == srcConn {
		return true
	}
	return srcSession.Address != "" && srcSession.Address == destSession.Address &&
		srcSession.jumpPath == destSession.jumpPath && srcSession.proxyRoute == destSession.proxyRoute
}

// queueSameServerCopies runs a native POSIX cp directly on the remote server
// when copying between two directories on the same SSH host, avoiding SFTP
// download-and-reupload relay and avoiding ssh-agent self-dialing.
func (state *State) queueSameServerCopies(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry) bool {
	if !path.IsAbs(sourceDir) || !path.IsAbs(targetDir) || dest == nil || dest.container || dest.local || source.view == nil || source.view.container || source.view.local {
		return false
	}
	// A sudo file session runs its commands through the sudo wrapper, and a
	// host that refuses command probes cannot execute this script. Both fail
	// before touching the destination, so use the streamed route from the
	// start instead of leaving a failed direct card that falls back later.
	if source.view.sudo || dest.sudo {
		return false
	}
	destSession, ok := state.sftpSession(dest)
	if !ok || destSession == nil || destSession.host.Protocol != protocolSSH || destSession.host.System == sshconn.SystemWindows {
		return false
	}
	srcSession, srcOK := state.sftpSession(source.view)
	if !srcOK || srcSession == nil || srcSession.host.Protocol != protocolSSH || srcSession.host.System == sshconn.SystemWindows {
		return false
	}
	if srcSession.host.probesDisabled() || destSession.host.probesDisabled() {
		return false
	}
	conn := dest.fileConnection(destSession)
	if conn == nil {
		return false
	}
	cleanTarget := path.Clean(targetDir)
	sources := make([]string, 0, len(entries))
	recursive := false
	var knownBytes int64
	for _, entry := range entries {
		if entry.LinkBroken || !safeSFTPName(entry.Name) {
			return false // let the streamed path report the broken item itself
		}
		if entry.IsLink() && state.sftpSymlinkMode != sftpclient.SymlinkPreserve {
			return false // direct copy always preserves symlinks; relay honors Follow/Skip
		}
		srcPath := path.Join(sourceDir, entry.Name)
		cleanSrc := path.Clean(srcPath)
		if entry.IsDir() && (cleanTarget == cleanSrc || strings.HasPrefix(cleanTarget, cleanSrc+"/")) {
			return false
		}
		sources = append(sources, srcPath)
		if entry.IsDir() {
			recursive = true
		} else if entry.Size > 0 {
			knownBytes += entry.Size
		}
	}
	sourceRoot := sources[0]
	if len(sources) != 1 {
		sourceRoot = sourceDir
	}
	plan := sameServerCopyPlan{
		exec:        conn.Exec,
		sources:     sources,
		recursive:   recursive,
		knownBytes:  knownBytes,
		symlinkMode: state.sftpSymlinkMode,
	}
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
	if source.view != nil {
		source.view.outgoingCopies = append(source.view.outgoingCopies, remoteCopyLink{state: state, dest: dest, id: id})
	}
	if state.directCopies == nil {
		state.directCopies = make(map[directCopyKey]func() bool)
	}
	state.directCopies[directCopyKey{dest, id}] = func() bool {
		queued, _ := state.queueStreamedCopies(dest, source, sourceDir, targetDir, entries)
		return queued > 0
	}
	dest.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, targetDir)
	dest.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(dest)
	return true
}

type sameServerCopyPlan struct {
	exec        func(context.Context, string, int) (sshconn.ExecResult, error)
	sources     []string
	recursive   bool
	knownBytes  int64
	symlinkMode sftpclient.SymlinkMode
}

func (plan sameServerCopyPlan) run(ctx context.Context, targetDir string, report func(sftpclient.DirectProgress)) error {
	if !path.IsAbs(targetDir) {
		return fmt.Errorf("%w: the destination path is not absolute", sftpclient.ErrDirectUnsupported)
	}
	script := buildSameServerCopyScriptWithMode(targetDir, plan.sources, plan.symlinkMode)
	result, err := plan.exec(ctx, "sh -c "+shellQuote(script), 4096)
	stdout := string(result.Stdout)
	started := strings.Contains(stdout, "motty-direct-tar-started")
	reportStarted := func() {
		// Publishing has begun; a later failure may have created entries in the
		// destination, so the caller must not fall back to a second copy that
		// could overwrite them.
		report(sftpclient.DirectProgress{FilesDone: 1, FilesTotal: len(plan.sources)})
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		// A refused exec or interactive-only host never runs the script. Any
		// other transport error may have happened after publishing started, so
		// keep the destination as it is and report the failure instead of
		// relaying a second copy over it.
		if !errors.Is(err, sshconn.ErrCommandRefused) && !errors.Is(err, sshconn.ErrInteractiveOnly) {
			reportStarted()
		}
		return err
	}
	if strings.Contains(stdout, "motty-direct-exists") {
		if started {
			reportStarted()
		}
		return fmt.Errorf("direct copy: %w: the destination already holds one of these names", sftpclient.ErrDestinationExists)
	}
	if result.ExitCode != 0 {
		if started {
			reportStarted()
		}
		detail := strings.TrimSpace(string(result.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail != "" {
			return fmt.Errorf("direct copy: %s (exit %d)", detail, result.ExitCode)
		}
		return fmt.Errorf("direct copy: command exited with status %d", result.ExitCode)
	}
	progress := sftpclient.DirectProgress{
		FilesDone:  len(plan.sources),
		FilesTotal: len(plan.sources),
	}
	if !plan.recursive && plan.knownBytes > 0 {
		progress.BytesDone = plan.knownBytes
		progress.BytesTotal = plan.knownBytes
	}
	report(progress)
	return nil
}

// buildSameServerCopyScript copies every source into a private staging
// directory beside the destination, then hands the staged entries to the same
// atomic publisher used by the direct tar route. Publishing reserves each
// destination name without replacing an entry another process created and
// rolls back only the entries this run created if a later item fails, so a
// concurrent writer's data is never deleted by cleanup.
func buildSameServerCopyScript(targetDir string, sources []string) string {
	return buildSameServerCopyScriptWithMode(targetDir, sources, sftpclient.SymlinkPreserve)
}

func buildSameServerCopyScriptWithMode(targetDir string, sources []string, mode sftpclient.SymlinkMode) string {
	names := make([]string, len(sources))
	for i, src := range sources {
		names[i] = path.Base(src)
	}
	var b strings.Builder
	b.WriteString("set -u\n")
	b.WriteString("export LC_ALL=C\n")
	b.WriteString("cd -- ")
	b.WriteString(shellQuote(targetDir))
	b.WriteString(" || exit 1\n")
	b.WriteString("stage=\n")
	b.WriteString("cleanup_stage() { [ -z \"$stage\" ] || rm -rf -- \"$stage\"; }\n")
	b.WriteString("trap cleanup_stage EXIT\n")
	b.WriteString("trap 'cleanup_stage; exit 143' INT TERM HUP\n")
	b.WriteString("set --")
	for _, src := range sources {
		b.WriteString(" ")
		b.WriteString(shellQuote(src))
	}
	b.WriteString("\n")
	b.WriteString(`for src in "$@"; do if [ ! -e "$src" ] && [ ! -L "$src" ]; then echo motty-direct-missing; exit 1; fi; name=${src##*/}; if [ -e "./$name" ] || [ -L "./$name" ]; then echo motty-direct-exists; exit 1; fi; done` + "\n")
	if mode != sftpclient.SymlinkPreserve {
		// cp -pPR always preserves symbolic links; if the source tree holds any
		// link under Follow or Skip, yield before writing so the streamed copy
		// applies the configured symlink mode identically to SFTP.
		b.WriteString(`if find "$@" -type l 2>/dev/null | head -n 1 | grep -q .; then echo motty-direct-no-tool; exit 1; fi` + "\n")
	}
	b.WriteString("stage=$(mktemp -d ./.motty-direct-stage.XXXXXX) || exit 1\n")
	for i, src := range sources {
		b.WriteString("cp -pPR -- ")
		b.WriteString(shellQuote(src))
		b.WriteString(" \"$stage\"/")
		b.WriteString(shellQuote(names[i]))
		b.WriteString(" || exit 1\n")
	}
	lnChecks := make([]string, 0, len(names))
	for _, name := range names {
		lnChecks = append(lnChecks, "[ -L \"$stage\"/"+shellQuote(name)+" ]")
	}
	b.WriteString("if " + strings.Join(lnChecks, " || ") + "; then _d=$(mktemp -d \"${TMPDIR:-/tmp}/.motty-ln.XXXXXX\" 2>/dev/null) || { echo motty-direct-no-tool; exit 1; }; ln -sT . \"$_d/l\" 2>/dev/null || { rm -rf -- \"$_d\"; echo motty-direct-no-tool; exit 1; }; rm -rf -- \"$_d\"; fi\n")
	b.WriteString("stage_base=${stage##*/}\n")
	b.WriteString("sh -c ")
	b.WriteString(shellQuote(directTarPublishCommand(targetDir, names)))
	b.WriteString(" _ \"$stage_base\"\n")
	b.WriteString("rc=$?\n")
	b.WriteString("exit \"$rc\"\n")
	return b.String()
}

// settleDirectCopy ends one server-run copy's bookkeeping. A copy that failed
// before moving a byte left nothing behind on the destination, so it is queued
// again through the streamed route and the panel says why; the failed attempt
// is not a transfer the user made but an internal fast path the relayed copy
// takes over from, so its card is dropped once the relay is queued. Any other
// ending just releases the fallback.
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
		if fallback() {
			state.dropTransferEntry(view, snapshot.ID)
			view.status = state.messages.SFTPDirectFallback
		}
	}
}

// dropTransferEntry removes a settled transfer's card from the center and
// forgets it in its worker, so an attempt another route superseded leaves no
// failed card behind.
func (state *State) dropTransferEntry(view *sftpView, id uint64) {
	for index := range state.transfers.entries {
		entry := &state.transfers.entries[index]
		if entry.owner == view && entry.snapshot.ID == id {
			state.removeTransfer(index)
			return
		}
	}
}

// directCopyPlan is everything one queued server-run copy needs.
type directCopyPlan struct {
	runner      directCopyRunner
	sourceDir   string
	sources     []string
	recursive   bool
	knownBytes  int64
	target      string
	port        int
	records     string
	symlinkMode sftpclient.SymlinkMode
}

// directSourceCaps records which direct-copy tools are available on the source
// server. ssh is always required; rsync (with tr) is preferred when both
// servers have it, and tar over ssh is used whenever either server lacks rsync.
type directSourceCaps struct {
	ssh   bool
	rsync bool
	tar   bool
}

const directSourceProbeCommand = `sh -c 'command -v ssh >/dev/null 2>&1 || exit 1; echo motty-direct-ssh; if command -v rsync >/dev/null 2>&1 && command -v tr >/dev/null 2>&1; then echo motty-direct-rsync; fi; if command -v tar >/dev/null 2>&1; then echo motty-direct-tar; fi'`

func parseDirectSourceCaps(stdout string) directSourceCaps {
	return directSourceCaps{
		ssh:   strings.Contains(stdout, "motty-direct-ssh"),
		rsync: strings.Contains(stdout, "motty-direct-rsync"),
		tar:   strings.Contains(stdout, "motty-direct-tar"),
	}
}

// run performs the copy on the source server using POSIX sh: rsync when both
// servers provide it (delivering live progress), or tar over ssh when rsync
// or bash is absent.
func (plan directCopyPlan) run(ctx context.Context, targetDir string, report func(sftpclient.DirectProgress)) error {
	if !path.IsAbs(targetDir) {
		// The existence checks below rely on every destination path starting
		// with '/' so no quoted operand can read as an option.
		return fmt.Errorf("%w: the destination path is not absolute", sftpclient.ErrDirectUnsupported)
	}
	probe, err := plan.runner.ExecAgentForwarded(ctx, directSourceProbeCommand, 4096)
	if err != nil {
		return err
	}
	caps := parseDirectSourceCaps(string(probe.Stdout))
	if probe.ExitCode != 0 || !caps.ssh || (!caps.rsync && !caps.tar) {
		return fmt.Errorf("%w: ssh and either rsync or tar are needed on the source server", sftpclient.ErrDirectUnsupported)
	}
	written, err := plan.runner.RunCommandInput(ctx,
		`sh -c 'umask 077; file=$(mktemp "${TMPDIR:-/tmp}/.motty-known_hosts.XXXXXX") && cat >"$file" && printf "%s\n" "$file"'`,
		[]byte(plan.records), 512)
	if err != nil {
		return err
	}
	knownHosts := strings.TrimSpace(string(written))
	if knownHosts == "" || strings.ContainsRune(knownHosts, '\n') {
		return errors.New("ssh: the source server could not store the destination host keys")
	}
	scriptCompleted := false
	defer func() {
		if scriptCompleted {
			return
		}
		// Clean up the temporary known_hosts (and any status file) if ctx was
		// canceled or the transfer script failed before its EXIT trap ran.
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cleanupCmd := "sh -c " + shellQuote("rm -f -- "+shellQuote(knownHosts)+" "+shellQuote(knownHosts+".rc")+" "+shellQuote(knownHosts+".stage"))
		_, _ = plan.runner.RunCommandInput(cleanupCtx, cleanupCmd, nil, 64)
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	script := plan.buildScript(targetDir, knownHosts, caps)
	conflict := false
	noTool := false
	sawProgress := false
	if err := plan.runner.StreamCommandAgentForwarded(ctx, "sh -c "+shellQuote(script), 4096, func(line []byte) bool {
		text := string(line)
		if strings.Contains(text, "motty-direct-exists") {
			conflict = true
		}
		if strings.Contains(text, "motty-direct-no-tool") {
			noTool = true
		}
		if strings.Contains(text, "motty-direct-tar-started") {
			// Once the destination begins moving staged entries into targetDir,
			// mark non-zero progress so settleDirectCopy never falls back to a
			// relayed copy on error.
			report(sftpclient.DirectProgress{
				FilesDone:  1,
				FilesTotal: len(plan.sources),
			})
		}
		if progress, ok := parseRsyncProgress(text); ok {
			sawProgress = true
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
		if noTool {
			return fmt.Errorf("%w: rsync or tar is needed on both servers", sftpclient.ErrDirectUnsupported)
		}
		return err
	}
	scriptCompleted = true
	if !sawProgress {
		progress := sftpclient.DirectProgress{
			FilesDone:  len(plan.sources),
			FilesTotal: len(plan.sources),
		}
		if !plan.recursive && plan.knownBytes > 0 {
			progress.BytesDone = plan.knownBytes
			progress.BytesTotal = plan.knownBytes
		}
		report(progress)
	}
	return nil
}

// buildScript constructs the POSIX sh script executed on the source server.
// One ssh round-trip verifies that no top-level target already exists and
// checks whether the destination has rsync and/or tar. When both sides have
// rsync it streams progress through tr without requiring bash's PIPESTATUS;
// otherwise it streams tar over ssh so minimal servers without bash or rsync
// still copy directly at wire speed.
func (plan directCopyPlan) buildScript(targetDir, knownHosts string, caps directSourceCaps) string {
	targets := make([]string, 0, len(plan.sources))
	for _, source := range plan.sources {
		targets = append(targets, path.Join(targetDir, path.Base(source)))
	}
	sshBase := "ssh -p " + strconv.Itoa(plan.port) +
		` -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$motty_known_hosts" -- ` +
		shellQuote(plan.target)
	precheckRemote := "sh -c " + shellQuote(directDestPrecheck(targets, caps.rsync, caps.tar))
	conflictProbe := sshBase + " " + shellQuote(precheckRemote)

	var script strings.Builder
	script.WriteString("set -u\n")
	script.WriteString("motty_known_hosts=" + shellQuote(knownHosts) + "\n")
	script.WriteString("motty_status=\"${motty_known_hosts}.rc\"\n")
	script.WriteString("motty_stage_file=\"${motty_known_hosts}.stage\"\n")
	script.WriteString("trap 'rm -f \"$motty_known_hosts\" \"$motty_status\" \"$motty_stage_file\"' EXIT\n")
	script.WriteString("trap 'rm -f \"$motty_known_hosts\" \"$motty_status\" \"$motty_stage_file\"; exit 143' INT TERM HUP\n")
	script.WriteString("export LC_ALL=C\n")
	script.WriteString("motty_dest_caps=$(" + conflictProbe + `) || { rc=$?; if [ "$rc" -eq 1 ]; then echo motty-direct-exists; fi; exit "$rc"; }` + "\n")
	if plan.symlinkMode != sftpclient.SymlinkPreserve && len(plan.sources) > 0 {
		// rsync -a and tar -cf - always preserve symbolic links; yield before
		// transferring if any link is present so the streamed copy applies Follow/Skip.
		var findCmd strings.Builder
		findCmd.WriteString("if find")
		for _, source := range plan.sources {
			findCmd.WriteString(" ")
			findCmd.WriteString(shellQuote(source))
		}
		findCmd.WriteString(" -type l 2>/dev/null | head -n 1 | grep -q .; then echo motty-direct-no-tool; exit 1; fi\n")
		script.WriteString(findCmd.String())
	}

	if caps.rsync {
		var rsyncCmd strings.Builder
		// -s (--protect-args) keeps remote paths verbatim on both rsync 3.1.x
		// and rsync 3.2.4+ without double-quoting the destination path.
		rsyncCmd.WriteString(`rsync -s -a --ignore-existing --info=progress2 --timeout=300`)
		fmt.Fprintf(&rsyncCmd, ` -e "ssh -p %d -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$motty_known_hosts" --`, plan.port)
		for _, source := range plan.sources {
			rsyncCmd.WriteString(" ")
			rsyncCmd.WriteString(shellQuote(source))
		}
		rsyncCmd.WriteString(" ")
		rsyncCmd.WriteString(shellQuote(plan.target + ":" + targetDir))

		script.WriteString("case \"$motty_dest_caps\" in\n")
		script.WriteString("  *motty-dest-rsync*)\n")
		script.WriteString("    { " + rsyncCmd.String() + ` 2>&1; printf '%s\n' "$?" >"$motty_status"; } | tr '\r' '\n'` + "\n")
		script.WriteString("    rc=$(cat \"$motty_status\" 2>/dev/null)\n")
		script.WriteString("    exit \"${rc:-1}\"\n")
		script.WriteString("    ;;\n")
		script.WriteString("esac\n")
	}

	if caps.tar {
		sourceDir := plan.sourceDir
		if sourceDir == "" && len(plan.sources) > 0 {
			sourceDir = path.Dir(plan.sources[0])
		}
		var tarCmd strings.Builder
		tarCmd.WriteString("(cd ")
		tarCmd.WriteString(shellQuote(sourceDir))
		tarCmd.WriteString(" && tar -cf -")
		names := make([]string, 0, len(plan.sources))
		for _, source := range plan.sources {
			name := path.Base(source)
			names = append(names, name)
			tarCmd.WriteString(" ")
			// Prefixing ./ prevents names starting with '-' from being parsed
			// as options on GNU, BSD, and BusyBox tar alike.
			tarCmd.WriteString(shellQuote("./" + name))
		}
		tarCmd.WriteString(")")
		// Phase 1 extracts into a staging directory inside targetDir without
		// publishing anything until both source tar and destination tar exit 0.
		// The source picks the stage name itself, so it can always remove the
		// stage even when the destination's answer is missing or malformed.
		// Phase 2 then publishes entry by entry without ever replacing an
		// existing entry and rolls back only what it created.
		stageRemote := "sh -c " + shellQuote(directTarStageCommand(targetDir))
		cleanupStageRemote := "sh -c " + shellQuote("cd "+shellQuote(targetDir)+` && rm -rf "./$1"`)
		publishRemote := "sh -c " + shellQuote(directTarPublishCommand(targetDir, names))

		script.WriteString("case \"$motty_dest_caps\" in\n")
		script.WriteString("  *motty-dest-tar*)\n")
		script.WriteString("    motty_tok=$(mktemp -u) || exit 1\n")
		script.WriteString("    motty_tok=${motty_tok##*/}\n")
		script.WriteString("    case \"$motty_tok\" in ''|*[!A-Za-z0-9._-]*) exit 1 ;; esac\n")
		script.WriteString("    motty_stage=\".motty-direct-stage.$motty_tok\"\n")
		script.WriteString("    { " + tarCmd.String() + `; printf '%s\n' "$?" >"$motty_status"; } | ` + sshBase + " " + shellQuote(stageRemote+" _ ") + "\"$motty_stage\" >\"$motty_stage_file\"\n")
		script.WriteString("    motty_ssh_rc=$?\n")
		script.WriteString("    motty_src_rc=$(cat \"$motty_status\" 2>/dev/null)\n")
		script.WriteString("    motty_stage_ok=0\n")
		script.WriteString("    case \"$(cat \"$motty_stage_file\" 2>/dev/null)\" in *motty-direct-stage-ok*) motty_stage_ok=1 ;; esac\n")
		script.WriteString("    if [ \"${motty_src_rc:-1}\" -ne 0 ] || [ \"$motty_ssh_rc\" -ne 0 ] || [ \"$motty_stage_ok\" -ne 1 ]; then\n")
		script.WriteString("      " + sshBase + " " + shellQuote(cleanupStageRemote+" _ ") + "\"$motty_stage\" >/dev/null 2>&1 || true\n")
		script.WriteString("      if [ \"${motty_src_rc:-1}\" -ne 0 ]; then exit \"${motty_src_rc:-1}\"; fi\n")
		script.WriteString("      if [ \"$motty_ssh_rc\" -ne 0 ]; then exit \"$motty_ssh_rc\"; fi\n")
		script.WriteString("      echo motty-direct-bad-stage\n")
		script.WriteString("      exit 1\n")
		script.WriteString("    fi\n")
		script.WriteString("    " + sshBase + " " + shellQuote(publishRemote+" _ ") + "\"$motty_stage\"\n")
		script.WriteString("    exit $?\n")
		script.WriteString("    ;;\n")
		script.WriteString("esac\n")
	}

	script.WriteString("echo motty-direct-no-tool\n")
	script.WriteString("exit 1\n")
	return script.String()
}

// directTarStageCommand builds the Phase 1 destination POSIX sh script. $1 is
// the stage name chosen by the source. The script creates that private (0700)
// directory, extracts the tar stream into it keeping the archive's modes, and
// prints motty-direct-stage-ok only if tar exited 0. On any error or signal it
// removes the stage again.
func directTarStageCommand(targetDir string) string {
	return "cd " + shellQuote(targetDir) + ` || exit 1; ` +
		`stage="./$1"; ` +
		`mkdir -m 700 "$stage" || exit 1; ` +
		`committed=0; ` +
		`cleanup() { [ "$committed" -eq 1 ] || rm -rf "$stage"; }; ` +
		`trap 'cleanup' EXIT; ` +
		`trap 'cleanup; exit 143' INT TERM HUP; ` +
		`(cd "$stage" && tar -xpf -) || exit $?; ` +
		`committed=1; ` +
		`echo motty-direct-stage-ok`
}

// directTarPublishCommand builds the Phase 2 destination POSIX sh script, run
// only after both the source and the destination tar exited 0. $1 is the stage
// name. Every top-level name is first reserved atomically, so an entry that
// already exists (file, directory, or dangling symlink) is never touched:
// regular files by an exclusive create (set -C) followed by cp -p, symlinks by
// an atomic no-replace ln -sT, and directories by mkdir -m 700 (keeping a new
// directory private while it is filled) followed by cp -pPR to restore source
// modes. Rollback removes just what this run created: reserved files and
// symlinks, and for directories the staged children and then rmdir, so
// anything another writer put there stays.
func directTarPublishCommand(targetDir string, names []string) string {
	var b strings.Builder
	b.WriteString(`stage="./$1"; `)
	b.WriteString("cd ")
	b.WriteString(shellQuote(targetDir))
	b.WriteString(" || exit 1; ")
	b.WriteString(`committed=0; count=0; `)
	b.WriteString("set --")
	for _, name := range names {
		b.WriteString(" ")
		b.WriteString(shellQuote(name))
	}
	b.WriteString("; ")
	// Remove, below dest dir $2, only the entries that exist under stage dir $1.
	// Using a subshell body isolates item across recursive calls in strict POSIX sh.
	b.WriteString(`rollback_tree() ( for item in "$1"/.[!.]* "$1"/..?* "$1"/*; do `)
	b.WriteString(`[ -e "$item" ] || [ -L "$item" ] || continue; `)
	b.WriteString(`if [ -d "$item" ] && [ ! -L "$item" ]; then rollback_tree "$item" "$2/${item##*/}"; rmdir "$2/${item##*/}" 2>/dev/null; `)
	b.WriteString(`else rm -f "$2/${item##*/}"; fi; done ); `)
	b.WriteString(`cleanup() { `)
	b.WriteString(`if [ "$committed" -eq 0 ]; then `)
	b.WriteString(`i=0; for name in "$@"; do [ "$i" -lt "$count" ] || break; `)
	b.WriteString(`if [ -d "$stage/$name" ] && [ ! -L "$stage/$name" ]; then rollback_tree "$stage/$name" "./$name"; rmdir "./$name" 2>/dev/null; else rm -f "./$name"; fi; `)
	b.WriteString(`i=$((i + 1)); done; `)
	b.WriteString(`fi; `)
	b.WriteString(`rm -rf "$stage"; `)
	b.WriteString(`}; `)
	b.WriteString(`trap 'cleanup "$@"' EXIT; `)
	b.WriteString(`trap 'cleanup "$@"; exit 143' INT TERM HUP; `)
	b.WriteString(`for name in "$@"; do if [ -e "./$name" ] || [ -L "./$name" ]; then echo motty-direct-exists; exit 1; fi; done; `)
	b.WriteString(`echo motty-direct-tar-started; `)
	b.WriteString(`for name in "$@"; do `)
	b.WriteString(`src="$stage/$name"; `)
	b.WriteString(`if [ -d "$src" ] && [ ! -L "$src" ]; then `)
	b.WriteString(`mkdir -m 700 "./$name" 2>/dev/null || { if [ -e "./$name" ] || [ -L "./$name" ]; then echo motty-direct-exists; fi; exit 1; }; `)
	b.WriteString(`count=$((count + 1)); `)
	b.WriteString(`cp -pPR "$src/." "./$name/" || exit 1; `)
	b.WriteString(`elif [ -L "$src" ]; then `)
	b.WriteString(`link=$(readlink -- "$src") || exit 1; `)
	b.WriteString(`ln -sT -- "$link" "./$name" 2>/dev/null || { if [ -e "./$name" ] || [ -L "./$name" ]; then echo motty-direct-exists; fi; exit 1; }; `)
	b.WriteString(`count=$((count + 1)); `)
	b.WriteString(`else `)
	b.WriteString(`( umask 077; set -C; : > "./$name" ) 2>/dev/null || { if [ -e "./$name" ] || [ -L "./$name" ]; then echo motty-direct-exists; fi; exit 1; }; `)
	b.WriteString(`count=$((count + 1)); `)
	b.WriteString(`cp -p -- "$src" "./$name" || exit 1; `)
	b.WriteString(`fi; `)
	b.WriteString(`done; `)
	b.WriteString(`committed=1`)
	return b.String()
}

// directDestPrecheck builds the destination command that refuses any existing
// top-level target (exiting 1) and otherwise prints the transfer tools
// available on the destination server.
func directDestPrecheck(paths []string, checkRsync, checkTar bool) string {
	checks := directExistChecks(paths)
	var probes []string
	if checkRsync {
		probes = append(probes, "command -v rsync >/dev/null 2>&1 && echo motty-dest-rsync")
	}
	if checkTar {
		// Verify that the destination ln supports -T (GNU and BusyBox); BSD/macOS
		// ln rejects -T, so probing here lets direct copy fall back to relay
		// before any bytes move.
		probes = append(probes, `if command -v tar >/dev/null 2>&1; then _d=$(mktemp -d "${TMPDIR:-/tmp}/.motty-ln.XXXXXX" 2>/dev/null) && { ln -sT . "$_d/l" 2>/dev/null && echo motty-dest-tar; rm -rf "$_d"; }; fi`)
	}
	if len(probes) == 0 {
		return checks
	}
	return checks + " && { " + strings.Join(probes, "; ") + "; :; }"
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
		q := shellQuote(p)
		checks = append(checks, "test ! -e "+q+" && test ! -L "+q)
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
	bytes, err := strconv.ParseInt(strings.ReplaceAll(fields[0], ",", ""), 10, 64)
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
