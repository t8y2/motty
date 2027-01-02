package sshconn

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"motty/internal/keyidentity"
	"motty/internal/ppk"
)

// defaultIdentities are the private keys OpenSSH tries without configuration.
var defaultIdentities = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// authMethods builds the client's authentication order: keys first, then the
// account password through keyboard-interactive and password. Prompts for the
// password block the connection goroutine and show up as Status.
func (conn *Conn) authMethods(host string, authentication Authentication, capture *fileAuthCapture) ([]ssh.AuthMethod, *interactiveAuth) {
	methods := authentication.Methods
	if methods == 0 {
		methods = AuthAll
	}
	auth := make([]ssh.AuthMethod, 0, 3)
	var priorMethods []string
	var interactive *interactiveAuth
	if methods&AuthKerberos != 0 && KerberosAvailable {
		auth = append(auth, conn.kerberosAuth(host))
		priorMethods = append(priorMethods, "gssapi-with-mic")
	}
	if methods&AuthPublicKey != 0 {
		auth = append(auth, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			signers, err := conn.publicKeySigners(authentication)
			if err != nil {
				return nil, err
			}
			return wrapTrackedSigners(signers, capture), nil
		}))
		priorMethods = append(priorMethods, "publickey")
	}
	if methods&AuthKeyboardInteractive != 0 {
		interactive = &interactiveAuth{conn: conn, priorMethods: priorMethods, capture: capture}
		auth = append(auth, interactive.nextMethod())
	}
	if methods&AuthPassword != 0 {
		auth = append(auth, ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
			pw, reusable, err := conn.passwordPrompt()
			if err == nil {
				capture.recordPassword(pw, reusable)
			}
			return pw, err
		}), maxPasswordAttempts))
	}
	return auth, interactive
}

// requirePublicKey lets the usual method order continue only while publickey
// can still be tried, or after it has succeeded as the first authentication
// factor. Signing a key alone does not prove the server accepted it.
func requirePublicKey(auth *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
	if slices.Contains(auth.PartialSuccessMethods, "publickey") {
		return nil, nil
	}
	if slices.Contains(auth.TriedMethods, "publickey") || !slices.Contains(auth.AllowedMethods, "publickey") {
		return nil, fmt.Errorf("%w: public key authentication did not succeed", ErrAuthFailed)
	}
	return nil, nil
}

// publicKeySigners runs only after the server's host key is accepted. That
// ordering ensures the app never asks for a private-key passphrase on behalf
// of an untrusted endpoint.
func (conn *Conn) publicKeySigners(authentication Authentication) ([]ssh.Signer, error) {
	conn.method("publickey")
	var agents []ssh.Signer
	var skipped []string
	if authentication.Agent {
		agentSigners, err := conn.agentSigners()
		if err == nil {
			agents = append(agents, agentSigners...)
		} else if conn.config.AgentAddress != "" {
			// The user pointed at this agent, and its address is what a
			// warning about the unreachable socket is worth printing.
			skipped = append(skipped, fmt.Sprintf("ssh-agent (%v)", err))
		}
		agentErr := conn.agentFailure(authentication, agentSigners, err)
		conn.update(func(status *Status) { status.AgentErr = agentErr })
	}
	if !authentication.Agent && conn.config.SecurityKeyAgent == nil && conn.hasSecurityKeyIdentity(authentication) {
		// A security key can only sign through an agent. Ask the default
		// agent even when the host's policy did not offer agent auth, so a key
		// the user already loaded can be used without preparing another one.
		if agentSigners, err := conn.agentSigners(); err == nil {
			agents = append(agents, agentSigners...)
		}
	}
	agents = conn.wrapSecurityKeySigners(agents)
	signers, loadSkipped, err := conn.loadIdentities(authentication, agents, authentication.Agent)
	if err != nil {
		return nil, err
	}
	skipped = append(skipped, loadSkipped...)
	if len(skipped) > 0 {
		conn.update(func(status *Status) { status.Skipped = append(status.Skipped, skipped...) })
	}
	return signers, nil
}

// agentFailure is why the agent supplied a login no key, or nil when it did.
// An endpoint that offers only the agent's keys, or whose agent the user named,
// depends on it: a refused login then belongs to the agent, not to the server
// that was never offered anything. A host that also takes a password or a key
// file logs in on a machine without an agent, which is the ordinary case, so it
// hears nothing.
func (conn *Conn) agentFailure(authentication Authentication, signers []ssh.Signer, err error) error {
	if authentication.Methods != AuthPublicKey && conn.config.AgentAddress == "" {
		return nil
	}
	switch {
	case err != nil:
		return err
	case len(signers) == 0:
		return errAgentWithoutKeys
	}
	return nil
}

