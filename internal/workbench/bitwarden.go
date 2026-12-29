package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"motty/internal/sshconn"
)

// Bitwarden authentication: a host whose auth is authBitwarden stores no
// password in Motty's own vault. At connect time the password is read from the
// local Bitwarden vault through the `bw` CLI, matched by the endpoint's address
// and login user.
//
// The machine needs `bw` on PATH (npm i -g @bitwarden/cli), a logged-in CLI and
// an unlocked vault. A BW_SESSION in Motty's environment is used once at start;
// a session obtained by `bw unlock` is kept in State and only reaches the bw
// child process's environment, never Motty's own environment.

// bitwardenTimeout bounds one `bw` invocation.
const bitwardenTimeout = 20 * time.Second

// Bound the wait for output pipes inherited by a bw child process (notably bw.cmd).
const bitwardenWaitDelay = time.Second

// bitwardenState is this window's in-memory Bitwarden session and the lookups
// its prompts wait for. The window thread owns it; a worker's result arrives
// through aiPost.
type bitwardenState struct {
	session        string
	envRead        bool
	unlockBusy     bool
	unlockError    string
	unlockCancel   context.CancelFunc
	unlockSession  uint32
	unlockPrompt   uint64
	unlockConn     Connection
	unlockSerial   uint64
	unlockFormOpen bool
	hostTestSerial uint64
	lookups        map[uint32]*bitwardenLookup
}

// bitwardenLookup is one background `bw list items` call for a session prompt.
type bitwardenLookup struct {
	prompt   uint64
	conn     Connection
	done     bool
	password string
	err      error
	cancel   context.CancelFunc
}

// bitwardenURI is one URI as a vault item reports it.
type bitwardenURI struct {
	URI string `json:"uri"`
}

// bitwardenLogin is the login section of a vault item.
type bitwardenLogin struct {
	Username string         `json:"username"`
	Password string         `json:"password"`
	URIs     []bitwardenURI `json:"uris"`
}

// bitwardenItem is the subset of a `bw list items` record this app reads.
type bitwardenItem struct {
	Name  string          `json:"name"`
	Login *bitwardenLogin `json:"login"`
}

var (
	// errBitwardenMissing reports that the bw executable is not on PATH.
	errBitwardenMissing = errors.New("bitwarden: bw not found")
	// errBitwardenQuery reports a bw invocation that failed or printed
	// something other than a JSON listing.
	errBitwardenQuery = errors.New("bitwarden: query failed")
	// errBitwardenLocked reports that the vault is locked and cannot answer
	// without the master password: the caller may ask the user for it.
	errBitwardenLocked = errors.New("bitwarden: locked")
)

// bitwardenEnv returns base with name set to value, dropping any inherited
// entry of the same name. The session key reaches the bw child process only.
func bitwardenEnv(base []string, name, value string) []string {
	env := make([]string, 0, len(base)+1)
	for _, entry := range base {
		if strings.HasPrefix(entry, name+"=") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, name+"="+value)
}

// bitwardenCommandDetail is the one-line reason a bw invocation failed.
func bitwardenCommandDetail(err error, stderr string) string {
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = err.Error()
	}
	if line, _, found := strings.Cut(detail, "\n"); found {
		detail = line
	}
	return detail
}

// bitwardenListItems runs `bw --nointeraction list items` with the session in
// the child's environment and returns its stdout. It is a variable so tests
// can substitute a canned listing instead of starting the real CLI. It blocks:
// callers run it on a goroutine, never on the window thread.
var bitwardenListItems = func(ctx context.Context, session string) ([]byte, error) {
	if _, err := exec.LookPath("bw"); err != nil {
		return nil, fmt.Errorf("%w: %v", errBitwardenMissing, err)
	}
	command := bitwardenCommand(ctx, "--nointeraction", "list", "items")
	command.Stdin = nil
	command.Env = bitwardenEnv(os.Environ(), "BW_SESSION", session)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		detail := bitwardenCommandDetail(err, stderr.String())
		if strings.Contains(strings.ToLower(detail), "vault is locked") {
			return nil, errBitwardenLocked
		}
		return nil, fmt.Errorf("%w: %s", errBitwardenQuery, detail)
	}
	return stdout.Bytes(), nil
}

