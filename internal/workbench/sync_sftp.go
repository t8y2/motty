package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/sftpsync"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

const (
	// sftpSyncDelayDefault is the debounce delay for local edits when syncing
	// over intranet SFTP (shorter than cloud backends for quasi-real-time feel).
	sftpSyncDelayDefault = 2 * time.Second
	// sftpDialTimeout bounds non-interactive SSH handshakes for SFTP sync.
	sftpDialTimeout = 30 * time.Second
	// sftpStatTimeout bounds lightweight remote Stat probes.
	sftpStatTimeout = 10 * time.Second
	// sftpPollBackoffBase and Max govern fast reconnect backoff for SFTP polling,
	// independent of syncRetryBaseDefault (30s).
	sftpPollBackoffBase = 1 * time.Second
	sftpPollBackoffMax  = 30 * time.Second
	// sftpDeepCheckEvery is how many unchanged Stat polls trigger a full fetch,
	// bounding missed same-second equal-length writes on standard SFTP servers.
	sftpDeepCheckEvery = 20
)

// sftpSyncSettings points cloud sync at a saved SSH host in this installation.
// Optional Port overrides the host's SSH port (e.g. pointing an existing OS sshd
// host entry at another Motty's embedded SFTP sync port). PollIntervalSec == 0
// uses the default (3s); < 0 disables background Stat polling.
type sftpSyncSettings struct {
	hostID          string
	port            uint16
	path            string
	pollIntervalSec int
}

// savedSFTPSync is sftpSyncSettings in the state file.
type savedSFTPSync struct {
	HostID          string `json:"host_id"`
	Port            uint16 `json:"port,omitempty"`
	Path            string `json:"path,omitempty"`
	PollIntervalSec int    `json:"poll_interval_sec,omitempty"`
}

func (saved *savedSFTPSync) settings() sftpSyncSettings {
	return sftpSyncSettings{
		hostID:          saved.HostID,
		port:            saved.Port,
		path:            saved.Path,
		pollIntervalSec: saved.PollIntervalSec,
	}
}

func (settings sftpSyncSettings) saved() *savedSFTPSync {
	return &savedSFTPSync{
		HostID:          settings.hostID,
		Port:            settings.port,
		Path:            settings.path,
		PollIntervalSec: settings.pollIntervalSec,
	}
}

func (settings sftpSyncSettings) effectivePath() string {
	if trimmed := strings.TrimSpace(settings.path); trimmed != "" {
		return trimmed
	}
	return sftpsync.DefaultPath
}

func (settings sftpSyncSettings) pollInterval() time.Duration {
	if settings.pollIntervalSec < 0 {
		return 0
	}
	if settings.pollIntervalSec == 0 {
		return sftpsync.DefaultPollInterval
	}
	d := time.Duration(settings.pollIntervalSec) * time.Second
	if d < sftpsync.MinPollInterval {
		return sftpsync.MinPollInterval
	}
	if d > sftpsync.MaxPollInterval {
		return sftpsync.MaxPollInterval
	}
	return d
}

// resolveSFTPSyncHost resolves settings.hostID, following any merged host ID
// left behind by host deduplication.
func (state *State) resolveSFTPSyncHost(hostID string) (Host, bool) {
	if host, ok := state.hostByCatalogID(hostID); ok {
		return host, true
	}
	if merged := state.hostCatalog.merged[hostID]; merged != "" {
		if host, ok := state.hostByCatalogID(merged); ok {
			return host, true
		}
	}
	return Host{}, false
}

// sftpSyncLocation formats the SFTP sync destination for Settings display.
func (state *State) sftpSyncLocation() string {
	settings := state.sync.sftp
	remotePath := settings.effectivePath()
	host, ok := state.resolveSFTPSyncHost(settings.hostID)
	if !ok {
		return "SFTP " + settings.hostID + " (" + remotePath + ")"
	}
	port := host.Port
	if settings.port > 0 {
		port = settings.port
	}
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(host.Address, strconv.Itoa(int(port)))
	label := strings.TrimSpace(host.Label)
	if label == "" || label == host.Address {
		return "SFTP " + addr + "/" + strings.TrimPrefix(remotePath, "/")
	}
	return "SFTP " + label + " (" + addr + ")/" + strings.TrimPrefix(remotePath, "/")
}