// errAgentWithoutKeys is the state of an agent that answered and holds
// nothing, as a password manager's does while its vault is locked.
var errAgentWithoutKeys = errors.New("the ssh-agent holds no keys")

// identityFiles is the identity list one endpoint tries, in order: the
// configured files, or the default OpenSSH names when none were configured,
// followed by the additional ones.
func identityFiles(authentication Authentication) []string {
	paths := authentication.IdentityFiles
	if paths == nil {
		paths = DefaultIdentityFiles()
	}
	return append(append([]string(nil), paths...), authentication.AdditionalIdentityFiles...)
}

// DefaultIdentityFiles returns the conventional local OpenSSH key paths.
func DefaultIdentityFiles() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	paths := make([]string, 0, len(defaultIdentities))
	for _, name := range defaultIdentities {
		paths = append(paths, filepath.Join(home, ".ssh", name))
	}
	return paths
}

// hasSecurityKeyIdentity reports whether one of the endpoint's identities is a
// hardware security key. Its public half is readable without the device.
func (conn *Conn) hasSecurityKeyIdentity(authentication Authentication) bool {
	for _, path := range identityFiles(authentication) {
		if path == "none" {
			continue
		}
		if keyidentity.IsSecurityKey(conn.identityPublicKey(path)) {
			return true
		}
	}
	return false
}

// pendingSecurityKeySigner offers a security key to the server before the
// device is involved. The server probes the public key first; only a key it
// accepts is signed with, so the agent is prepared when Sign runs, not for
// every key in the list.
type pendingSecurityKeySigner struct {
	conn   *Conn
	path   string
	public ssh.PublicKey

	mu       sync.Mutex
	resolved ssh.Signer
	err      error
}

func (signer *pendingSecurityKeySigner) PublicKey() ssh.PublicKey { return signer.public }

func (signer *pendingSecurityKeySigner) Algorithms() []string {
	return []string{signer.public.Type()}
}

func (signer *pendingSecurityKeySigner) resolve() (ssh.Signer, error) {
	signer.mu.Lock()
	defer signer.mu.Unlock()
	if signer.resolved != nil || signer.err != nil {
		return signer.resolved, signer.err
	}
	signer.resolved, signer.err = signer.conn.securityKeyAgentSigner(signer.path, signer.public)
	if signer.err != nil {
		path, err := signer.path, signer.err
		signer.conn.update(func(status *Status) {
			status.Skipped = append(status.Skipped, fmt.Sprintf("%s (%v)", path, err))
		})
	}
	return signer.resolved, signer.err
}

func (signer *pendingSecurityKeySigner) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	resolved, err := signer.resolve()
	if err != nil {
		return nil, err
	}
	return resolved.Sign(rand, data)
}

func (signer *pendingSecurityKeySigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	resolved, err := signer.resolve()
	if err != nil {
		return nil, err
	}
	if algorithmSigner, ok := resolved.(ssh.AlgorithmSigner); ok {
		return algorithmSigner.SignWithAlgorithm(rand, data, algorithm)
	}
	return resolved.Sign(rand, data)
}

// securityKeyAgentSigner prepares the agent that can hold the key and returns
// its signer. When preparation fails, a key already in the default agent still
// works.
func (conn *Conn) securityKeyAgentSigner(path string, public ssh.PublicKey) (ssh.Signer, error) {
	var preparedErr error
	if conn.config.SecurityKeyAgent != nil {
		address, release, err := conn.config.SecurityKeyAgent(SecurityKeyRequest{Path: path, PublicKey: public})
		switch {
		case err != nil:
			preparedErr = err
		case address == "":
			if release != nil {
				release()
			}
		default:
			if release != nil {
				conn.addCloser(closerFunc(release))
			}
			signer, err := conn.agentSignerAt(address, public)
			if err == nil {
				return signer, nil
			}
			preparedErr = err
		}
	}
	signer, err := conn.defaultAgentSigner(public)
	if err == nil {
		return signer, nil
	}
	if preparedErr != nil {
		return nil, preparedErr
	}
	return nil, fmt.Errorf("security key %s is not available through ssh-agent", ssh.FingerprintSHA256(public))
}

