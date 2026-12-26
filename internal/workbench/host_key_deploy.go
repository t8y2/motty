package workbench

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/keyidentity"
	"motty/internal/sshconn"
)

// The operation is an explicit user action, never exposed to external agents.
// Only the canonical public line enters the remote shell's stdin.
const hostKeyInstallScript = `set -eu
case "$(uname -s)" in Linux|Darwin|FreeBSD|OpenBSD|NetBSD|DragonFly|SunOS|AIX) ;; *) exit 21 ;; esac
case "${HOME:-}" in /*) ;; *) exit 22 ;; esac
IFS=" " read -r algorithm blob
[ -n "$algorithm" ] && [ -n "$blob" ] || exit 23
umask 077
dir="$HOME/.ssh"
file="$dir/authorized_keys"
lock="$dir/.motty-authorized-keys.lock"
[ ! -L "$dir" ] || exit 24
mkdir -p "$dir"
[ ! -L "$lock" ] || exit 24
# Older versions used a lock directory. Remove an empty leftover so an
# interrupted deployment from that version cannot block this one forever.
if [ -d "$lock" ]; then
    rmdir "$lock" 2>/dev/null || exit 26
fi
# flock releases the lock when the shell dies, so a dropped connection cannot
# leave a lock directory behind. On systems without flock the temp-file swap
# below is still atomic; it just does not serialize concurrent deployments.
if command -v flock >/dev/null 2>&1; then
    exec 9>"$lock"
    flock -x 9
fi
[ ! -L "$file" ] || exit 24
if [ -e "$file" ]; then
    [ -f "$file" ] || exit 24
    # Match key material anywhere on the line to retain restrictions on an
    # existing key. A possible false match is safer than adding unrestricted
    # access. The independent login check still applies before switching.
    if awk -v a="$algorithm" -v b="$blob" '
        /^[[:space:]]*#/ { next }
        { for (i=1;i<NF;i++) if ($i==a && ($(i+1)==b || $(i+1)==b "\r")) found=1 }
        END { exit !found }
    ' "$file"; then
        printf '%s\n' motty-key-already-present
        exit 0
    else
        status=$?
        # awk's ordinary no-match code is 1; establish readability separately.
        [ "$status" -eq 1 ] && [ -r "$file" ] || exit 25
    fi
fi
tmp="$dir/.motty-authorized-keys.$$"
trap 'rm -f "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
if [ -e "$file" ]; then
    cat "$file" > "$tmp" || exit 25
else
    : > "$tmp" || exit 25
fi
if [ -s "$tmp" ]; then
    if [ "$(tail -c 1 "$tmp" | wc -l | tr -d ' ')" -eq 0 ]; then
        printf '\n%s %s\n' "$algorithm" "$blob" >> "$tmp"
    else
        printf '%s %s\n' "$algorithm" "$blob" >> "$tmp"
    fi
else
    printf '%s %s\n' "$algorithm" "$blob" >> "$tmp"
fi
mv "$tmp" "$file" || exit 25
# A file swapped in by mv keeps the temp file's label; relabel like ssh-copy-id.
if command -v restorecon >/dev/null 2>&1; then
    restorecon -F "$dir" "$file" >/dev/null 2>&1 || :
fi
printf '%s\n' motty-key-installed
`

var hostKeyInstallCommand = "sh -c '" + strings.ReplaceAll(hostKeyInstallScript, "'", "'\"'\"'") + "'"

// hostKeyDeployErrorCode is a stable reason the dialog localizes. The detail
// carries the server's own words for the cases an operator should see; code
// never depends on matching those words.
type hostKeyDeployErrorCode string

