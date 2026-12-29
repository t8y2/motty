// Package sshfiles opens the file backends (SFTP and SCP) for one authenticated
// SSH connection. It is shared by the desktop workbench and the relay's
// server-side session service so both pick the same transport and apply the same
// endpoint checks.
package sshfiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// OpenSFTP opens the SFTP backend for conn.
func OpenSFTP(conn *sshconn.Conn) (sftpclient.Remote, error) {
	return OpenSFTPContext(context.Background(), conn)
}

// OpenSFTPContext is OpenSFTP for a caller that may stop waiting: canceling ctx
// ends the open and leaves the connection and everything else on it alone.
func OpenSFTPContext(ctx context.Context, conn *sshconn.Conn) (sftpclient.Remote, error) {
	if conn.InteractiveSFTP() {
		// A fresh connection can land on the gateway rather than the selected
		// asset. Stay on the shell transport, without reading host identity
		// or account files. Bind edits to this subsystem only: after a reopen
		// we cannot prove that the asset is still the same.
		ctx = freshCtx(ctx)
		gen := conn.ShellInputGen()
		client, err := conn.SessionClient(ctx)
		if err != nil {
			return nil, err
		}
		remote, err := sftpclient.OpenWithin(ctx, client)
		if err != nil {
			return nil, err
		}
		live := sftpclient.WithLiveness(remote, func() bool { return conn.FileClientAlive(client) })
		// An unknown identity uses the worker's existing subsystem epoch guard.
		endpoint := conn.NewFileSubsystem(client, gen, false, true, "")
		return sftpclient.WithEndpoint(sftpclient.WithNumericOwners(live), endpoint), nil
	}
	return openFileRemote(conn, ctx, true, sftpclient.OpenWithin)
}

// OpenSudoSFTP opens SFTP through a command run under sudo.
func OpenSudoSFTP(conn *sshconn.Conn, password string) (sftpclient.Remote, error) {
	return OpenSudoSFTPContext(context.Background(), conn, password)
}

// OpenSudoSFTPContext is OpenSudoSFTP for a caller that may stop waiting.
func OpenSudoSFTPContext(ctx context.Context, conn *sshconn.Conn, password string) (sftpclient.Remote, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return openFileRemote(conn, ctx, false, func(ctx context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		return sftpclient.OpenSudo(ctx, client, password)
	})
}

// OpenSCP opens the SCP backend for a server that has no SFTP subsystem.
func OpenSCP(conn *sshconn.Conn) (sftpclient.Remote, error) {
	// SCP runs commands rather than a subsystem, and its opener has no context to
	// honor; the endpoint comparison below still ends on its own deadline.
	return openFileRemote(conn, context.Background(), false, func(_ context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		return sftpclient.OpenSCP(client)
	})
}

// fileOpener opens a file backend on an SSH connection. ctx bounds the open
// where the backend can honor it.
type fileOpener func(context.Context, *ssh.Client) (sftpclient.Remote, error)

// fileEndpointProbeTimeout bounds how long the file panel waits for one
// unanswered request while opening or verifying a file endpoint. It measures
// silence rather than elapsed time: every answered request gives the next one a
// fresh bound, so a high-latency link that keeps answering is not cut off by
// the sum of its round trips, while a gateway that accepts a session and then
// never answers it must not hold the panel at "Loading remote files" (issue
// #3092).
const fileEndpointProbeTimeout = 3 * time.Second