// sftpSyncProtectedHosts returns the active SFTP sync target host and every
// jump host in its route, following merged catalog IDs left by deduplication.
func (state *State) sftpSyncProtectedHosts() []Host {
	if state.sync.kind != syncSFTP || state.sync.sftp.hostID == "" {
		return nil
	}
	target, ok := state.resolveSFTPSyncHost(state.sync.sftp.hostID)
	if !ok {
		return nil
	}
	hosts := []Host{target}
	if chain, valid := state.hostCatalog.proxyChainFor(target); valid {
		hosts = append(hosts, chain...)
	}
	return hosts
}

// sftpSyncProtectedKeys returns every configstore.Key that sync merges and
// one-way Sync Restore must preserve so SFTP sync remains connected: the target
// host, every jump host in its route, the jump routes ("proxy") connecting them,
// and any referenced "credential" or "proxy-profile" records.
func (state *State) sftpSyncProtectedKeys() map[configstore.Key]bool {
	if state.sync.kind != syncSFTP || state.sync.sftp.hostID == "" {
		return nil
	}
	protected := map[configstore.Key]bool{
		{Kind: "host", ID: state.sync.sftp.hostID}: true,
	}
	for _, h := range state.sftpSyncProtectedHosts() {
		if h.CatalogID != "" {
			protected[configstore.Key{Kind: "host", ID: h.CatalogID}] = true
			protected[configstore.Key{Kind: "proxy", ID: joinKey("host", h.CatalogID)}] = true
		}
		// proxyRecordKey names a route by the target's raw stored port, which is
		// "0" for old hosts that never wrote one; the normalized 22 spelling is
		// protected too so either record form survives.
		protected[configstore.Key{Kind: "proxy", ID: joinKey(h.User, h.Address, strconv.Itoa(int(h.Port)))}] = true
		if h.Port == 0 {
			protected[configstore.Key{Kind: "proxy", ID: joinKey(h.User, h.Address, "22")}] = true
		}
		if h.Credential != "" {
			protected[configstore.Key{Kind: "credential", ID: h.Credential}] = true
		}
		if h.ProxyProfile != "" {
			protected[configstore.Key{Kind: "proxy-profile", ID: h.ProxyProfile}] = true
		}
	}
	return protected
}