// agentSignerAt reads the signer for one key from an agent at address.
func (conn *Conn) agentSignerAt(address string, public ssh.PublicKey) (ssh.Signer, error) {
	link, err := dialAgent(address)
	if err != nil {
		return nil, agentUnreachable(address, err)
	}
	conn.addCloser(link)
	signers, err := agent.NewClient(link).Signers()
	if err != nil {
		return nil, err
	}
	for _, signer := range signers {
		if bytes.Equal(signer.PublicKey().Marshal(), public.Marshal()) {
			return conn.wrapSecurityKeySigners([]ssh.Signer{signer})[0], nil
		}
	}
	return nil, errors.New("the prepared ssh-agent does not offer the key")
}

// defaultAgentSigner reads the signer for one key from the connection's own
// agent, without preparing anything.
func (conn *Conn) defaultAgentSigner(public ssh.PublicKey) (ssh.Signer, error) {
	signers, err := conn.agentSigners()
	if err != nil {
		return nil, err
	}
	for _, signer := range signers {
		if bytes.Equal(signer.PublicKey().Marshal(), public.Marshal()) {
			return conn.wrapSecurityKeySigners([]ssh.Signer{signer})[0], nil
		}
	}
	return nil, errors.New("the ssh-agent does not offer the key")
}

// wrapSecurityKeySigners makes the wait for a hardware key visible in the
// connection status: the agent's signature call blocks until the user touches
// the device.
func (conn *Conn) wrapSecurityKeySigners(signers []ssh.Signer) []ssh.Signer {
	wrapped := make([]ssh.Signer, len(signers))
	for index, signer := range signers {
		if keyidentity.IsSecurityKey(signer.PublicKey()) {
			wrapped[index] = &securityKeySigner{Signer: signer, conn: conn}
			continue
		}
		wrapped[index] = signer
	}
	return wrapped
}

// securityKeySigner reports the device wait around the agent's blocking sign.
type securityKeySigner struct {
	ssh.Signer
	conn *Conn
}

func (signer *securityKeySigner) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	signer.conn.update(func(status *Status) { status.SecurityKey = true })
	signature, err := signer.Signer.Sign(rand, data)
	signer.conn.update(func(status *Status) { status.SecurityKey = false })
	return signature, err
}

func (signer *securityKeySigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	algorithmSigner, ok := signer.Signer.(ssh.AlgorithmSigner)
	if !ok {
		return signer.Sign(rand, data)
	}
	signer.conn.update(func(status *Status) { status.SecurityKey = true })
	signature, err := algorithmSigner.SignWithAlgorithm(rand, data, algorithm)
	signer.conn.update(func(status *Status) { status.SecurityKey = false })
	return signature, err
}

func (signer *securityKeySigner) Algorithms() []string {
	if multi, ok := signer.Signer.(ssh.MultiAlgorithmSigner); ok {
		return multi.Algorithms()
	}
	return []string{signer.Signer.PublicKey().Type()}
}

// closerFunc adapts a release callback to io.Closer.
type closerFunc func()

func (release closerFunc) Close() error {
	release()
	return nil
}

// method remembers the authentication method being tried; the one tried last
// is the one that succeeded, since methods stop at the first success.
func (conn *Conn) method(name string) {
	conn.mu.Lock()
	conn.lastMethod = name
	conn.mu.Unlock()
}

// passwordPrompt asks the user for the account password.
func (conn *Conn) passwordPrompt() (string, bool, error) {
	conn.method("password")
	attempt, err := conn.nextAttempt()
	if err != nil {
		return "", false, err
	}
	return conn.askPassword(attempt, conn.nextExchange(), "")
}

// maxQuestions bounds one keyboard-interactive round. A server that asks more
// than this is asking for an SSO-style conversation the application cannot
// present, and a dialog with that many fields could not be used.
const maxQuestions = 8

// maxInteractiveRounds bounds the total number of challenge rounds (both
// question rounds and notification-only rounds) inside a single
// keyboard-interactive exchange. A forced password change with policy retries
// needs several rounds within one authentication attempt, while a cap keeps a
// misbehaving server from prompting or sending notices forever.
const maxInteractiveRounds = 16

// maxInteractiveNotices and maxInteractiveNoticeBytes bound consecutive
// zero-question notification rounds buffered before the next question round.
const (
	maxInteractiveNotices     = 8
	maxInteractiveNoticeBytes = 4 << 10
)