// openFileRemote opens a file backend over FileClient, retrying once on the
// primary connection when the auxiliary transport's subsystem request is
// refused or noisy. When FileClient hands back a dedicated transport, it also
// confirms that transport reaches the same endpoint as the interactive shell
// before using it: a bastion or access gateway that binds each SSH connection to
// the asset chosen on it serves its own file system on a fresh connection, so
// the shell would sit on the selected asset while the file panel listed the
// gateway's own directories (issues #2759, #2840, #2857). The check opens the
// same backend on the primary connection and compares OS host identity when
// available, falling back to working directory and directory listing when host
// identity files are unavailable (for example on BSD, macOS, or containers
// without /proc). When they differ (or when primary only succeeds once the
// dedicated session closes), the primary backend is used directly and dedicated
// fallback is latched on the connection. When the primary connection refuses
// another session channel or carries banner noise, the dedicated transport is
// kept intact.
func openFileRemote(conn *sshconn.Conn, ctx context.Context, useCache bool, open fileOpener) (sftpclient.Remote, error) {
	ctx = freshCtx(ctx)
	client, err := conn.FileClient(ctx)
	if err != nil {
		return nil, err
	}
	primary, perr := conn.SessionClient(ctx)
	inputGen := conn.ShellInputGen()
	writeGen := conn.ShellWriteGen()
	dedicated := perr == nil && primary != client
	var remote sftpclient.Remote
	var cachedHit bool
	if useCache && perr == nil {
		if identity, bootID, usedPrimary, ok := conn.CachedFileEndpoint(primary, client, inputGen, writeGen); ok {
			cachedHit = true
			remote, err = open(ctx, client)
			if err == nil {
				// Recheck transport and both generations after the blocking open
				// completes: a shell selection while open was pending can bind
				// the new subsystem to a different asset.
				freshID, freshBootID, freshUsedPrimary, stillValid := conn.CachedFileEndpoint(primary, client, inputGen, writeGen)
				if !stillValid || freshUsedPrimary != usedPrimary || freshID != identity || freshBootID != bootID {
					// Discard the subsystem opened before the switch and reopen
					// so we never probe or cache a pre-switch channel under the
					// new generations.
					_ = remote.Close()
					remote = nil
					cachedHit = false
					inputGen = conn.ShellInputGen()
					writeGen = conn.ShellWriteGen()
				} else if bootID != "" && confirmRemoteBootIDWithin(ctx, remote, fileEndpointProbeTimeout, bootID) {
					// Confirm the cached identity with one live boot_id read on
					// the newly opened subsystem, and recheck generations so a
					// write during that read still forces a full probe.
					if finalID, finalBootID, finalUsedPrimary, finalValid := conn.CachedFileEndpoint(primary, client, inputGen, writeGen); finalValid && finalUsedPrimary == usedPrimary && finalID == identity && finalBootID == bootID {
						endpoint := conn.NewFileSubsystem(client, inputGen, false, usedPrimary, identity)
						live := sftpclient.WithLiveness(remote, func() bool { return conn.FileClientAlive(client) })
						return sftpclient.WithEndpoint(live, endpoint), nil
					}
					// Continuity changed while reading boot_id: discard and reopen.
					_ = remote.Close()
					remote = nil
					cachedHit = false
					inputGen = conn.ShellInputGen()
					writeGen = conn.ShellWriteGen()
				}
			}
		}
	}
	if !cachedHit {
		remote, err = open(ctx, client)
	}
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		// The caller left. That says nothing about the transport.
		return nil, err
	}
	if err != nil && dedicated && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		// The dedicated transport went unanswered (for example, a bastion such
		// as Warpgate whose banner is SSH-2.0-russh_* waiting for an interactive
		// target choice on the fresh connection). Try primary, where the
		// interactive shell already selected the target. Only when primary
		// answers is the dedicated transport rejected; a stall that both share
		// is a slow or failing link, not proof that the dedicated transport is
		// unusable, so it stays available for a later attempt.
		primaryRemote, ferr := open(ctx, primary)
		if ferr != nil {
			return nil, ferr
		}
		conn.RejectDedicatedFileClient(client)
		res := readRemoteIdentityWithin(ctx, primaryRemote, fileEndpointProbeTimeout)
		if useCache && res.finished {
			conn.CacheFileEndpoint(primary, primary, inputGen, writeGen, true, res.id, res.bootID)
		}
		endpoint := conn.NewFileSubsystem(primary, inputGen, false, true, res.id)
		live := sftpclient.WithLiveness(primaryRemote, func() bool { return conn.FileClientAlive(primary) })
		return sftpclient.WithEndpoint(live, endpoint), nil
	}
	if err != nil && !sftpclient.IsSubsystemRefused(err) && !sftpclient.IsChannelNoise(err) && conn.InvalidateFileClient(client) {
		if fresh, ferr := conn.FileClient(ctx); ferr == nil && fresh != client {
			client = fresh
			dedicated = perr == nil && primary != client
			remote, err = open(ctx, fresh)
		}
	}
	if err != nil {
		return nil, err
	}
	var endpoint *sshconn.FileSubsystem
	if dedicated {
		resolvedClient, resolvedRemote, primaryUnavailable, endpointID, endpointBootID, endpointFinished, rerr := resolveFileEndpointWithIdentity(ctx, open, primary, client, remote)
		if rerr != nil {
			if sftpclient.IsSubsystemRefused(rerr) {
				conn.RejectDedicatedFileClient(client)
			}
			return nil, rerr
		}
		if resolvedClient == primary {
			conn.RejectDedicatedFileClient(client)
			if useCache && endpointFinished {
				conn.CacheFileEndpoint(primary, resolvedClient, inputGen, writeGen, true, endpointID, endpointBootID)
			}
			endpoint = conn.NewFileSubsystem(resolvedClient, inputGen, false, true, endpointID)
		} else {
			if useCache && endpointFinished && !primaryUnavailable {
				conn.CacheFileEndpoint(primary, resolvedClient, inputGen, writeGen, false, endpointID, endpointBootID)
			}
			endpoint = conn.NewFileSubsystem(resolvedClient, inputGen, primaryUnavailable, false, endpointID)
		}
		client, remote = resolvedClient, resolvedRemote
	} else {
		res := readRemoteIdentityWithin(ctx, remote, fileEndpointProbeTimeout)
		if useCache && perr == nil && res.finished {
			conn.CacheFileEndpoint(primary, client, inputGen, writeGen, true, res.id, res.bootID)
		}
		endpoint = conn.NewFileSubsystem(client, inputGen, false, true, res.id)
	}
	live := sftpclient.WithLiveness(remote, func() bool { return conn.FileClientAlive(client) })
	return sftpclient.WithEndpoint(live, endpoint), nil
}

func freshCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// resolveFileEndpointWithIdentity checks whether a dedicated file transport
// reaches the same endpoint as the primary interactive connection, reusing the
// opened primary probe when they differ so primary does not have to open a
// second subsystem. When primary initially fails with an error other than a
// refused channel or channel noise, dedicated is closed and primary is tried
// alone to handle servers that allow only one concurrent file session across
// connections. A transient primary error does not latch primaryUnavailable=true.
func resolveFileEndpointWithIdentity(ctx context.Context, open fileOpener, primary, dedicatedClient *ssh.Client, dedicated sftpclient.Remote) (*ssh.Client, sftpclient.Remote, bool, string, string, bool, error) {
	ctx = freshCtx(ctx)
	type probeResult struct {
		remote sftpclient.Remote
		err    error
	}
	answered := make(chan probeResult)
	go func() {
		r, err := open(ctx, primary)
		select {
		case answered <- probeResult{remote: r, err: err}:
		case <-ctx.Done():
			if err == nil {
				_ = r.Close()
			}
		}
	}()
	var probe sftpclient.Remote
	var err error
	select {
	case res := <-answered:
		probe, err = res.remote, res.err
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		if sshconn.IsChannelRefused(err) || sftpclient.IsChannelNoise(err) {
			id, _ := readRemoteHostIdentityWithin(ctx, dedicated, fileEndpointProbeTimeout)
			return dedicatedClient, dedicated, true, id, "", false, nil
		}
		if errors.Is(err, context.Canceled) {
			_ = dedicated.Close()
			return nil, nil, false, "", "", false, err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if ctx.Err() != nil {
				_ = dedicated.Close()
				return nil, nil, false, "", "", false, ctx.Err()
			}
			id, _ := readRemoteHostIdentityWithin(ctx, dedicated, fileEndpointProbeTimeout)
			return dedicatedClient, dedicated, false, id, "", false, nil
		}
		_ = dedicated.Close()
		probe, err = open(ctx, primary)
		if err == nil {
			res := readRemoteIdentityWithin(ctx, probe, fileEndpointProbeTimeout)
			return primary, probe, false, res.id, res.bootID, res.finished, nil
		}
		if sftpclient.IsSubsystemRefused(err) {
			return nil, nil, false, "", "", false, err
		}
		reopened, rerr := open(ctx, dedicatedClient)
		if rerr != nil {
			return nil, nil, false, "", "", false, err
		}
		res := readRemoteIdentityWithin(ctx, reopened, fileEndpointProbeTimeout)
		// A transient primary error (timeout, temporary glitch) must not latch
		// primaryUnavailable=true; keep checking primary on subsequent refreshes.
		return dedicatedClient, reopened, false, res.id, res.bootID, false, nil
	}
	same, probeID, probeBootID, dedicatedID, dedicatedBootID := remotesShareEndpointIdentityAndBootWithin(ctx, probe, dedicated, fileEndpointProbeTimeout)
	if cerr := ctx.Err(); cerr != nil {
		_ = probe.Close()
		_ = dedicated.Close()
		return nil, nil, false, "", "", false, cerr
	}
	if same {
		_ = probe.Close()
		return dedicatedClient, dedicated, false, dedicatedID, dedicatedBootID, true, nil
	}
	_ = dedicated.Close()
	return primary, probe, false, probeID, probeBootID, probeID != "", nil
}