// sftpSyncProtectedSecretMatcher names the vault secrets that keep the active
// SFTP sync route authenticating: the target's and jump hosts' passwords, OTP,
// login and proxy passwords, their key passphrases and stored keys, and the
// shared credentials / proxy profiles / outbound proxy they reference. Peer
// deletion tombstones must not clear them and a one-way restore must not
// overwrite them with an old backup's values. It returns nil when no SFTP sync
// target is configured.
func (state *State) sftpSyncProtectedSecretMatcher() func(string) bool {
	hosts := state.sftpSyncProtectedHosts()
	if len(hosts) == 0 {
		return nil
	}
	var prefixes []string
	names := map[string]bool{}
	protectIdentity := func(ref string) {
		if ref == "" {
			return
		}
		if sshconn.IsStoredKey(ref) {
			names[ref] = true
		}
		names[passphraseSecretName(ref)] = true
	}
	for _, h := range hosts {
		if h.CatalogID != "" {
			prefixes = append(prefixes, hostSecretName(h.CatalogID, ""), hostProxyPasswordPrefix+h.CatalogID+":")
		}
		protectIdentity(h.Identity)
		if h.Credential != "" {
			names[credentialSecretName(h.Credential)] = true
			if cred, ok := state.hostCatalog.credentialByID(h.Credential); ok && cred.usesKey() {
				for _, identity := range state.hostCatalog.identities {
					if identity.Stored && identity.Fingerprint == cred.Key {
						protectIdentity(identity.Path)
					}
				}
			}
		}
		if h.ProxyProfile != "" {
			names[legacyProxyProfileSecretName(h.ProxyProfile)] = true
			if profile, ok := state.hostCatalog.proxyProfileByID(h.ProxyProfile); ok {
				if name := profile.passwordSecretName(); name != "" {
					names[name] = true
				}
			}
		}
		if h.Proxy == nil && h.ProxyProfile == "" && state.hostCatalog.proxy.kind != sshconn.ProxyNone {
			// This hop rides the global outbound proxy; its password authenticates
			// the sync route too.
			names[proxyPasswordSecret] = true
		}
	}
	return func(name string) bool {
		if names[name] {
			return true
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
		return false
	}
}

// snapshotCatalogForSFTPSync builds a goroutine-safe copy of hostCatalog
// including stored vault identities, matching agentBackend.dial.
func (state *State) snapshotCatalogForSFTPSync() hostCatalog {
	src := &state.hostCatalog
	// The synced-host-keys policy is re-read from disk on demand, exactly like
	// agentBackend does: copying the State-bound method value would let a
	// background dial race the UI thread's ssh-config-sync writes.
	syncedKeysFn := func() syncedHostKeys { return syncedHostKeys{} }
	if !browserPlatform() && state.options.StatePath != "" {
		syncPath := filepath.Join(filepath.Dir(state.options.StatePath), "ssh-config-sync.json")
		syncedKeysFn = func() syncedHostKeys { return readSyncedHostKeys(syncPath) }
	}
	catalog := hostCatalog{
		hosts:               slices.Clone(src.hosts),
		proxies:             slices.Clone(src.proxies),
		identities:          slices.Clone(src.identities),
		credentials:         slices.Clone(src.credentials),
		proxyProfiles:       slices.Clone(src.proxyProfiles),
		proxy:               src.proxy,
		connectionTimeout:   src.connectionTimeout,
		acceptNewHostKeys:   src.acceptNewHostKeys,
		syncedHostKeys:      syncedKeysFn,
		sshAgent:            src.sshAgent,
		connectionKeepAlive: src.connectionKeepAlive,
		systemUser:          src.systemUser,
	}
	if opened := state.secrets.vault; opened != nil && opened.KeyLoaded() {
		stored := storedIdentities(opened, uint32(len(catalog.identities))+1, keyMessagesIn(i18n.For(i18n.English)))
		catalog.identities = append(catalog.identities, stored...)
		for index := range catalog.identities {
			nameIdentity(&catalog.identities[index], opened)
		}
	}
	catalog.indexHosts()
	return catalog
}

func (state *State) sftpSyncLiveKey(host Host, settings sftpSyncSettings) string {
	port := host.Port
	if settings.port > 0 {
		port = settings.port
	}
	var jumps strings.Builder
	if chain, valid := state.hostCatalog.proxyChainFor(host); valid {
		for _, hop := range chain {
			fmt.Fprintf(&jumps, "->%s:%d@%s/%d/%s/%s/%v", hop.Address, hop.Port, hop.User, hop.Auth, hop.Identity, hop.Credential, hop.IdentitiesOnly)
		}
	}
	var proxyKey string
	if host.ProxyProfile != "" {
		if profile, ok := state.hostCatalog.proxyProfileByID(host.ProxyProfile); ok {
			p := profile.outboundProxy()
			proxyKey = fmt.Sprintf("prof:%s:%d:%s:%s:%s", host.ProxyProfile, p.kind, p.address, p.user, host.ProxyBypass)
		} else {
			proxyKey = "prof-missing:" + host.ProxyProfile
		}
	} else if host.Proxy != nil {
		proxyKey = fmt.Sprintf("%d:%s:%s:%s", host.Proxy.kind, host.Proxy.address, host.Proxy.user, host.Proxy.bypass)
	} else {
		p := state.hostCatalog.proxy
		proxyKey = fmt.Sprintf("global:%d:%s:%s:%s", p.kind, p.address, p.user, p.bypass)
	}
	var optsKey string
	if host.SSHOptions != nil {
		if raw, err := json.Marshal(host.SSHOptions); err == nil {
			optsKey = string(raw)
		}
	}
	var vaultKey uint64
	if state.secrets.vault != nil {
		vaultKey = state.secrets.vault.ChangeVersion()
	}
	return fmt.Sprintf("%s|%s|%d|%s|%d|%s|%s|%v|%s|%s|%s|%d|%v|%v|%d|%d|%s",
		host.CatalogID, host.Address, port, host.User, host.Auth, host.Identity, host.Credential,
		host.IdentitiesOnly, proxyKey, jumps.String(), optsKey, vaultKey,
		state.acceptNewHostKeys, state.sshAgent, state.connectionTimeout, state.connectionKeepAlive,
		settings.effectivePath())
}

// buildSFTPDialFunc creates a non-interactive SSH DialFunc for settings.
// When acceptFingerprint is non-empty, a first-time (non-changed) host key
// matching that exact SHA256 fingerprint is trusted and persisted to known_hosts.
func (state *State) buildSFTPDialFunc(settings sftpSyncSettings, acceptFingerprint string) (sftpsync.DialFunc, Host, error) {
	directDial := state.options.DialDirect
	if browserPlatform() && directDial == nil {
		return nil, Host{}, errors.New("sftpsync: relay direct dial unavailable")
	}
	target, ok := state.resolveSFTPSyncHost(settings.hostID)
	if !ok || !target.isSSH() {
		return nil, Host{}, sftpsync.ErrHostMissing
	}
	if target.InteractiveOnly {
		return nil, target, sftpsync.ErrInteractiveOnly
	}
	if chain, valid := state.hostCatalog.proxyChainFor(target); valid {
		for _, hop := range chain {
			if hop.InteractiveOnly {
				return nil, target, sftpsync.ErrInteractiveOnly
			}
		}
	}
	if settings.port > 0 {
		target.Port = settings.port
	}
	if target.Port == 0 {
		target.Port = 22
	}

	catalog := state.snapshotCatalogForSFTPSync()
	knownHostsPath := state.options.KnownHostsPath
	opened := state.secrets.vault

	dial := func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		// Allocate fresh per-dial credentials so a transient key error never
		// persists across subsequent reconnects on this LiveStore.
		credentials := &agentSecrets{vault: opened}
		changed := make(chan struct{}, 1)
		env := connectEnv{
			KnownHostsPath: knownHostsPath,
			Notify: func() {
				select {
				case changed <- struct{}{}:
				default:
				}
			},
			Passwords:           credentials,
			ProxyLocked:         vault.ErrKeystoreLocked,
			ProxyCommandRefused: sftpsync.ErrUnsupportedAuth,
		}
		config, _, valid := catalog.sshConfigFor(target, target, env)
		if !valid {
			return nil, nil, fmt.Errorf("sftpsync: broken jump route for %s", target.Label)
		}
		if browserPlatform() {
			if len(config.ProxyJumps) > 0 || config.Proxy.Uses(net.JoinHostPort(target.Address, strconv.Itoa(int(target.Port)))) {
				return nil, nil, sftpsync.ErrUnsupportedAuth
			}
			config.TargetDialContext = func(dialCtx context.Context, ep sshconn.Endpoint) (net.Conn, error) {
				port := ep.Port
				if port == 0 {
					port = 22
				}
				return directDial(dialCtx, "tcp", net.JoinHostPort(ep.Host, strconv.Itoa(int(port))))
			}
		}
		config.PrimaryShell = false
		config.NoProbes = true

		conn := sshconn.Dial(config)
		limit := time.NewTimer(sftpDialTimeout)
		defer limit.Stop()

		var answered uint64
		for {
			status := conn.Status()
			switch status.Phase {
			case sshconn.PhaseConnected:
				client := conn.Client()
				if client == nil {
					conn.Close()
					return nil, nil, errors.New("sftpsync: connected without SSH client")
				}
				return client, closeFunc(conn.Close), nil
			case sshconn.PhaseFailed, sshconn.PhaseClosed:
				conn.Close()
				return nil, nil, explainSFTPDialError(target, status, credentials)
			}
			if status.Version != answered {
				answered = status.Version
				if err := answerSFTPSyncPrompt(conn, &catalog, target, status, credentials, acceptFingerprint); err != nil {
					conn.Cancel()
					return nil, nil, err
				}
			}
			select {
			case <-changed:
			case <-conn.Done():
			case <-limit.C:
				conn.Cancel()
				return nil, nil, context.DeadlineExceeded
			case <-ctx.Done():
				conn.Cancel()
				return nil, nil, ctx.Err()
			}
		}
	}
	return dial, target, nil
}