// interactiveAuth tracks one handshake's keyboard-interactive exchanges so that
// multiple rounds inside a single exchange (such as a PAM forced password
// change) share one Attempt and advance Round, while retries after
// SSH_MSG_USERAUTH_FAILURE advance Attempt up to maxPasswordAttempts.
type interactiveAuth struct {
	conn           *Conn
	capture        *fileAuthCapture
	priorMethods   []string
	asked          bool
	reopen         bool
	exchangeRounds int
	questionRounds int
	attempt        int
	notices        []string
	noticeCount    int
	noticeBytes    int
	abortErr       error
	prevTried      int
	prevPartial    int
	exchange       int
}

func (a *interactiveAuth) reset() {
	a.asked = false
	a.exchangeRounds = 0
	a.questionRounds = 0
	a.attempt = 0
	a.notices = nil
	a.noticeCount = 0
	a.noticeBytes = 0
}

func (a *interactiveAuth) nextMethod() ssh.AuthMethod {
	a.reset()
	a.exchange = a.conn.nextExchange()
	return ssh.KeyboardInteractive(a.challenge)
}

func (a *interactiveAuth) hasPriorMethod(ctx *ssh.ClientAuthContext) bool {
	for _, method := range a.priorMethods {
		if !slices.Contains(ctx.TriedMethods, method) && slices.Contains(ctx.AllowedMethods, method) {
			return true
		}
	}
	return false
}

func (a *interactiveAuth) next(ctx *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
	if a == nil {
		return nil, nil
	}
	newTried := len(ctx.TriedMethods) > a.prevTried
	newPartial := len(ctx.PartialSuccessMethods) > a.prevPartial
	a.prevTried = len(ctx.TriedMethods)
	a.prevPartial = len(ctx.PartialSuccessMethods)

	if a.abortErr != nil {
		return nil, a.abortErr
	}
	if a.conn.ctx.Err() != nil {
		return nil, ErrCanceled
	}
	if newPartial {
		a.reset()
		a.conn.resetAttempts()
		a.reopen = true
	} else if newTried && ctx.TriedMethods[len(ctx.TriedMethods)-1] == "keyboard-interactive" {
		asked := a.asked
		a.reset()
		a.reopen = false
		if asked && slices.Contains(ctx.AllowedMethods, "keyboard-interactive") && a.conn.canRetryAttempt() {
			return a.nextMethod(), nil
		}
		return nil, nil
	}
	if a.reopen && slices.Contains(ctx.AllowedMethods, "keyboard-interactive") && !a.hasPriorMethod(ctx) {
		a.reopen = false
		return a.nextMethod(), nil
	}
	return nil, nil
}

// challenge answers servers that take the password through keyboard-interactive,
// as PAM setups do. Every question of the round is asked at once, in the
// server's order, with its own wording and echo flag: a PAM stack may want the
// account password and a one-time code together, show a visible question beside
// a hidden one, or walk through a multi-round forced password change.
func (a *interactiveAuth) challenge(name, instruction string, questions []string, echo []bool) ([]string, error) {
	if a.exchangeRounds >= maxInteractiveRounds {
		err := fmt.Errorf("%w: too many interactive authentication rounds", ErrAuthFailed)
		a.abortErr = err
		return nil, err
	}
	a.exchangeRounds++
	if len(questions) == 0 {
		if a.noticeCount >= maxInteractiveNotices {
			err := fmt.Errorf("%w: too many interactive authentication notices", ErrAuthFailed)
			a.abortErr = err
			return nil, err
		}
		a.noticeCount++
		if len(name) > maxInteractiveNoticeBytes || len(instruction) > maxInteractiveNoticeBytes {
			err := fmt.Errorf("%w: interactive authentication notice is too large", ErrAuthFailed)
			a.abortErr = err
			return nil, err
		}
		if note := joinLines(cleanServerText(name), cleanServerText(instruction)); note != "" {
			extra := len(note)
			if len(a.notices) > 0 {
				extra++ // joining newline
			}
			if a.noticeBytes+extra > maxInteractiveNoticeBytes {
				err := fmt.Errorf("%w: interactive authentication notice is too large", ErrAuthFailed)
				a.abortErr = err
				return nil, err
			}
			a.notices = append(a.notices, note)
			a.noticeBytes += extra
		}
		return nil, nil
	}
	if len(echo) != len(questions) {
		err := fmt.Errorf("sshconn: keyboard-interactive sent %d questions and %d echo flags", len(questions), len(echo))
		a.abortErr = err
		return nil, err
	}
	if len(questions) > maxQuestions {
		err := fmt.Errorf("sshconn: keyboard-interactive asked %d questions, more than the %d supported", len(questions), maxQuestions)
		a.abortErr = err
		return nil, err
	}
	a.conn.method("keyboard-interactive")
	if a.attempt == 0 {
		attempt, err := a.conn.nextAttempt()
		if err != nil {
			a.abortErr = err
			return nil, err
		}
		a.attempt = attempt
	}
	a.questionRounds++
	a.asked = true
	prompts := interactiveQuestions(name, instruction, questions, echo)
	if len(a.notices) > 0 {
		prompts[0].Context = joinLines(joinLines(a.notices...), prompts[0].Context)
	}
	a.notices = nil
	a.noticeCount = 0
	a.noticeBytes = 0
	answers, reusable, err := a.conn.askQuestions(PhasePasswordPrompt, a.attempt, a.questionRounds, a.exchange, prompts)
	if err != nil {
		a.abortErr = err
		return nil, err
	}
	a.capture.recordInteractive(a.questionRounds, questions, echo, answers, reusable)
	return answers, nil
}