// remotesShareEndpoint reports whether two opened file backends appear to reach
// the same remote host and initial working directory.
func remotesShareEndpoint(probe, dedicated sftpclient.Remote) bool {
	same, _, _ := remotesShareEndpointIdentity(probe, dedicated)
	return same
}

func remotesShareEndpointIdentity(probe, dedicated sftpclient.Remote) (bool, string, string) {
	return remotesShareEndpointIdentityWithin(context.Background(), probe, dedicated, fileEndpointProbeTimeout)
}

func remotesShareEndpointIdentityWithin(ctx context.Context, probe, dedicated sftpclient.Remote, timeout time.Duration) (bool, string, string) {
	same, pID, _, dID, _ := remotesShareEndpointIdentityAndBootWithin(ctx, probe, dedicated, timeout)
	return same, pID, dID
}

func remotesShareEndpointIdentityAndBootWithin(ctx context.Context, probe, dedicated sftpclient.Remote, timeout time.Duration) (bool, string, string, string, string) {
	if probe == nil || dedicated == nil {
		return false, "", "", "", ""
	}
	if sftpclient.IsSCP(probe) || sftpclient.IsSCP(dedicated) {
		return false, "", "", "", ""
	}
	ctx = freshCtx(ctx)

	// Stage 1: compare host identities concurrently so mismatches short-circuit
	// before calling Getwd or ReadDir on either side.
	var pID, dID remoteIdentity
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		pID = readRemoteIdentityWithin(ctx, probe, timeout)
	}()
	go func() {
		defer wait.Done()
		dID = readRemoteIdentityWithin(ctx, dedicated, timeout)
	}()
	wait.Wait()
	if !pID.finished {
		return false, "", "", "", ""
	}
	if !dID.finished {
		// The dedicated side stopped answering while the shell's probe
		// finished; keep the primary endpoint rather than trusting a silent
		// dedicated channel.
		return false, pID.id, pID.bootID, "", ""
	}
	if pID.known || dID.known {
		// When at least one side exposes a reliable host identity, require both
		// sides to expose the same identity.
		if !pID.known || !dID.known || pID.id != dID.id {
			return false, pID.id, pID.bootID, dID.id, dID.bootID
		}
	}

	// Stage 2: compare working directory and listing concurrently.
	var pDir, dDir remoteDirectory
	wait.Add(2)
	go func() {
		defer wait.Done()
		pDir = readRemoteDirectoryWithin(ctx, probe, timeout)
	}()
	go func() {
		defer wait.Done()
		dDir = readRemoteDirectoryWithin(ctx, dedicated, timeout)
	}()
	wait.Wait()
	if !pDir.finished {
		return false, pID.id, pID.bootID, dID.id, dID.bootID
	}
	if !dDir.finished {
		return false, pID.id, pID.bootID, "", ""
	}

	// When both sides lack /proc/sys/kernel/random/boot_id or machine-id (BSD,
	// macOS, containers without /proc), identity is unknown rather than proven
	// different: fall back to comparing working directory and directory listing
	// so dedicated file transfers are not permanently disabled on those hosts.
	identityUnknown := !pID.known && !dID.known
	if pDir.cwdErr != nil || dDir.cwdErr != nil {
		return identityUnknown, pID.id, pID.bootID, dID.id, dID.bootID
	}
	if pDir.cwd != dDir.cwd {
		return false, pID.id, pID.bootID, dID.id, dID.bootID
	}
	if pDir.dirErr != nil || dDir.dirErr != nil {
		return identityUnknown, pID.id, pID.bootID, dID.id, dID.bootID
	}
	return sameDirectoryEntries(pDir.dirs, dDir.dirs), pID.id, pID.bootID, dID.id, dID.bootID
}