const (
	hostKeyDeployErrorKeyUnavailable  hostKeyDeployErrorCode = "key-unavailable"
	hostKeyDeployErrorUnsupportedHost hostKeyDeployErrorCode = "unsupported-host"
	hostKeyDeployErrorRoute           hostKeyDeployErrorCode = "route-unsupported"
	hostKeyDeployErrorNotConfirmed    hostKeyDeployErrorCode = "not-confirmed"
	hostKeyDeployErrorCertificate     hostKeyDeployErrorCode = "certificate"
	hostKeyDeployErrorNotVerified     hostKeyDeployErrorCode = "not-verified"
	hostKeyDeployErrorCanceled        hostKeyDeployErrorCode = "canceled"
	hostKeyDeployErrorRemoteAccount   hostKeyDeployErrorCode = "remote-unsupported"
	hostKeyDeployErrorNotRegular      hostKeyDeployErrorCode = "not-regular"
	hostKeyDeployErrorUnwritable      hostKeyDeployErrorCode = "unwritable"
	hostKeyDeployErrorHostChanged     hostKeyDeployErrorCode = "host-changed"
	hostKeyDeployErrorRouteChanged    hostKeyDeployErrorCode = "route-changed"
	hostKeyDeployErrorSave            hostKeyDeployErrorCode = "save-failed"
	hostKeyDeployErrorHostKey         hostKeyDeployErrorCode = "host-key"
	hostKeyDeployErrorAuth            hostKeyDeployErrorCode = "auth-failed"
	hostKeyDeployErrorNoPassword      hostKeyDeployErrorCode = "no-password"
	hostKeyDeployErrorTimeout         hostKeyDeployErrorCode = "timeout"
	hostKeyDeployErrorConnection      hostKeyDeployErrorCode = "connection"
	hostKeyDeployErrorOther           hostKeyDeployErrorCode = "other"
)

// hostKeyDeployFailure carries a reason code through the connection code. Its
// text is only a fallback for logs and for a code this build does not know.
type hostKeyDeployFailure struct {
	code   hostKeyDeployErrorCode
	detail string
}

func (failure *hostKeyDeployFailure) Error() string { return failure.detail }

func hostKeyDeployFailureDetails(err error) (hostKeyDeployErrorCode, string) {
	var failure *hostKeyDeployFailure
	if errors.As(err, &failure) {
		return failure.code, failure.detail
	}
	return hostKeyDeployErrorOther, err.Error()
}

type hostKeyDeployResult struct {
	HostID   uint32
	Imported bool
	Switched bool
	// Error says why the host did not finish. With Imported it is a reason
	// found after the key was written, and the dialog says the key is there.
	Error    hostKeyDeployErrorCode
	Detail   string
	host     Host
	login    string
	route    connectionRoute
	verified bool
}

type hostKeyDeployment struct {
	running     bool
	results     []hostKeyDeployResult
	done        chan hostKeyDeployResult
	ref         string
	fingerprint string
	cancel      context.CancelFunc
	canceled    bool
}

type hostKeyDeployLogin struct {
	password string
	totp     string
}

type hostKeyDeployTask struct {
	host      Host
	config    sshconn.Config
	route     connectionRoute
	logins    map[sshconn.Endpoint]hostKeyDeployLogin
	secrets   passwordReader
	certified bool
}