// bitwardenCommand keeps a bw.cmd child from holding its output pipes open.
func bitwardenCommand(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "bw", args...)
	hideBitwardenWindow(command)
	command.WaitDelay = bitwardenWaitDelay
	return command
}

// bitwardenURIAddress returns the hostname a stored URI points at, lowercased.
// A scheme-less value (`36.133.111.3`, or `host:9500/path`) is accepted as an
// address too: entries in the vault are written both ways.
func bitwardenURIAddress(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Hostname() != "" {
		return strings.ToLower(parsed.Hostname())
	}
	if parsed, err := url.Parse("//" + trimmed); err == nil && parsed.Hostname() != "" {
		return strings.ToLower(parsed.Hostname())
	}
	return ""
}

// bitwardenMatches returns the login items a connection to host as user may
// use: the item's URI hostname equals the address, it carries a password, and
// its username equals the login user or is empty (a machine's only credential).
func bitwardenMatches(items []bitwardenItem, host, user string) []bitwardenItem {
	address := strings.ToLower(strings.TrimSpace(host))
	wantedUser := strings.ToLower(strings.TrimSpace(user))
	var matches []bitwardenItem
	for _, item := range items {
		if item.Login == nil || item.Login.Password == "" {
			continue
		}
		atAddress := false
		for _, entry := range item.Login.URIs {
			if bitwardenURIAddress(entry.URI) == address {
				atAddress = true
				break
			}
		}
		if !atAddress {
			continue
		}
		if wantedUser != "" {
			name := strings.ToLower(strings.TrimSpace(item.Login.Username))
			if name != "" && name != wantedUser {
				continue
			}
		}
		matches = append(matches, item)
	}
	return matches
}

// bitwardenSessionKey is the BW_SESSION this window's bw calls use: the one
// `bw unlock` returned, else a BW_SESSION inherited from the environment at the
// first look. Calling it on the window thread only.
func (state *State) bitwardenSessionKey() string {
	if !state.bitwarden.envRead {
		state.bitwarden.envRead = true
		if state.bitwarden.session == "" {
			state.bitwarden.session = strings.TrimSpace(os.Getenv("BW_SESSION"))
		}
	}
	return state.bitwarden.session
}

// bitwardenListError turns a failed bw invocation into the message shown to
// the user.
func (state *State) bitwardenListError(err error) error {
	switch {
	case errors.Is(err, errBitwardenLocked):
		return errBitwardenLocked
	case errors.Is(err, errBitwardenMissing):
		return errors.New(state.messages.BitwardenMissing)
	default:
		return fmt.Errorf(state.messages.BitwardenQueryFailedFmt, err.Error())
	}
}

// bitwardenPasswordFromList interprets the JSON `bw list items` printed.
func (state *State) bitwardenPasswordFromList(raw []byte, host, user string) (string, error) {
	var items []bitwardenItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return "", fmt.Errorf(state.messages.BitwardenQueryFailedFmt, err.Error())
	}
	matches := bitwardenMatches(items, host, user)
	who := strings.TrimSpace(host)
	if name := strings.TrimSpace(user); name != "" {
		who = name + "@" + who
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf(state.messages.BitwardenNoItemFmt, who)
	case 1:
		return matches[0].Login.Password, nil
	default:
		names := make([]string, 0, len(matches))
		for _, item := range matches {
			names = append(names, fmt.Sprintf("%s [%s]", item.Name, item.Login.Username))
		}
		return "", fmt.Errorf(state.messages.BitwardenAmbiguousFmt, who, strings.Join(names, ", "))
	}
}

// bitwardenPassword reads the password for one endpoint from the Bitwarden
// vault through the bw CLI. The returned password is never logged or stored.
// It blocks: the window thread uses startBitwardenLookup instead.
func (state *State) bitwardenPassword(host, user string) (string, error) {
	session := state.bitwardenSessionKey()
	if session == "" {
		return "", errBitwardenLocked
	}
	ctx, cancel := context.WithTimeout(context.Background(), bitwardenTimeout)
	defer cancel()
	raw, err := bitwardenListItems(ctx, session)
	if err != nil {
		return "", state.bitwardenListError(err)
	}
	return state.bitwardenPasswordFromList(raw, host, user)
}