// remoteIdentity is the outcome of one host-identity probe. finished is false
// when the probe was abandoned because the remote went quiet for the stall
// bound or the caller's context ended.
type remoteIdentity struct {
	id       string
	bootID   string
	known    bool
	finished bool
}

func confirmRemoteBootIDWithin(ctx context.Context, r sftpclient.Remote, stall time.Duration, wantBootID string) bool {
	if r == nil || sftpclient.IsSCP(r) || wantBootID == "" {
		return false
	}
	got, finished := withStallProgress(ctx, stall, func(progress func()) string {
		boot, ok := readRemoteIdentityFile(r, "/proc/sys/kernel/random/boot_id", progress)
		if !ok {
			return ""
		}
		return boot
	})
	return finished && got == wantBootID
}

func readRemoteIdentityWithin(ctx context.Context, r sftpclient.Remote, stall time.Duration) remoteIdentity {
	if r == nil || sftpclient.IsSCP(r) {
		return remoteIdentity{finished: true}
	}
	type identityResult struct {
		id     string
		bootID string
		known  bool
	}
	res, finished := withStallProgress(ctx, stall, func(progress func()) identityResult {
		id, bootID, known := readRemoteHostIdentityWithBootProgress(r, progress)
		return identityResult{id: id, bootID: bootID, known: known}
	})
	if !finished {
		return remoteIdentity{}
	}
	return remoteIdentity{id: res.id, bootID: res.bootID, known: res.known, finished: true}
}

func readRemoteHostIdentityWithin(ctx context.Context, r sftpclient.Remote, timeout time.Duration) (string, bool) {
	res := readRemoteIdentityWithin(ctx, r, timeout)
	if !res.finished {
		return "", false
	}
	return res.id, res.known
}

func readRemoteDirectoryWithin(ctx context.Context, r sftpclient.Remote, stall time.Duration) remoteDirectory {
	type dirResult struct {
		cwd    string
		cwdErr error
		dirs   []os.FileInfo
		dirErr error
	}
	res, finished := withStallProgress(ctx, stall, func(progress func()) dirResult {
		var out dirResult
		out.cwd, out.cwdErr = r.Getwd()
		progress()
		if out.cwdErr == nil {
			out.dirs, out.dirErr = r.ReadDir(out.cwd)
			progress()
		}
		return out
	})
	if !finished {
		return remoteDirectory{}
	}
	return remoteDirectory{
		cwd:      res.cwd,
		cwdErr:   res.cwdErr,
		dirs:     res.dirs,
		dirErr:   res.dirErr,
		finished: true,
	}
}

type remoteDirectory struct {
	cwd      string
	cwdErr   error
	dirs     []os.FileInfo
	dirErr   error
	finished bool
}

// withStallProgress runs work and reports whether it completed before the
// server went quiet for stall or ctx ended. The timer restarts every time work
// reports that the server answered a request, so the bound measures silence
// rather than the total time a high-latency link needs for several round trips.
func withStallProgress[T any](ctx context.Context, stall time.Duration, work func(progress func()) T) (T, bool) {
	var zero T
	ctx = freshCtx(ctx)
	if stall <= 0 {
		stall = fileEndpointProbeTimeout
	}
	progress := make(chan struct{}, 1)
	done := make(chan T, 1)
	go func() {
		done <- work(func() {
			select {
			case progress <- struct{}{}:
			default:
			}
		})
	}()
	timer := time.NewTimer(stall)
	defer timer.Stop()
	for {
		select {
		case result := <-done:
			return result, true
		case <-progress:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(stall)
		case <-timer.C:
			return zero, false
		case <-ctx.Done():
			return zero, false
		}
	}
}