type closeFunc func()

func (fn closeFunc) Close() error {
	fn()
	return nil
}

func answerSFTPSyncPrompt(conn *sshconn.Conn, catalog *hostCatalog, host Host, status sshconn.Status, secrets *agentSecrets, acceptFingerprint string) error {
	switch status.Phase {
	case sshconn.PhaseHostKeyPrompt:
		if !status.HostKey.Changed && acceptFingerprint != "" && status.HostKey.Fingerprint == acceptFingerprint {
			conn.TrustHostKey(true)
			return nil
		}
		conn.RejectHostKey()
		return &sftpsync.HostKeyError{Info: status.HostKey}
	case sshconn.PhasePasswordPrompt:
		if isOTPQuestion(status.Questions) || status.Round > 1 || !isPasswordQuestion(status.Questions, false) ||
			catalog.passwordTOTPSecret(host, status.Endpoint, status.EndpointRole) != "" {
			return sftpsync.ErrUnsupportedAuth
		}
		if status.Attempt > 1 {
			return fmt.Errorf("%w (%s)", cloudsync.ErrUnauthorized, formatEndpoint(status.Endpoint))
		}
		password, _, err := secrets.Get(catalog.passwordSecret(host, status.Endpoint, status.EndpointRole))
		if err != nil {
			return err
		}
		if password == "" {
			return sftpsync.ErrNoCredentials
		}
		conn.SubmitPassword(password)
	case sshconn.PhaseKeyPassphrasePrompt:
		passphrase := ""
		if status.Attempt == 1 && status.IdentityPath != "" {
			var err error
			if passphrase, _, err = secrets.Get(passphraseSecretName(status.IdentityPath)); err != nil {
				secrets.keyErr = err
			}
		}
		if passphrase == "" {
			conn.SkipIdentity()
		} else {
			conn.SubmitKeyPassphrase(passphrase)
		}
	}
	return nil
}

