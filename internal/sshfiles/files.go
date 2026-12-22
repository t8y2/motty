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
	return openFileRemote(conn, context.Background(), sftpclient.OpenWithin)
}

// OpenSudoSFTP opens SFTP through a command run under sudo.
func OpenSudoSFTP(conn *sshconn.Conn, password string) (sftpclient.Remote, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return openFileRemote(conn, ctx, func(ctx context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		return sftpclient.OpenSudo(ctx, client, password)
	})
}

// OpenSCP opens the SCP backend for a server that has no SFTP subsystem.
func OpenSCP(conn *sshconn.Conn) (sftpclient.Remote, error) {
	// SCP runs commands rather than a subsystem, and its opener has no context to
	// honor; the endpoint comparison below still ends on its own deadline.
	return openFileRemote(conn, context.Background(), func(_ context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		return sftpclient.OpenSCP(client)
	})
}

// fileOpener opens a file backend on an SSH connection. ctx bounds the open
// where the backend can honor it.
type fileOpener func(context.Context, *ssh.Client) (sftpclient.Remote, error)

// fileEndpointProbeTimeout bounds how long the file panel waits for the primary
// connection to answer a file-subsystem probe. The probe costs one round trip on
// a connection that is already open; a gateway that accepts the extra session
// and then never answers it must not hold the panel at "Loading remote files"
// (issue #3092).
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
func openFileRemote(conn *sshconn.Conn, ctx context.Context, open fileOpener) (sftpclient.Remote, error) {
	inputGen := conn.ShellInputGen()
	client, err := conn.FileClient(ctx)
	if err != nil {
		return nil, err
	}
	primary, perr := conn.SessionClient(ctx)
	dedicated := perr == nil && primary != client
	openCtx := freshCtx(ctx)
	var openCancel context.CancelFunc
	if dedicated {
		openCtx, openCancel = context.WithTimeout(openCtx, fileEndpointProbeTimeout)
	}
	remote, err := open(openCtx, client)
	if openCancel != nil {
		openCancel()
	}
	if err != nil && dedicated && errors.Is(err, context.DeadlineExceeded) && (ctx == nil || ctx.Err() == nil) {
		// The dedicated transport accepted the subsystem request and never
		// answered (for example, a bastion such as Warpgate whose banner is
		// SSH-2.0-russh_* waiting for an interactive target choice on the fresh
		// connection). Drop the dedicated transport and open over primary, where
		// the interactive shell already selected the target.
		conn.RejectDedicatedFileClient(client)
		fallbackCtx, fallbackCancel := context.WithTimeout(freshCtx(ctx), fileEndpointProbeTimeout)
		primaryRemote, ferr := open(fallbackCtx, primary)
		fallbackCancel()
		if ferr != nil {
			return nil, ferr
		}
		endpointID, _ := readRemoteHostIdentityWithin(ctx, primaryRemote, fileEndpointProbeTimeout)
		endpoint := conn.NewFileSubsystem(primary, inputGen, false, true, endpointID)
		live := sftpclient.WithLiveness(primaryRemote, func() bool { return conn.FileClientAlive(primary) })
		return sftpclient.WithEndpoint(live, endpoint), nil
	}
	if err != nil && !sftpclient.IsSubsystemRefused(err) && !sftpclient.IsChannelNoise(err) && conn.InvalidateFileClient(client) {
		if fresh, ferr := conn.FileClient(ctx); ferr == nil && fresh != client {
			client = fresh
			dedicated = perr == nil && primary != client
			retryCtx := freshCtx(ctx)
			var retryCancel context.CancelFunc
			if dedicated {
				retryCtx, retryCancel = context.WithTimeout(retryCtx, fileEndpointProbeTimeout)
			}
			remote, err = open(retryCtx, fresh)
			if retryCancel != nil {
				retryCancel()
			}
		}
	}
	if err != nil {
		return nil, err
	}
	var endpoint *sshconn.FileSubsystem
	if dedicated {
		resolvedClient, resolvedRemote, primaryUnavailable, endpointID, rerr := resolveFileEndpointWithIdentity(ctx, open, primary, client, remote)
		if rerr != nil {
			if sftpclient.IsSubsystemRefused(rerr) {
				conn.RejectDedicatedFileClient(client)
			}
			return nil, rerr
		}
		if resolvedClient == primary {
			conn.RejectDedicatedFileClient(client)
			endpoint = conn.NewFileSubsystem(resolvedClient, inputGen, false, true, endpointID)
		} else {
			endpoint = conn.NewFileSubsystem(resolvedClient, inputGen, primaryUnavailable, false, endpointID)
		}
		client, remote = resolvedClient, resolvedRemote
	} else {
		endpointID, _ := readRemoteHostIdentityWithin(ctx, remote, fileEndpointProbeTimeout)
		endpoint = conn.NewFileSubsystem(client, inputGen, false, true, endpointID)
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
func resolveFileEndpointWithIdentity(ctx context.Context, open fileOpener, primary, dedicatedClient *ssh.Client, dedicated sftpclient.Remote) (*ssh.Client, sftpclient.Remote, bool, string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, fileEndpointProbeTimeout)
	defer cancel()
	type probeResult struct {
		remote sftpclient.Remote
		err    error
	}
	answered := make(chan probeResult, 1)
	go func() {
		r, err := open(probeCtx, primary)
		if err != nil {
			answered <- probeResult{err: err}
			return
		}
		select {
		case answered <- probeResult{remote: r}:
		default:
			_ = r.Close()
		}
	}()
	var probe sftpclient.Remote
	var err error
	select {
	case res := <-answered:
		probe, err = res.remote, res.err
	case <-probeCtx.Done():
		err = probeCtx.Err()
	}
	if err != nil {
		if sshconn.IsChannelRefused(err) || sftpclient.IsChannelNoise(err) {
			id, _ := readRemoteHostIdentityWithin(ctx, dedicated, fileEndpointProbeTimeout)
			return dedicatedClient, dedicated, true, id, nil
		}
		if errors.Is(err, context.Canceled) {
			_ = dedicated.Close()
			return nil, nil, false, "", err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if ctx != nil && ctx.Err() != nil {
				_ = dedicated.Close()
				return nil, nil, false, "", ctx.Err()
			}
			id, _ := readRemoteHostIdentityWithin(ctx, dedicated, fileEndpointProbeTimeout)
			return dedicatedClient, dedicated, false, id, nil
		}
		_ = dedicated.Close()
		fallbackCtx, fallbackCancel := context.WithTimeout(freshCtx(ctx), fileEndpointProbeTimeout)
		probe, err = open(fallbackCtx, primary)
		fallbackCancel()
		if err == nil {
			id, _ := readRemoteHostIdentityWithin(ctx, probe, fileEndpointProbeTimeout)
			return primary, probe, false, id, nil
		}
		if sftpclient.IsSubsystemRefused(err) {
			return nil, nil, false, "", err
		}
		reopenCtx, reopenCancel := context.WithTimeout(freshCtx(ctx), fileEndpointProbeTimeout)
		reopened, rerr := open(reopenCtx, dedicatedClient)
		reopenCancel()
		if rerr != nil {
			return nil, nil, false, "", err
		}
		id, _ := readRemoteHostIdentityWithin(ctx, reopened, fileEndpointProbeTimeout)
		// A transient primary error (timeout, temporary glitch) must not latch
		// primaryUnavailable=true; keep checking primary on subsequent refreshes.
		return dedicatedClient, reopened, false, id, nil
	}
	same, probeID, dedicatedID := remotesShareEndpointIdentityWithin(ctx, probe, dedicated, fileEndpointProbeTimeout)
	if same {
		_ = probe.Close()
		return dedicatedClient, dedicated, false, dedicatedID, nil
	}
	_ = dedicated.Close()
	return primary, probe, false, probeID, nil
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
	if probe == nil || dedicated == nil {
		return false, "", ""
	}
	if sftpclient.IsSCP(probe) || sftpclient.IsSCP(dedicated) {
		return false, "", ""
	}
	probeCtx, cancel := context.WithTimeout(freshCtx(ctx), timeout)
	defer cancel()
	type compareResult struct {
		same        bool
		probeID     string
		dedicatedID string
	}
	done := make(chan compareResult, 1)
	go func() {
		probeID, ok1, dedicatedID, ok2 := readRemoteIdentityPair(readRemoteHostIdentity, probe, dedicated)
		if ok1 || ok2 {
			// When at least one side exposes a reliable host identity, require both
			// sides to expose the same identity.
			if !ok1 || !ok2 || probeID != dedicatedID {
				done <- compareResult{same: false, probeID: probeID, dedicatedID: dedicatedID}
				return
			}
		}
		// When both sides lack /proc/sys/kernel/random/boot_id or machine-id (BSD,
		// macOS, containers without /proc), identity is unknown rather than proven
		// different: fall back to comparing working directory and directory listing
		// so dedicated file transfers are not permanently disabled on those hosts.
		identityUnknown := !ok1 && !ok2
		want, err := probe.Getwd()
		if err != nil {
			done <- compareResult{same: identityUnknown, probeID: probeID, dedicatedID: dedicatedID}
			return
		}
		got, err := dedicated.Getwd()
		if err != nil {
			done <- compareResult{same: identityUnknown, probeID: probeID, dedicatedID: dedicatedID}
			return
		}
		if want != got {
			done <- compareResult{same: false, probeID: probeID, dedicatedID: dedicatedID}
			return
		}
		wantEntries, werr := probe.ReadDir(want)
		gotEntries, gerr := dedicated.ReadDir(got)
		if werr != nil || gerr != nil {
			done <- compareResult{same: identityUnknown, probeID: probeID, dedicatedID: dedicatedID}
			return
		}
		done <- compareResult{same: sameDirectoryEntries(wantEntries, gotEntries), probeID: probeID, dedicatedID: dedicatedID}
	}()
	select {
	case res := <-done:
		return res.same, res.probeID, res.dedicatedID
	case <-probeCtx.Done():
		return true, "", ""
	}
}

func readRemoteHostIdentityWithin(ctx context.Context, r sftpclient.Remote, timeout time.Duration) (string, bool) {
	if r == nil || sftpclient.IsSCP(r) {
		return "", false
	}
	probeCtx, cancel := context.WithTimeout(freshCtx(ctx), timeout)
	defer cancel()
	type identityResult struct {
		id string
		ok bool
	}
	done := make(chan identityResult, 1)
	go func() {
		id, ok := readRemoteHostIdentity(r)
		done <- identityResult{id: id, ok: ok}
	}()
	select {
	case res := <-done:
		return res.id, res.ok
	case <-probeCtx.Done():
		return "", false
	}
}

const maxRemoteIdentityBytes = 4096

// readRemoteHostIdentity reads OS-level machine and host-key discriminators
// from r and hashes them into a stable fingerprint. Boot ID plus machine-id
// must both be readable and non-empty so distinct Linux hosts or unprivileged
// bastions with empty/identical home directories never match; additional
// host/container discriminators catch containers sharing a host kernel. Returns
// ("", false) whenever identity cannot be established reliably.
func readRemoteHostIdentity(r sftpclient.Remote) (string, bool) {
	if r == nil || sftpclient.IsSCP(r) {
		return "", false
	}
	bootID, ok := readRemoteIdentityFile(r, "/proc/sys/kernel/random/boot_id")
	if !ok {
		return "", false
	}
	machineID, ok := readRemoteMachineID(r)
	if !ok {
		return "", false
	}
	h := sha256.New()
	_, _ = io.WriteString(h, "boot:")
	_, _ = io.WriteString(h, bootID)
	_, _ = io.WriteString(h, "\x00machine:")
	_, _ = io.WriteString(h, machineID)
	for _, path := range []string{
		"/etc/hostname",
		"/proc/1/cgroup",
		"/etc/ssh/ssh_host_ed25519_key.pub",
		"/etc/ssh/ssh_host_ecdsa_key.pub",
		"/etc/ssh/ssh_host_rsa_key.pub",
	} {
		val, present := readRemoteIdentityFile(r, path)
		_, _ = io.WriteString(h, "\x00")
		_, _ = io.WriteString(h, path)
		if present {
			_, _ = io.WriteString(h, "=1:")
			_, _ = io.WriteString(h, val)
		} else {
			_, _ = io.WriteString(h, "=0")
		}
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func readRemoteMachineID(r sftpclient.Remote) (string, bool) {
	if id, ok := readRemoteIdentityFile(r, "/etc/machine-id"); ok {
		return id, true
	}
	return readRemoteIdentityFile(r, "/var/lib/dbus/machine-id")
}

func readRemoteIdentityPair(read func(sftpclient.Remote) (string, bool), a, b sftpclient.Remote) (string, bool, string, bool) {
	var v1, v2 string
	var ok1, ok2 bool
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		v1, ok1 = read(a)
	}()
	go func() {
		defer wg.Done()
		v2, ok2 = read(b)
	}()
	wg.Wait()
	return v1, ok1, v2, ok2
}

func readRemoteIdentityFile(r sftpclient.Remote, path string) (string, bool) {
	f, err := r.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRemoteIdentityBytes+1))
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