// startBitwardenLookup runs `bw list items` on a goroutine and returns at
// once: the window thread must never wait on the CLI. finishBitwardenLookup
// stores the result for the next autofill of the same prompt.
func (state *State) startBitwardenLookup(session *Session) {
	if state.bitwarden.lookups == nil {
		state.bitwarden.lookups = make(map[uint32]*bitwardenLookup)
	}
	if old := state.bitwarden.lookups[session.ID]; old != nil && old.cancel != nil {
		old.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), bitwardenTimeout)
	lookup := &bitwardenLookup{prompt: session.prompt, conn: session.conn, cancel: cancel}
	state.bitwarden.lookups[session.ID] = lookup
	host, user := session.endpoint.Host, session.endpoint.User
	key := state.bitwardenSessionKey()
	id := session.ID
	go func() {
		defer cancel()
		raw, err := bitwardenListItems(ctx, key)
		state.aiPost(func(state *State) {
			state.finishBitwardenLookup(id, lookup, raw, err, host, user)
		})
	}()
}

// finishBitwardenLookup applies a background lookup's result on the window
// thread. A lookup its prompt no longer waits for is dropped: a cancelled
// connection, a newer prompt or a newer lookup makes the old result stale.
func (state *State) finishBitwardenLookup(id uint32, lookup *bitwardenLookup, raw []byte, err error, host, user string) {
	if state.bitwarden.lookups[id] != lookup || lookup.done {
		return
	}
	if lookup.cancel != nil {
		lookup.cancel()
		lookup.cancel = nil
	}
	session := state.bitwardenSessionByID(id)
	if session == nil || session.conn != lookup.conn || lookup.prompt != session.prompt || promptKey(session.phase, session.prompt) == 0 ||
		session.answered == promptKey(session.phase, session.prompt) {
		delete(state.bitwarden.lookups, id)
		state.showNextPrompt()
		return
	}
	lookup.done = true
	if err != nil {
		lookup.err = state.bitwardenListError(err)
	} else {
		lookup.password, lookup.err = state.bitwardenPasswordFromList(raw, host, user)
	}
	state.showNextPrompt()
}

// bitwardenSessionByID finds the connection session a posted result is for.
func (state *State) bitwardenSessionByID(id uint32) *Session {
	for session := range state.connectionSessions() {
		if session.ID == id {
			return session
		}
	}
	return nil
}

// stopBitwardenLookup cancels and forgets the lookup of a session whose
// connection is gone or whose prompt was abandoned.
func (state *State) stopBitwardenLookup(id uint32) {
	if lookup := state.bitwarden.lookups[id]; lookup != nil {
		if lookup.cancel != nil {
			lookup.cancel()
			lookup.cancel = nil
		}
		delete(state.bitwarden.lookups, id)
	}
}

// closeBitwardenSession drops all work and the unlock form for a connection
// that has gone away; another connection's dialog is never touched.
func (state *State) closeBitwardenSession(id uint32) {
	state.stopBitwardenLookup(id)
	if state.bitwarden.unlockSession == id {
		state.stopBitwardenUnlock()
	}
	if state.modalSession == id && state.modal == modalForm && state.bitwarden.unlockFormOpen {
		state.closeModal()
	}
}

// startHostTestBitwardenLookup answers the Test connection password prompt of
// a Bitwarden host from the vault, on a goroutine: the test asks nobody
// anything, so a locked vault only ends it as unverified. A result is applied
// only to the same host test and connection that started the lookup.
func (state *State) startHostTestBitwardenLookup(status sshconn.Status) {
	if state.bitwardenSessionKey() == "" {
		state.hostTest.finish(hostTestReachable, state.messages.BitwardenLocked)
		return
	}
	state.bitwarden.hostTestSerial++
	serial := state.bitwarden.hostTestSerial
	conn := state.hostTest.conn
	key := state.bitwardenSessionKey()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), bitwardenTimeout)
		defer cancel()
		raw, err := bitwardenListItems(ctx, key)
		state.aiPost(func(state *State) {
			if state.bitwarden.hostTestSerial != serial || state.hostTest.outcome != hostTestRunning || state.hostTest.conn != conn {
				return
			}
			state.finishHostTestBitwarden(status, raw, err)
		})
	}()
}