func explainSFTPDialError(host Host, status sshconn.Status, secrets *agentSecrets) error {
	if errors.Is(status.Err, sshconn.ErrHostKeyChanged) {
		return &sftpsync.HostKeyError{Info: status.HostKey}
	}
	if errors.Is(status.Err, sshconn.ErrAuthFailed) {
		if secrets != nil && secrets.keyErr != nil {
			return secrets.keyErr
		}
		return fmt.Errorf("%w (%s)", cloudsync.ErrUnauthorized, host.Label)
	}
	if status.Err != nil {
		return status.Err
	}
	return fmt.Errorf("sftpsync: connection to %s closed", host.Label)
}

// sftpLiveStore returns the cached reusable LiveStore for the active SFTP sync
// configuration, checking the cheap key before taking a full catalog/vault
// snapshot so 3s Stat polling does zero vault decryption on cache hits.
func (state *State) sftpLiveStore() (*sftpsync.LiveStore, error) {
	target, ok := state.resolveSFTPSyncHost(state.sync.sftp.hostID)
	if !ok || !target.isSSH() {
		state.closeSFTPLiveStore()
		return nil, sftpsync.ErrHostMissing
	}
	key := state.sftpSyncLiveKey(target, state.sync.sftp)
	if state.sync.sftpLive != nil && state.sync.sftpLiveKey == key {
		return state.sync.sftpLive, nil
	}
	dial, _, err := state.buildSFTPDialFunc(state.sync.sftp, "")
	if err != nil {
		state.closeSFTPLiveStore()
		return nil, err
	}
	state.closeSFTPLiveStore()
	store, err := sftpsync.NewLiveStore(state.sync.sftp.effectivePath(), dial)
	if err != nil {
		return nil, err
	}
	state.sync.sftpLive = store
	state.sync.sftpLiveKey = key
	return store, nil
}

func (state *State) closeSFTPLiveStore() {
	if state.sync.sftpLive != nil {
		_ = state.sync.sftpLive.Close()
		state.sync.sftpLive = nil
	}
	state.sync.sftpLiveKey = ""
}

// onHostCatalogChanged resets the cached SFTP live connection if the target
// host's connection settings were modified or deleted.
func (state *State) onSFTPSyncHostCatalogChanged() {
	if state.sync.kind != syncSFTP {
		return
	}
	state.sync.rowText = ""
	host, ok := state.resolveSFTPSyncHost(state.sync.sftp.hostID)
	if !ok || !host.isSSH() {
		state.closeSFTPLiveStore()
		state.stopSFTPPoll()
		if state.sync.configured() {
			state.sync.err = state.backupErrorText(sftpsync.ErrHostMissing)
			state.sync.runText = ""
		}
		return
	}
	if state.sync.sftpLive != nil && state.sync.sftpLiveKey != state.sftpSyncLiveKey(host, state.sync.sftp) {
		state.closeSFTPLiveStore()
	}
}

// --- Real-time Stat Polling ----------------------------------------------

func (state *State) stopSFTPPoll() {
	state.sync.sftpPollSeq++
	if state.sync.sftpPollTimer != nil {
		state.sync.sftpPollTimer.Stop()
		state.sync.sftpPollTimer = nil
	}
	if state.sync.sftpPollCancel != nil {
		state.sync.sftpPollCancel()
		state.sync.sftpPollCancel = nil
	}
	state.sync.sftpPolling = false
}

func (state *State) scheduleSFTPPoll() {
	leader := state.syncLeader()
	if leader != state {
		leader.scheduleSFTPPoll()
		return
	}
	if state.closed || state.appAccessBlocked() || state.sync.kind != syncSFTP || !state.sync.configured() || state.sync.manual || state.syncScope.empty() {
		state.stopSFTPPoll()
		return
	}
	interval := state.sync.sftp.pollInterval()
	if interval <= 0 {
		state.stopSFTPPoll()
		return
	}
	if state.sync.sftpPollTimer != nil || state.sync.sftpPolling {
		return
	}
	delay := sftpPollJitter(interval)
	if state.sync.sftpPollFails > 0 {
		delay = sftpPollBackoff(state.sync.sftpPollFails)
	}
	state.armSFTPPollTimer(delay)
}