func (state *State) startHostKeyDeployment(hostIDs []uint32, keyRef string, switchAuth bool) {
	if state.hostKeyDeploy.running || len(hostIDs) == 0 {
		return
	}
	_ = state.loadVaultIdentities()
	deploy := &state.hostKeyDeploy
	*deploy = hostKeyDeployment{}
	var identity identityRecord
	for _, item := range state.identities {
		if item.Path == keyRef && item.Stored {
			identity = item
			break
		}
	}
	// Re-read the selected record in case sync has replaced or removed it
	// since the catalog originally rendered its public metadata.
	var publicLine string
	if state.secrets.vault != nil && sshconn.IsStoredKey(keyRef) && identity.Path != "" && !identity.SecurityKey {
		if record, err := readStoredKeyRecord(state.secrets.vault, keyRef); err == nil {
			if info, err := keyidentity.InspectData(keyRef, []byte(record.Key)); err == nil && !info.SecurityKey && info.Fingerprint == identity.Fingerprint {
				publicLine = info.PublicKey
				identity.Certificate = record.Certificate != ""
			}
		}
	}
	public, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(publicLine))
	if err == nil && public != nil {
		_, cert := public.(*ssh.Certificate)
		if cert || len(options) != 0 || len(strings.TrimSpace(string(rest))) != 0 || ssh.FingerprintSHA256(public) != identity.Fingerprint {
			err = errors.New("invalid stored public key")
		}
	}
	if err != nil || public == nil || !sshconn.IsStoredKey(keyRef) {
		for _, id := range hostIDs {
			deploy.results = append(deploy.results, hostKeyDeployResult{
				HostID: id,
				Error:  hostKeyDeployErrorKeyUnavailable,
				Detail: "The selected SSH key is unavailable.",
			})
		}
		return
	}
	line := ssh.MarshalAuthorizedKey(public)
	notify := state.options.Invalidate
	env := state.connectionEnv(nil)
	// Batch import must not execute a local program configured as a proxy.
	env.ProxyCommandRefused = errors.New("batch import does not run ProxyCommand")
	var tasks []hostKeyDeployTask
	seen := make(map[uint32]bool)
	for _, id := range hostIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		host, ok := state.hostByID(id)
		if !ok || !host.isSSH() || host.probesDisabled() || host.bootTerminal() || host.tunnel || host.CatalogID == "" || host.System == sshconn.SystemWindows {
			deploy.results = append(deploy.results, hostKeyDeployResult{
				HostID: id,
				Error:  hostKeyDeployErrorUnsupportedHost,
				Detail: "Requires an SSH host that supports non-interactive Unix commands.",
			})
			continue
		}
		config, route, valid := state.hostCatalog.sshConfigFor(host, host, env)
		config.NoProbes = true
		if !valid || len(config.Relays) != 0 || (config.Proxy != nil && config.Proxy.Err != nil) {
			deploy.results = append(deploy.results, hostKeyDeployResult{
				HostID: id,
				Error:  hostKeyDeployErrorRoute,
				Detail: "The connection route is unavailable or not supported for batch import.",
			})
			continue
		}
		logins := make(map[sshconn.Endpoint]hostKeyDeployLogin)
		addLogin := func(endpoint sshconn.Endpoint, role sshconn.EndpointRole) {
			key := deploymentEndpoint(endpoint)
			if key != endpoint {
				config.Authentication[key] = config.Authentication[endpoint]
			}
			logins[key] = hostKeyDeployLogin{
				password: state.hostCatalog.passwordSecret(host, endpoint, role),
				totp:     state.hostCatalog.passwordTOTPSecret(host, endpoint, role),
			}
		}
		target := sshconn.Endpoint{Host: config.Host, Port: config.Port, User: config.User}
		addLogin(target, sshconn.EndpointTarget)
		for _, jump := range config.ProxyJumps {
			addLogin(jump, sshconn.EndpointProxyJump)
		}
		tasks = append(tasks, hostKeyDeployTask{host: host, config: config, route: route, logins: logins, secrets: env.Passwords, certified: identity.Certificate})
	}
	if len(tasks) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan hostKeyDeployResult, len(tasks))
	deploy.running, deploy.done, deploy.ref, deploy.fingerprint, deploy.cancel = true, done, keyRef, identity.Fingerprint, cancel
	go func() {
		for _, task := range tasks {
			done <- task.deploy(ctx, line, keyRef, identity.Fingerprint, switchAuth)
			if notify != nil {
				notify()
			}
		}
		close(done)
		if notify != nil {
			notify()
		}
	}()
}

func (task hostKeyDeployTask) deploy(ctx context.Context, public []byte, keyRef, fingerprint string, switchAuth bool) hostKeyDeployResult {
	out := hostKeyDeployResult{HostID: task.host.ID, host: task.host, login: task.config.User, route: task.route}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	first, err := task.connect(ctx, task.config, false)
	if err != nil {
		out.Error, out.Detail = hostKeyDeployFailureDetails(err)
		return out
	}
	defer first.Cancel()
	result, err := first.RunCommandInput(ctx, hostKeyInstallCommand, public, 4096)
	if err != nil {
		out.Error, out.Detail = hostKeyInstallFailure(err), err.Error()
		return out
	}
	marker := strings.TrimSpace(string(result))
	if marker != "motty-key-installed" && marker != "motty-key-already-present" {
		out.Error = hostKeyDeployErrorNotConfirmed
		out.Detail = "The server did not confirm installation in ~/.ssh/authorized_keys."
		return out
	}
	out.Imported = true
	if !switchAuth {
		return out
	}

	if task.certified {
		out.Error = hostKeyDeployErrorCertificate
		out.Detail = "Public key installed. This identity has a certificate attached; automatic switching is not supported."
		return out
	}

	// Open a separate transport. For the target, offer this exact raw key
	// only: no agent, default key, certificate, or password fallback.
	// The first transport may still read its Authentication map, so the
	// verification override goes into a copy.
	config := task.config
	config.Authentication = maps.Clone(config.Authentication)
	if len(config.ProxyJumps) > 0 {
		// Reuse the authenticated jump transport; its TOTP may be one-time.
		config.ProxyJumps = nil
		config.Proxy = nil
		config.TargetDialContext = first.DialProxyJumpContext
	}
	target := sshconn.Endpoint{Host: config.Host, Port: config.Port, User: config.User}
	config.Authentication[deploymentEndpoint(target)] = sshconn.Authentication{
		Methods: sshconn.AuthPublicKey, IdentityFiles: []string{keyRef}, RequirePublicKey: true,
	}
	readKey := config.StoredKey
	config.StoredKey = func(ref string) ([]byte, error) {
		if readKey == nil {
			return nil, &hostKeyDeployFailure{code: hostKeyDeployErrorKeyUnavailable, detail: "stored key is unavailable"}
		}
		private, err := readKey(ref)
		if err != nil || ref != keyRef {
			return private, err
		}
		info, err := keyidentity.InspectData(ref, private)
		if err != nil || info.Fingerprint != fingerprint || info.SecurityKey {
			clear(private)
			return nil, &hostKeyDeployFailure{code: hostKeyDeployErrorKeyUnavailable, detail: "stored key changed during verification"}
		}
		return private, nil
	}
	readCertificate := config.StoredCertificate
	config.StoredCertificate = func(ref string) ([]byte, error) {
		if ref == keyRef || readCertificate == nil {
			return nil, nil
		}
		return readCertificate(ref)
	}
	verified, err := task.connect(ctx, config, true)
	if err != nil {
		out.Error, out.Detail = hostKeyDeployFailureDetails(err)
		return out
	}
	verified.Cancel()
	out.verified = true
	return out
}