// finishHostTestBitwarden applies a host test's Bitwarden lookup result on the
// window thread and submits the password it found.
func (state *State) finishHostTestBitwarden(status sshconn.Status, raw []byte, err error) {
	test := &state.hostTest
	if err != nil {
		message := state.bitwardenListError(err).Error()
		if errors.Is(err, errBitwardenLocked) {
			message = state.messages.BitwardenLocked
		}
		test.finish(hostTestReachable, message)
		return
	}
	password, perr := state.bitwardenPasswordFromList(raw, status.Endpoint.Host, status.Endpoint.User)
	if perr != nil {
		test.finish(hostTestReachable, perr.Error())
		return
	}
	name := state.hostCatalog.passwordTOTPSecret(test.draft, status.Endpoint, status.EndpointRole)
	state.submitHostTestPassword(status, password, name)
}

// bitwardenAuth reports whether the host entry that governs the endpoint being
// prompted takes its password from Bitwarden: the target itself, or the saved
// jump host for a hop.
func (state *State) bitwardenAuth(session *Session) bool {
	if session.role == sshconn.EndpointTarget {
		return session.host.Auth == authBitwarden
	}
	// The jump chain frozen at dial time is the policy this connection is
	// authenticating under: looking the endpoint up again would miss a jump
	// whose login is the system user, or pick the wrong host for a duplicate
	// endpoint.
	// sshConfigFor writes config.Authentication from outer to inner, so for a
	// duplicate endpoint the innermost (last matching) policy is the one in force.
	for index := len(session.jumpPolicies) - 1; index >= 0; index-- {
		policy := session.jumpPolicies[index]
		if policy.endpoint == session.endpoint {
			return policy.auth == authBitwarden
		}
	}
	return false
}

// bitwardenUnlockEnv names the child-process variable that carries the master
// password to `bw unlock`: it never appears on a command line.
const bitwardenUnlockEnv = "MOTTY_BW_MASTER_PASSWORD"

// bitwardenUnlockCLI runs `bw unlock --passwordenv ... --raw` and returns the
// session key. The password travels in the child-process environment only.
// It blocks: callers run it on a goroutine, never on the window thread.
var bitwardenUnlockCLI = func(ctx context.Context, masterPassword string) (string, error) {
	command := bitwardenCommand(ctx, "--nointeraction", "unlock", "--passwordenv", bitwardenUnlockEnv, "--raw")
	command.Stdin = nil
	command.Env = bitwardenEnv(os.Environ(), bitwardenUnlockEnv, masterPassword)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errBitwardenMissing
		}
		return "", errors.New(bitwardenCommandDetail(err, stderr.String()))
	}
	session := strings.TrimSpace(stdout.String())
	if session == "" {
		return "", errors.New("no session key")
	}
	return session, nil
}

// bitwardenUnlockError turns a failed unlock into the message shown in the
// unlock form.
func (state *State) bitwardenUnlockError(err error) string {
	if errors.Is(err, errBitwardenMissing) {
		return state.messages.BitwardenMissing
	}
	return fmt.Sprintf(state.messages.BitwardenUnlockFailedFmt, err.Error())
}