func (state *State) armSFTPPollTimer(delay time.Duration) {
	if state.sync.sftpPollTimer != nil {
		state.sync.sftpPollTimer.Stop()
	}
	state.sync.sftpPollTimer = time.AfterFunc(delay, func() {
		state.aiPost(func(state *State) {
			state.sync.sftpPollTimer = nil
			state.runSFTPPoll()
		})
	})
}

func sftpPollJitter(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	// Apply ±20% jitter so multiple intranet clients don't Stat in lockstep.
	spread := float64(base) * 0.2
	delta := (rand.Float64()*2 - 1) * spread
	out := time.Duration(float64(base) + delta)
	if out < 500*time.Millisecond {
		return 500 * time.Millisecond
	}
	return out
}

func sftpPollBackoff(fails int) time.Duration {
	if fails <= 0 {
		return sftpPollBackoffBase
	}
	shift := min(fails-1, 5)
	d := sftpPollBackoffBase << shift
	if d > sftpPollBackoffMax {
		return sftpPollBackoffMax
	}
	return d
}

func (state *State) runSFTPPoll() {
	if state.closed || state.appAccessBlocked() || state.sync.kind != syncSFTP || !state.sync.configured() || state.sync.manual || state.syncScope.empty() {
		return
	}
	if state.sync.working || state.sync.sftpPolling {
		state.scheduleSFTPPoll()
		return
	}
	// If vault is locked, wait quietly without prompting.
	if opened := state.secrets.vault; opened == nil || opened.NeedsConversion() || !opened.KeyLoaded() {
		state.sync.waitingForVault = true
		return
	}
	store, err := state.sftpLiveStore()
	if err != nil {
		state.sync.err = state.backupErrorText(err)
		state.sync.runText = ""
		if !syncRetryable(err) {
			return
		}
		state.sync.sftpPollFails++
		state.scheduleSFTPPoll()
		return
	}
	state.sync.sftpPolling = true
	state.sync.sftpPollSeq++
	seq := state.sync.sftpPollSeq
	epoch := state.syncEpoch
	ctx, cancel := context.WithTimeout(context.Background(), sftpStatTimeout)
	state.sync.sftpPollCancel = cancel
	go func() {
		defer cancel()
		st, err := store.Stat(ctx)
		state.aiPost(func(state *State) {
			state.finishSFTPPoll(epoch, seq, st, err)
		})
	}()
}

func (state *State) finishSFTPPoll(epoch uint32, seq uint64, st sftpsync.RemoteStat, err error) {
	if state.closed || state.syncEpoch != epoch || state.sync.sftpPollSeq != seq || state.sync.kind != syncSFTP || state.sync.manual {
		return
	}
	state.sync.sftpPolling = false
	state.sync.sftpPollCancel = nil
	if errors.Is(err, cloudsync.ErrNotFound) {
		if !state.sync.working {
			// The remote backup is absent (first run, or deleted on the server):
			// republish local state so it exists again for every peer. A failing
			// republish keeps its backoff counter so this cannot become a hot loop.
			state.runSync(true)
			return
		}
		state.sync.sftpPollFails = 0
		state.scheduleSFTPPoll()
		return
	}
	if err != nil {
		if !syncRetryable(err) {
			state.sync.err = state.backupErrorText(err)
			state.sync.runText = ""
			return
		}
		state.sync.sftpPollFails++
		state.scheduleSFTPPoll()
		return
	}
	state.sync.sftpPollFails = 0
	if !state.sync.sftpHasStat || st != state.sync.sftpLastStat {
		state.sync.sftpDeepPolls = 0
		state.runSync(true)
		return
	}
	// Standard sshd/NAS servers stamp mtime with second precision, so two
	// equal-length writes within one second can leave Stat unchanged. Fetch the
	// file periodically anyway so such a write is still noticed within about a
	// minute; the embedded server's monotonic mtime makes this redundant there.
	state.sync.sftpDeepPolls++
	if state.sync.sftpDeepPolls >= sftpDeepCheckEvery {
		state.sync.sftpDeepPolls = 0
		state.runSync(true)
		return
	}
	state.scheduleSFTPPoll()
}

// --- SFTP Sync Configuration UI ------------------------------------------

type sftpHostChoice struct {
	choice string
	note   string
	hostID string
}