// hostKeyInstallFailure names the install script's exit status; anything
// else leaves it unknown whether the key was written.
func hostKeyInstallFailure(err error) hostKeyDeployErrorCode {
	var exit *ssh.ExitError
	if !errors.As(err, &exit) || exit.Signal() != "" {
		return hostKeyDeployErrorNotConfirmed
	}
	switch exit.ExitStatus() {
	case 21, 22:
		return hostKeyDeployErrorRemoteAccount
	case 24:
		return hostKeyDeployErrorNotRegular
	case 25, 26:
		return hostKeyDeployErrorUnwritable
	}
	return hostKeyDeployErrorNotConfirmed
}

// stopped tells the user's Stop apart from the per-host deadline.
func stopped(ctx context.Context) (*sshconn.Conn, error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, &hostKeyDeployFailure{code: hostKeyDeployErrorCanceled, detail: "Canceled."}
	}
	return nil, &hostKeyDeployFailure{code: hostKeyDeployErrorTimeout, detail: "Connection timed out."}
}

func (task hostKeyDeployTask) loginPassword(status sshconn.Status, now time.Time) (string, error) {
	login := task.logins[deploymentEndpoint(status.Endpoint)]
	if status.Attempt > 1 || status.Round > 1 || !isPasswordQuestion(status.Questions, login.totp != "") {
		return "", errors.New("Login requires manual verification or the saved password was refused.")
	}
	if login.password == "" || task.secrets == nil {
		return "", errors.New("No saved login password is available.")
	}
	password, found, err := task.secrets.Get(login.password)
	if err != nil || !found || password == "" {
		return "", errors.New("No saved login password is available.")
	}
	if login.totp == "" {
		return password, nil
	}
	value, found, err := task.secrets.Get(login.totp)
	secret, valid := parsePasswordTOTP(value)
	if err != nil || !found || !valid {
		return "", errors.New("No saved TOTP secret is available for this login.")
	}
	code, err := secret.CodeWithError(now)
	if err != nil {
		return "", errors.New("Could not get a one-time code for this login.")
	}
	return password + code, nil
}