// interactiveQuestions splits a keyboard-interactive round the way a terminal
// client prints it (RFC 4256 section 3.3): the name and instruction, then each
// prompt, with the answer typed after the prompt's last line. Everything before
// that line is context the user needs, a bastion's "1. OTP / 2. EMAIL" menu
// above "Option>" for one; a dialog that showed only the first line would ask
// for the wrong answer.
func interactiveQuestions(name, instruction string, questions []string, echo []bool) []Question {
	lead := joinLines(cleanServerText(name), cleanServerText(instruction))
	prompts := make([]Question, len(questions))
	for index, raw := range questions {
		// The answer goes after the last line that says something; the
		// wording of that line is kept as sent, its trailing space included.
		text := strings.TrimRight(cleanServerText(raw), "\n")
		before, last := "", text
		if cut := strings.LastIndexByte(strings.TrimRight(text, " \t\n"), '\n'); cut >= 0 {
			before, last = text[:cut], text[cut+1:]
		}
		context := before
		if index == 0 {
			context = joinLines(lead, before)
		}
		prompts[index] = Question{Text: last, Context: context, Secret: !echo[index]}
	}
	return prompts
}

// cleanServerText keeps the printable text of a server message. Line breaks
// are normalized to "\n" and other control characters dropped, as OpenSSH does
// before printing the same strings, so a server cannot place escape sequences
// or carriage returns in the dialog.
func cleanServerText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r == '\t':
			return r
		case r == '\r':
			return '\n'
		case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0, r == utf8.RuneError:
			return -1
		}
		return r
	}, text)
}

// joinLines joins the non-empty parts, trimmed of surrounding blank lines, one
// per line.
func joinLines(parts ...string) string {
	var out strings.Builder
	for _, part := range parts {
		part = strings.Trim(part, "\n")
		if strings.TrimSpace(part) == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(part)
	}
	return out.String()
}

func (conn *Conn) nextAttempt() (int, error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.attempts >= maxPasswordAttempts {
		return 0, fmt.Errorf("%w: too many password attempts", ErrAuthFailed)
	}
	conn.attempts++
	return conn.attempts, nil
}

// nextExchange starts one authentication exchange. Rounds inside it share the
// number; a partial success and a refused retry each start another.
func (conn *Conn) nextExchange() int {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	conn.exchange++
	return conn.exchange
}

func (conn *Conn) canRetryAttempt() bool {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.attempts < maxPasswordAttempts
}

func (conn *Conn) resetAttempts() {
	conn.mu.Lock()
	conn.attempts = 0
	conn.mu.Unlock()
}

// askQuestions publishes one prompt round and blocks until the UI answers it
// or the connection closes.
func (conn *Conn) askQuestions(phase Phase, attempt, round, exchange int, questions []Question) ([]string, bool, error) {
	response, err := conn.ask(phase, func(status *Status) {
		status.Attempt = attempt
		status.Round = round
		status.Exchange = exchange
		status.Questions = questions
	})
	if err != nil {
		return nil, false, err
	}
	if !response.accept {
		return nil, false, ErrCanceled
	}
	if len(response.answers) != len(questions) {
		return nil, false, fmt.Errorf("sshconn: %d answers for %d questions", len(response.answers), len(questions))
	}
	conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
	return response.answers, response.reusable, nil
}

// askPassword asks the plain password method's one secret question.
func (conn *Conn) askPassword(attempt, exchange int, question string) (string, bool, error) {
	answers, reusable, err := conn.askQuestions(PhasePasswordPrompt, attempt, 1, exchange, []Question{{Text: question, Secret: true}})
	if err != nil {
		return "", false, err
	}
	return answers[0], reusable, nil
}