func (state *State) sftpHostChoices() ([]sftpHostChoice, []string, map[string]string) {
	var items []sftpHostChoice
	choices := make([]string, 0, len(state.hosts))
	notes := make(map[string]string, len(state.hosts))
	seen := make(map[string]int, len(state.hosts))
	for _, host := range state.hosts {
		if !host.isSSH() || host.CatalogID == "" {
			continue
		}
		name := strings.TrimSpace(host.Label)
		if name == "" {
			name = host.Address
		}
		if count := seen[name]; count > 0 {
			name = fmt.Sprintf("%s (%s)", name, host.CatalogID)
		}
		seen[name]++
		port := host.Port
		if port == 0 {
			port = 22
		}
		user := state.login(host)
		note := net.JoinHostPort(host.Address, strconv.Itoa(int(port)))
		if user != "" {
			note = user + "@" + note
		}
		items = append(items, sftpHostChoice{choice: name, note: note, hostID: host.CatalogID})
		choices = append(choices, name)
		notes[name] = note
	}
	return items, choices, notes
}

func resolveSFTPHostChoice(raw string, items []sftpHostChoice) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	for _, item := range items {
		if item.choice == trimmed || item.hostID == trimmed {
			return item.hostID, true
		}
	}
	for _, item := range items {
		if strings.EqualFold(item.choice, trimmed) {
			return item.hostID, true
		}
	}
	return "", false
}

func (state *State) openSFTPConfigure() {
	m := state.messages.Tools
	items, choices, notes := state.sftpHostChoices()
	form := state.openForm(formDialog{
		title: m.SFTPSyncDialogTitle, description: m.SFTPSyncDialogDescription, submit: m.SyncSave,
		submitLabel: func(form *formDialog) string {
			if strings.TrimSpace(form.value(0)) == "" {
				return m.S3Stop
			}
			return m.SyncSave
		},
		run:  func(state *State, form *formDialog) string { return state.runSFTPConfigure(form, items) },
		test: func(state *State, form *formDialog) string { return state.runSFTPFormTest(form, items, "") },
	},
		formField{label: m.SFTPSyncHost, placeholder: m.SFTPSyncHostPlaceholder, choices: choices, choiceNotes: notes},
		formField{label: m.SFTPSyncPort, placeholder: m.SFTPSyncPortPlaceholder},
		formField{label: m.SyncPath, placeholder: sftpsync.DefaultPath},
		formField{label: m.SFTPSyncPollInterval, placeholder: "3"},
		formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true},
	)
	if state.sync.kind == syncSFTP {
		for _, item := range items {
			if item.hostID == state.sync.sftp.hostID {
				form.set(0, item.choice)
				break
			}
		}
		if state.sync.sftp.port > 0 {
			form.set(1, strconv.Itoa(int(state.sync.sftp.port)))
		}
		if state.sync.sftp.path != "" {
			form.set(2, state.sync.sftp.path)
		}
		if state.sync.sftp.pollIntervalSec < 0 {
			form.set(3, "0")
		} else if state.sync.sftp.pollIntervalSec > 0 {
			form.set(3, strconv.Itoa(state.sync.sftp.pollIntervalSec))
		}
	}
}

func parseSFTPFormSettings(form *formDialog, items []sftpHostChoice, m i18n.ToolsMessages) (sftpSyncSettings, bool, string) {
	hostInput := strings.TrimSpace(form.value(0))
	if hostInput == "" {
		return sftpSyncSettings{}, true, ""
	}
	hostID, ok := resolveSFTPHostChoice(hostInput, items)
	if !ok {
		return sftpSyncSettings{}, false, m.SFTPSyncErrHostMissing
	}
	var port uint16
	if portText := strings.TrimSpace(form.value(1)); portText != "" {
		parsed, err := strconv.Atoi(portText)
		if err != nil || parsed < 1 || parsed > 65535 {
			return sftpSyncSettings{}, false, m.SFTPSyncErrPort
		}
		port = uint16(parsed)
	}
	remotePath, err := sftpsync.CleanRemotePath(form.value(2))
	if err != nil {
		return sftpSyncSettings{}, false, m.SyncErrAddress
	}
	if remotePath == sftpsync.DefaultPath {
		remotePath = ""
	}
	pollSec := 0
	if pollText := strings.TrimSpace(form.value(3)); pollText != "" {
		parsed, err := strconv.Atoi(pollText)
		if err != nil || parsed < 0 || (parsed > 0 && (parsed < int(sftpsync.MinPollInterval/time.Second) || parsed > int(sftpsync.MaxPollInterval/time.Second))) {
			return sftpSyncSettings{}, false, m.SFTPSyncErrPollInterval
		}
		if parsed == 0 {
			pollSec = -1
		} else {
			pollSec = parsed
		}
	}
	return sftpSyncSettings{
		hostID:          hostID,
		port:            port,
		path:            remotePath,
		pollIntervalSec: pollSec,
	}, false, ""
}