func (task hostKeyDeployTask) connect(ctx context.Context, config sshconn.Config, verify bool) (*sshconn.Conn, error) {
	if ctx.Err() != nil {
		return stopped(ctx)
	}
	ticks := make(chan struct{}, 1)
	config.Notify = func() {
		select {
		case ticks <- struct{}{}:
		default:
		}
	}
	conn := sshconn.Dial(config)
	fail := func(code hostKeyDeployErrorCode, message string) (*sshconn.Conn, error) {
		conn.Cancel()
		return nil, &hostKeyDeployFailure{code: code, detail: message}
	}
	var version uint64
	for {
		if ctx.Err() != nil {
			conn.Cancel()
			return stopped(ctx)
		}
		status := conn.Status()
		if status.Version != version || status.Phase == sshconn.PhaseConnected {
			version = status.Version
			switch status.Phase {
			case sshconn.PhaseConnected:
				if verify && status.Method != "publickey" {
					return fail(hostKeyDeployErrorNotVerified, "The server did not authenticate with the selected public key.")
				}
				return conn, nil
			case sshconn.PhaseHostKeyPrompt:
				return fail(hostKeyDeployErrorHostKey, "Host key is unknown or changed. Verify the fingerprint in a normal connection first.")
			case sshconn.PhasePasswordPrompt:
				if verify && status.EndpointRole == sshconn.EndpointTarget {
					return fail(hostKeyDeployErrorNotVerified, "The server asked for more than the selected public key.")
				}
				password, err := task.loginPassword(status, time.Now())
				if err != nil {
					return fail(hostKeyDeployErrorNoPassword, err.Error())
				}
				conn.SubmitPassword(password)
			case sshconn.PhaseKeyPassphrasePrompt:
				if task.secrets != nil && status.Attempt <= 1 {
					passphrase, ok, err := task.secrets.Get(passphraseSecretName(status.IdentityPath))
					if err == nil && ok && passphrase != "" {
						conn.SubmitKeyPassphrase(passphrase)
						break
					}
				}
				conn.SkipIdentity()
			case sshconn.PhaseFailed, sshconn.PhaseClosed:
				switch {
				case errors.Is(status.Err, sshconn.ErrHostKeyChanged):
					return fail(hostKeyDeployErrorHostKey, "Host key changed. Verify the fingerprint in a normal connection first.")
				case errors.Is(status.Err, sshconn.ErrAuthFailed) && verify && status.EndpointRole == sshconn.EndpointTarget:
					return fail(hostKeyDeployErrorNotVerified, "The server refused the selected public key.")
				case errors.Is(status.Err, sshconn.ErrAuthFailed):
					return fail(hostKeyDeployErrorAuth, "SSH authentication failed.")
				default:
					return fail(hostKeyDeployErrorConnection, "SSH connection could not be established.")
				}
			}
		}
		select {
		case <-ctx.Done():
			conn.Cancel()
			return stopped(ctx)
		case <-ticks:
		}
	}
}

func (state *State) pollHostKeyDeployment() {
	deploy := &state.hostKeyDeploy
	for deploy.running {
		select {
		case result, more := <-deploy.done:
			if !more {
				deploy.cancel()
				deploy.running, deploy.done, deploy.cancel = false, nil, nil
				return
			}
			if result.verified && !deploy.canceled {
				result.Switched, result.Error, result.Detail = state.switchHostAfterKeyVerification(result, deploy.ref, deploy.fingerprint)
			} else if result.verified {
				result.Error = hostKeyDeployErrorCanceled
				result.Detail = "Public key installed, but login settings were kept because the job was canceled."
			}
			deploy.results = append(deploy.results, result)
		default:
			return
		}
	}
}

func (state *State) switchHostAfterKeyVerification(result hostKeyDeployResult, ref, fingerprint string) (bool, hostKeyDeployErrorCode, string) {
	index := state.hostIndex(result.HostID)
	identity, ok := state.hostCatalog.identityForFingerprint(fingerprint)
	if index < 0 || !ok || identity.Path != ref ||
		!reflect.DeepEqual(state.hosts[index], result.host) || state.hostCatalog.login(state.hosts[index]) != result.login {
		return false, hostKeyDeployErrorHostChanged, "Public key installed, but the saved host or key changed during verification. Login settings were kept."
	}
	before := state.hosts[index]
	env := state.connectionEnv(nil)
	env.ProxyCommandRefused = errors.New("batch import does not run ProxyCommand")
	_, route, valid := state.hostCatalog.sshConfigFor(before, before, env)
	if !valid || !reflect.DeepEqual(route, result.route) {
		return false, hostKeyDeployErrorRouteChanged, "Public key installed, but the connection route changed during verification. Login settings were kept."
	}
	after := before
	after.Auth, after.Identity, after.AppendTOTP = authPrivateKey, fingerprint, false
	if before.Auth == after.Auth && before.Identity == after.Identity && before.AppendTOTP == after.AppendTOTP {
		return true, "", ""
	}
	after = state.replaceHost(index, before, after)
	if err := state.saveWithResult(); err != nil {
		if current := state.hostIndex(result.HostID); current >= 0 && reflect.DeepEqual(state.hosts[current], after) {
			state.replaceHost(current, after, before)
		}
		return false, hostKeyDeployErrorSave, "Public key installed and verified, but Motty could not save the login settings."
	}
	state.hostDataChanged()
	return true, "", ""
}

func deploymentEndpoint(e sshconn.Endpoint) sshconn.Endpoint {
	if e.Port == 0 {
		e.Port = 22
	}
	return e
}

func (state *State) cancelHostKeyDeployment() {
	deploy := &state.hostKeyDeploy
	if deploy.cancel != nil {
		deploy.canceled = true
		deploy.cancel()
	}
}