// loadIdentities reads configured private keys and offers encrypted ones as
// identities that ask for their passphrase only when the server accepts the
// key. A key the user declines is skipped without canceling the connection, so
// agent and password authentication can still proceed. A key that is present
// but unusable is skipped too, with the reason in skipped.
func identityDedupeKey(path string) string {
	if IsStoredKey(path) {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

func (conn *Conn) identityHasCertificate(path string) bool {
	if !IsStoredKey(path) {
		return CertificateBeside(path)
	}
	if conn.config.StoredCertificate == nil {
		return false
	}
	data, err := conn.config.StoredCertificate(path)
	return err == nil && len(data) > 0
}

// identityOpaqueDigest identifies a key whose public half cannot be read before
// its passphrase. Copies at different paths and a stored copy of the same bytes
// must share one prompt; a companion certificate stays part of the identity.
func (conn *Conn) identityOpaqueDigest(path string) ([32]byte, bool) {
	stored := IsStoredKey(path)
	var key []byte
	var err error
	if stored {
		if conn.config.StoredKey == nil {
			return [32]byte{}, false
		}
		key, err = conn.config.StoredKey(path)
		if err != nil || len(key) == 0 || len(key) > 1<<20 {
			clear(key)
			return [32]byte{}, false
		}
	} else {
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
			return [32]byte{}, false
		}
		key, err = os.ReadFile(path)
		if err != nil || len(key) == 0 || len(key) > 1<<20 {
			clear(key)
			return [32]byte{}, false
		}
	}
	defer clear(key)
	hash := sha256.New()
	hash.Write(key)
	if stored {
		if conn.config.StoredCertificate != nil {
			if certificate, err := conn.config.StoredCertificate(path); err == nil && len(certificate) > 0 {
				hash.Write([]byte{1})
				hash.Write(certificate)
			}
		}
	} else if certificate, err := os.ReadFile(path + "-cert.pub"); err == nil && len(certificate) > 0 {
		hash.Write([]byte{1})
		hash.Write(certificate)
	}
	var digest [32]byte
	hash.Sum(digest[:0])
	return digest, true
}

func (conn *Conn) loadIdentities(authentication Authentication, agents []ssh.Signer, offerAgents bool) (signers []ssh.Signer, skipped []string, err error) {
	paths := identityFiles(authentication)
	usedAgents := make([]bool, len(agents))
	usedKeys := make(map[string]bool, len(agents))
	usedPaths := make(map[string]bool, len(paths))
	usedOpaque := make(map[[32]byte]bool)
	var preferred []ssh.Signer
	for _, path := range paths {
		if path == "none" {
			continue
		}
		dedupeKey := identityDedupeKey(path)
		if usedPaths[dedupeKey] {
			continue
		}
		usedPaths[dedupeKey] = true
		public := conn.identityPublicKey(path)
		securityKey := keyidentity.IsSecurityKey(public)
		matched := false
		// A security key with an application-supplied agent is prepared only
		// when the server accepts its public key; the agent is not started for
		// every key in the list. Without that helper, the default agent is the
		// only place such a key can live.
		if !securityKey || conn.config.SecurityKeyAgent == nil {
			for index, signer := range agents {
				if public != nil && bytes.Equal(public.Marshal(), signer.PublicKey().Marshal()) {
					if usedAgents[index] || usedKeys[string(public.Marshal())] {
						matched = true
						continue
					}
					certified, certErr := conn.certifiedSigner(path, signer)
					if certErr != nil {
						skipped = append(skipped, certErr.Error())
					} else if !usedAgents[index] {
						preferred = append(preferred, certified)
					}
					usedAgents[index], matched = true, true
					usedKeys[string(public.Marshal())] = true
				}
			}
		}
		if matched {
			continue
		}
		if securityKey && conn.config.SecurityKeyAgent != nil {
			if usedKeys[string(public.Marshal())] {
				continue
			}
			usedKeys[string(public.Marshal())] = true
			pending := &pendingSecurityKeySigner{conn: conn, path: path, public: public}
			certified, err := conn.certifiedSigner(path, pending)
			if err != nil {
				skipped = append(skipped, err.Error())
				continue
			}
			signers = append(signers, certified)
			continue
		}
		if public != nil && usedKeys[string(public.Marshal())] && !conn.identityHasCertificate(path) {
			continue
		}
		if public == nil {
			if digest, ok := conn.identityOpaqueDigest(path); ok {
				if usedOpaque[digest] {
					continue
				}
				usedOpaque[digest] = true
			}
		}
		signer, err := conn.loadKey(path, nil)
		if err != nil {
			var passphrase *ssh.PassphraseMissingError
			if !errors.As(err, &passphrase) {
				// A default identity that is not there is the normal case. A
				// key that is there but cannot be used must say why, or the
				// login fails with no sign that the key was ever considered.
				if !errors.Is(err, os.ErrNotExist) {
					skipped = append(skipped, fmt.Sprintf("%s (%v)", path, err))
				}
				continue
			}
			if public == nil {
				// Without the public half the key cannot be offered until it
				// is unlocked, so the passphrase is needed now.
				var skippedEntry string
				signer, skippedEntry, err = conn.unlockIdentity(path)
				if err != nil {
					return nil, skipped, err
				}
				if signer == nil {
					skipped = append(skipped, skippedEntry)
					continue
				}
			} else {
				signer = &lockedIdentity{conn: conn, path: path, public: public}
			}
		}
		// A certificate upgrades the signer: the companion file OpenSSH pairs
		// with an identity file, or the one the application keeps with a stored
		// key.
		certified, err := conn.certifiedSigner(path, signer)
		if err != nil {
			skipped = append(skipped, err.Error())
			continue
		}
		if certPublic := certified.PublicKey(); certPublic != nil {
			if _, isCert := certPublic.(*ssh.Certificate); isCert {
				certKey := string(certPublic.Marshal())
				if usedKeys[certKey] {
					continue
				}
				usedKeys[certKey] = true
			}
		}
		if signerPublic := signer.PublicKey(); signerPublic != nil {
			usedKeys[string(signerPublic.Marshal())] = true
		}
		signers = append(signers, certified)
	}
	if offerAgents && !authentication.IdentitiesOnly {
		unmatched := make([]ssh.Signer, 0, len(agents))
		for index, signer := range agents {
			if !usedAgents[index] && !usedKeys[string(signer.PublicKey().Marshal())] {
				unmatched = append(unmatched, signer)
			}
		}
		signers = append(unmatched, signers...)
	}
	signers = append(preferred, signers...)
	return signers, skipped, nil
}

// certifiedSigner wraps signer in the certificate that belongs with the identity
// at path: the companion file of an identity file, or the certificate the
// application keeps with a stored key. An identity without one is returned
// unchanged.
func (conn *Conn) certifiedSigner(path string, signer ssh.Signer) (ssh.Signer, error) {
	if !IsStoredKey(path) {
		return certificateSigner(path, signer)
	}
	if conn.config.StoredCertificate == nil {
		return signer, nil
	}
	data, err := conn.config.StoredCertificate(path)
	if err != nil {
		return nil, fmt.Errorf("read stored certificate: %w", err)
	}
	if len(data) == 0 {
		return signer, nil
	}
	certificate, err := CertificateFor(data, signer.PublicKey())
	if err != nil {
		return nil, fmt.Errorf("use stored certificate: %w", err)
	}
	return wrapCertificate(certificate, signer)
}

// identityPublicKey reads the public half of an identity without unlocking it,
// so the key can be offered to the server and matched against the agent. nil
// means the key cannot be named until its passphrase arrives, which is the case
// for an encrypted PEM block that carries no public key.
func (conn *Conn) identityPublicKey(path string) ssh.PublicKey {
	if !IsStoredKey(path) {
		public, _ := keyidentity.PublicKey(path)
		return public
	}
	if conn.config.StoredKey == nil {
		return nil
	}
	data, err := conn.config.StoredKey(path)
	if err != nil {
		return nil
	}
	defer clear(data)
	info, err := keyidentity.InspectData(path, data)
	if err != nil || info.PublicKey == "" {
		return nil
	}
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(info.PublicKey))
	if err != nil {
		return nil
	}
	return public
}