// startBitwardenUnlock runs `bw unlock` on a goroutine and returns at once.
// The result comes back through aiPost, where the session key is put in State
// (never os.Setenv) and the waiting connection continues.
func (state *State) startBitwardenUnlock(session *Session, masterPassword string) {
	state.bitwarden.unlockBusy = true
	state.bitwarden.unlockError = ""
	if session != nil {
		state.bitwarden.unlockSession = session.ID
		state.bitwarden.unlockPrompt = session.prompt
		state.bitwarden.unlockConn = session.conn
	}
	ctx, cancel := context.WithTimeout(context.Background(), bitwardenTimeout)
	state.bitwarden.unlockCancel = cancel
	state.bitwarden.unlockSerial++
	serial := state.bitwarden.unlockSerial
	go func() {
		defer cancel()
		session, err := bitwardenUnlockCLI(ctx, masterPassword)
		state.aiPost(func(state *State) {
			if state.bitwarden.unlockSerial != serial {
				return // a cancelled or superseded unlock's late result
			}
			applies := state.bitwardenUnlockApplies()
			state.bitwarden.unlockCancel = nil
			state.bitwarden.unlockBusy = false
			state.bitwarden.unlockSession = 0
			state.bitwarden.unlockPrompt = 0
			state.bitwarden.unlockConn = nil
			if !applies {
				state.showNextPrompt() // the original connection or prompt is no longer waiting
				return
			}
			if err != nil {
				state.bitwarden.unlockError = state.bitwardenUnlockError(err)
				state.showNextPrompt()
				return
			}
			state.bitwarden.session = session
			state.showNextPrompt()
		})
	}()
}

// stopBitwardenUnlock cancels an unlock in flight when its prompt or
// connection is gone.
func (state *State) stopBitwardenUnlock() {
	if state.bitwarden.unlockCancel != nil {
		state.bitwarden.unlockCancel()
		state.bitwarden.unlockCancel = nil
	}
	state.bitwarden.unlockSerial++
	state.bitwarden.unlockBusy = false
	state.bitwarden.unlockSession = 0
	state.bitwarden.unlockPrompt = 0
	state.bitwarden.unlockConn = nil
}

// bitwardenUnlockApplies reports that the connection and prompt the unlock
// was started for is still waiting.
func (state *State) bitwardenUnlockApplies() bool {
	session := state.bitwardenSessionByID(state.bitwarden.unlockSession)
	if session == nil || session.conn != state.bitwarden.unlockConn || session.prompt != state.bitwarden.unlockPrompt {
		return false
	}
	key := promptKey(session.phase, session.prompt)
	return key != 0 && session.answered != key
}

// openBitwardenUnlockForm asks for the Bitwarden master password when a host
// needs a password from the vault and this window has no unlocked session.
// A successful unlock continues the connection that was waiting. Cancelling
// the form cancels the waiting connection, as the password dialog does, so
// the same prompt is not asked again.
func (state *State) openBitwardenUnlockForm(session *Session) *formDialog {
	id, conn := session.ID, session.conn
	find := func(state *State) *Session {
		current := state.bitwardenSessionByID(id)
		if current == nil || current.conn != conn {
			state.closeBitwardenSession(id)
			return nil
		}
		return current
	}
	message := state.bitwarden.unlockError
	state.bitwarden.unlockError = ""
	var validationMessage string
	form := state.openForm(formDialog{
		refreshLabels: func(form *formDialog) {
			m := &state.messages
			form.title, form.description, form.submit = m.BitwardenUnlockTitle, m.BitwardenUnlockDescription, m.BitwardenUnlockSubmit
			form.fields[0].label = m.BitwardenMasterPassword
			// Leave diagnostics from a previous unlock attempt untouched.
			if validationMessage != "" && form.dialogError == validationMessage {
				validationMessage = m.BitwardenUnlockRequired
				form.dialogError = validationMessage
			}
		},
		cancel: func(state *State) {
			state.stopBitwardenLookup(id)
			if session := find(state); session != nil {
				if conn != nil {
					conn.Cancel()
					state.answered(session)
				} else {
					state.closeModal()
				}
			}
		},
		run: func(state *State, form *formDialog) string {
			session := find(state)
			if session == nil {
				return ""
			}
			password := form.value(0)
			if password == "" {
				validationMessage = state.messages.BitwardenUnlockRequired
				return validationMessage
			}
			state.startBitwardenUnlock(session, password)
			return ""
		},
	}, formField{secure: true})
	form.refreshLabels(form)
	form.dialogError = message
	state.bitwarden.unlockFormOpen = true
	return form
}