const maxRemoteIdentityBytes = 4096

// readRemoteHostIdentityProgress reads OS-level machine and host-key
// discriminators from r and hashes them into a stable fingerprint. Boot ID plus
// machine-id must both be readable and non-empty so distinct Linux hosts or
// unprivileged bastions with empty/identical home directories never match;
// additional host/container discriminators catch containers sharing a host
// kernel. Each file is read one at a time: some bastion SFTP proxies stop
// answering when several requests are in flight on one subsystem, and a host
// that does not expose its identity must not leave optional probes behind.
// Progress is reported after each answered request so a slow link still gets a
// fresh stall bound. Returns ("", false) whenever identity cannot be
// established reliably.
func readRemoteHostIdentityProgress(r sftpclient.Remote, progress func()) (string, bool) {
	id, _, ok := readRemoteHostIdentityWithBootProgress(r, progress)
	return id, ok
}

func readRemoteHostIdentityWithBootProgress(r sftpclient.Remote, progress func()) (string, string, bool) {
	if r == nil || sftpclient.IsSCP(r) {
		return "", "", false
	}
	if progress == nil {
		progress = func() {}
	}
	boot, ok := readRemoteIdentityFile(r, "/proc/sys/kernel/random/boot_id", progress)
	if !ok {
		return "", "", false
	}
	machine, ok := readRemoteIdentityFile(r, "/etc/machine-id", progress)
	if !ok {
		machine, ok = readRemoteIdentityFile(r, "/var/lib/dbus/machine-id", progress)
	}
	if !ok {
		return "", "", false
	}
	h := sha256.New()
	_, _ = io.WriteString(h, "boot:")
	_, _ = io.WriteString(h, boot)
	_, _ = io.WriteString(h, "\x00machine:")
	_, _ = io.WriteString(h, machine)
	for _, path := range []string{
		"/etc/hostname",
		"/proc/1/cgroup",
		"/etc/ssh/ssh_host_ed25519_key.pub",
		"/etc/ssh/ssh_host_ecdsa_key.pub",
		"/etc/ssh/ssh_host_rsa_key.pub",
	} {
		extra, present := readRemoteIdentityFile(r, path, progress)
		_, _ = io.WriteString(h, "\x00")
		_, _ = io.WriteString(h, path)
		if present {
			_, _ = io.WriteString(h, "=1:")
			_, _ = io.WriteString(h, extra)
		} else {
			_, _ = io.WriteString(h, "=0")
		}
	}
	return hex.EncodeToString(h.Sum(nil)), boot, true
}

func readRemoteIdentityFile(r sftpclient.Remote, path string, progress func()) (string, bool) {
	f, err := r.Open(path)
	progress()
	if err != nil {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRemoteIdentityBytes+1))
	progress()
	_ = f.Close()
	progress()
	if err != nil || len(data) > maxRemoteIdentityBytes {
		return "", false
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return "", false
	}
	return text, true
}

func sameDirectoryEntries(want, got []os.FileInfo) bool {
	if len(want) != len(got) {
		return false
	}
	if len(want) == 0 {
		return true
	}
	type dirEntrySig struct {
		name    string
		mode    os.FileMode
		size    int64
		modUnix int64
	}
	snapshot := func(infos []os.FileInfo) []dirEntrySig {
		out := make([]dirEntrySig, len(infos))
		for i, info := range infos {
			out[i] = dirEntrySig{
				name:    info.Name(),
				mode:    info.Mode().Type(),
				size:    info.Size(),
				modUnix: info.ModTime().Unix(),
			}
		}
		slices.SortFunc(out, func(a, b dirEntrySig) int {
			if c := strings.Compare(a.name, b.name); c != 0 {
				return c
			}
			if a.mode != b.mode {
				return int(a.mode) - int(b.mode)
			}
			if a.size != b.size {
				if a.size < b.size {
					return -1
				}
				return 1
			}
			if a.modUnix < b.modUnix {
				return -1
			}
			if a.modUnix > b.modUnix {
				return 1
			}
			return 0
		})
		return out
	}
	return slices.Equal(snapshot(want), snapshot(got))
}