// loadKey reads one entry of an identity list: a file, or a key the application
// keeps for itself. A stored key that is not there reports as an unusable key,
// not as the absent file that a default identity so often is: the user chose it.
func (conn *Conn) loadKey(ref string, passphrase []byte) (ssh.Signer, error) {
	if !IsStoredKey(ref) {
		return keyidentity.Load(ref, passphrase)
	}
	if conn.config.StoredKey == nil {
		return nil, errors.New("saved keys are not available here")
	}
	data, err := conn.config.StoredKey(ref)
	if err != nil {
		return nil, fmt.Errorf("saved key: %w", err)
	}
	defer clear(data)
	return keyidentity.Parse(data, passphrase)
}

func isWrongPassphraseError(err error) bool {
	return errors.Is(err, x509.IncorrectPasswordError) || errors.Is(err, ppk.ErrWrongPassphrase)
}

func (conn *Conn) unlockIdentity(path string) (signer ssh.Signer, skippedEntry string, err error) {
	for attempt := 1; attempt <= maxPasswordAttempts; attempt++ {
		response, err := conn.ask(PhaseKeyPassphrasePrompt, func(status *Status) {
			status.Attempt = attempt
			status.Round = 1
			status.IdentityPath = path
		})
		if err != nil {
			return nil, "", err
		}
		if !response.accept {
			conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
			return nil, path, nil
		}
		if len(response.answers) != 1 {
			return nil, "", fmt.Errorf("sshconn: %d answers for a key passphrase", len(response.answers))
		}
		passphrase := []byte(response.answers[0])
		signer, parseErr := conn.loadKey(path, passphrase)
		clear(passphrase)
		response.answers[0] = ""
		if parseErr == nil {
			conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
			return signer, "", nil
		}
		if !isWrongPassphraseError(parseErr) {
			conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
			return nil, fmt.Sprintf("%s (%v)", path, parseErr), nil
		}
	}
	conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
	return nil, path, nil
}