func (state *State) runSFTPConfigure(form *formDialog, items []sftpHostChoice) string {
	m := state.messages.Tools
	settings, clearing, errText := parseSFTPFormSettings(form, items, m)
	if errText != "" {
		return errText
	}
	if clearing {
		state.clearSync()
		return ""
	}
	backupPassword := form.value(4)
	haveBackup := state.hasSyncSecret(backupPasswordSecret)
	if backupPassword == "" && !haveBackup {
		return m.GistErrBackupPassword
	}
	if backupPassword != "" && len(backupPassword) < backup.MinPasswordLength {
		return m.BackupErrPasswordShort
	}
	if host, ok := state.hostByCatalogID(settings.hostID); !ok || !host.isSSH() {
		return m.SFTPSyncErrHostMissing
	} else if host.InteractiveOnly {
		return m.SFTPSyncErrInteractiveOnly
	}
	if message := state.keepSyncSecrets("", "", backupPassword); message != "" {
		return message
	}
	if state.sync.kind != syncSFTP || state.sync.sftp != settings {
		state.switchSync(syncState{kind: syncSFTP, sftp: settings})
	}
	state.sync.rowText = ""
	state.save()
	state.testSync()
	return ""
}

func (state *State) runSFTPFormTest(form *formDialog, items []sftpHostChoice, acceptFingerprint string) string {
	m := state.messages.Tools
	settings, clearing, errText := parseSFTPFormSettings(form, items, m)
	if errText != "" {
		return errText
	}
	if clearing {
		return m.SFTPSyncErrHostMissing
	}
	if err := state.loadVaultIdentities(); err != nil {
		return state.vaultErrorText(err)
	}
	dial, _, err := state.buildSFTPDialFunc(settings, acceptFingerprint)
	if err != nil {
		return state.backupErrorText(err)
	}
	store, err := sftpsync.NewLiveStore(settings.effectivePath(), dial)
	if err != nil {
		return state.backupErrorText(err)
	}
	serial := state.formSerial
	// Capture form values so if host key confirmation opens a child modal,
	// we can return to the form cleanly after trusting.
	draftValues := [5]string{form.value(0), form.value(1), form.value(2), form.value(3), form.value(4)}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sftpDialTimeout)
		defer cancel()
		defer store.Close()
		err := store.Test(ctx)
		state.aiPost(func(state *State) {
			var hostKeyErr *sftpsync.HostKeyError
			if err != nil && errors.As(err, &hostKeyErr) && !hostKeyErr.Info.Changed && hostKeyErr.Info.Fingerprint != acceptFingerprint {
				if state.modal == modalForm && state.formSerial == serial {
					state.openSFTPHostKeyConfirm(hostKeyErr.Info, draftValues, items)
					return
				}
			}
			state.finishFormTest(serial, err)
		})
	}()
	return ""
}

// openSFTPHostKeyConfirm lets the user verify a first-time SFTP server host key
// fingerprint (e.g. comparing with the peer Motty's SFTP server panel) and
// persist it to known_hosts without needing to open an interactive shell first.
func (state *State) openSFTPHostKeyConfirm(info sshconn.HostKeyInfo, draftValues [5]string, items []sftpHostChoice) {
	m := state.messages.Tools
	state.clearFormTestStatus()
	desc := fmt.Sprintf(m.SFTPSyncTrustDescriptionFmt, info.Address, info.Type, info.Fingerprint)
	reopen := func(state *State, trustedFingerprint string) {
		freshItems, _, _ := state.sftpHostChoices()
		state.openSFTPConfigure()
		for i, v := range draftValues {
			state.form.set(i, v)
		}
		if trustedFingerprint != "" {
			state.form.testRunning = true
			state.status = m.SyncTestRunning
			if errText := state.runSFTPFormTest(&state.form, freshItems, trustedFingerprint); errText != "" {
				state.form.testRunning = false
				state.form.dialogError = errText
			}
		}
	}
	state.openForm(formDialog{
		title:       m.SFTPSyncTrustTitle,
		description: desc,
		submit:      m.SFTPSyncTrustConfirm,
		run: func(state *State, _ *formDialog) string {
			state.aiPost(func(state *State) { reopen(state, info.Fingerprint) })
			return ""
		},
		cancel: func(state *State) {
			state.aiPost(func(state *State) { reopen(state, "") })
		},
	})
}