// errKeyLocked ends public-key authentication for a key the user declined to
// unlock. It is deliberately not ErrCanceled: the connection is not canceled,
// and password authentication may still follow.
var errKeyLocked = errors.New("the private key's passphrase was not supplied")

// lockedIdentity is an encrypted identity whose public half is known but whose
// private half needs a passphrase. The passphrase is requested from Sign, once
// the server has accepted the key and a signature is actually needed — the
// point at which OpenSSH asks too. Asking while the identity list is collected
// would demand a passphrase for a key the server never asks about, even when an
// ssh-agent key authenticates first.
type lockedIdentity struct {
	conn   *Conn
	path   string
	public ssh.PublicKey

	mu     sync.Mutex
	signer ssh.Signer
}

func (identity *lockedIdentity) PublicKey() ssh.PublicKey { return identity.public }

func (identity *lockedIdentity) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	signer, err := identity.unlock()
	if err != nil {
		return nil, err
	}
	return signer.Sign(rand, data)
}

func (identity *lockedIdentity) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	signer, err := identity.unlock()
	if err != nil {
		return nil, err
	}
	if algorithmSigner, ok := signer.(ssh.AlgorithmSigner); ok {
		return algorithmSigner.SignWithAlgorithm(rand, data, algorithm)
	}
	return signer.Sign(rand, data)
}

// Algorithms names what the key will sign with once unlocked. It cannot ask the
// key itself, so it reports what its format allows, in the order x/crypto uses
// (see algorithmsForKeyFormat): RSA keys offer the SHA-2 variants, SHA-512
// first like OpenSSH, and every other format only its own name.
func (identity *lockedIdentity) Algorithms() []string {
	identity.mu.Lock()
	signer := identity.signer
	identity.mu.Unlock()
	if multi, ok := signer.(ssh.MultiAlgorithmSigner); ok {
		return multi.Algorithms()
	}
	pub := identity.public
	if cert, ok := pub.(*ssh.Certificate); ok && cert.Key != nil {
		pub = cert.Key
	}
	switch pub.Type() {
	case ssh.KeyAlgoRSA, ssh.CertAlgoRSAv01:
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	default:
		return []string{pub.Type()}
	}
}

func (identity *lockedIdentity) unlock() (ssh.Signer, error) {
	identity.mu.Lock()
	defer identity.mu.Unlock()
	if identity.signer != nil {
		return identity.signer, nil
	}
	signer, skippedEntry, err := identity.conn.unlockIdentity(identity.path)
	if err != nil {
		return nil, err
	}
	if signer == nil {
		identity.conn.update(func(status *Status) { status.Skipped = append(status.Skipped, skippedEntry) })
		return nil, errKeyLocked
	}
	identity.signer = signer
	return signer, nil
}

// agentSigners offers the keys of the running ssh-agent, over the link the
// connection keeps for authentication (see agentLink).
func (conn *Conn) agentSigners() ([]ssh.Signer, error) {
	client, err := conn.agentLink()
	if err != nil {
		return nil, err
	}
	return client.Signers()
}
