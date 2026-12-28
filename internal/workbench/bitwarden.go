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
// The machine needs `bw` on PATH (npm i -g @bitwarden/cli), a logged-in CLI,
// an unlocked vault with BW_SESSION in Motty's environment, and — for a
// self-hosted server — `bw config server` already pointing at it.

// bitwardenTimeout bounds one `bw` invocation (ms).
const bitwardenTimeout = 20 * time.Second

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
	// errBitwardenLocked reports that this process has no unlocked vault
	// session: the caller may ask the user for the master password.
	errBitwardenLocked = errors.New("bitwarden: locked")
)

// bitwardenListItems runs `bw list items` and returns its stdout. It is a
// variable so tests can substitute a canned listing instead of starting the
// real CLI.
var bitwardenListItems = func(ctx context.Context) ([]byte, error) {
	if _, err := exec.LookPath("bw"); err != nil {
		return nil, fmt.Errorf("%w: %v", errBitwardenMissing, err)
	}
	command := exec.CommandContext(ctx, "bw", "list", "items")
	hideBitwardenWindow(command)
	// Never let the CLI block on a password prompt: the session token is the
	// only way this path authenticates.
	command.Stdin = nil
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		if line, _, found := strings.Cut(detail, "\n"); found {
			detail = line
		}
		return nil, fmt.Errorf("%w: %s", errBitwardenQuery, detail)
	}
	return stdout.Bytes(), nil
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

// bitwardenPassword reads the password for one endpoint from the Bitwarden
// vault through the bw CLI. The returned password is never logged or stored.
func (state *State) bitwardenPassword(host, user string) (string, error) {
	messages := state.messages
	if strings.TrimSpace(os.Getenv("BW_SESSION")) == "" {
		return "", errBitwardenLocked
	}
	ctx, cancel := context.WithTimeout(context.Background(), bitwardenTimeout)
	defer cancel()
	raw, err := bitwardenListItems(ctx)
	if err != nil {
		if errors.Is(err, errBitwardenMissing) {
			return "", errors.New(messages.BitwardenMissing)
		}
		return "", fmt.Errorf(messages.BitwardenQueryFailedFmt, err.Error())
	}
	var items []bitwardenItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return "", fmt.Errorf(messages.BitwardenQueryFailedFmt, err.Error())
	}
	matches := bitwardenMatches(items, host, user)
	who := strings.TrimSpace(host)
	if name := strings.TrimSpace(user); name != "" {
		who = name + "@" + who
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf(messages.BitwardenNoItemFmt, who)
	case 1:
		return matches[0].Login.Password, nil
	default:
		names := make([]string, 0, len(matches))
		for _, item := range matches {
			names = append(names, fmt.Sprintf("%s [%s]", item.Name, item.Login.Username))
		}
		return "", fmt.Errorf(messages.BitwardenAmbiguousFmt, who, strings.Join(names, ", "))
	}
}

// bitwardenAuth reports whether the host entry that governs the endpoint being
// prompted takes its password from Bitwarden: the target itself, or the saved
// jump host for a hop.
func (state *State) bitwardenAuth(session *Session) bool {
	if session.role == sshconn.EndpointTarget {
		return session.host.Auth == authBitwarden
	}
	if jump, ok := state.hostByConnection(session.endpoint.Host, session.endpoint.User, session.endpoint.Port); ok {
		return jump.Auth == authBitwarden
	}
	return false
}

// bitwardenUnlockEnv names the child-process variable that carries the master
// password to `bw unlock`: it never appears on a command line.
const bitwardenUnlockEnv = "MOTTY_BW_MASTER_PASSWORD"

// bitwardenUnlock asks the CLI to unlock its vault with the master password and
// adopts the returned session for this process. The password travels in a
// child-process environment variable only; the session stays in memory and is
// never written to disk.
func (state *State) bitwardenUnlock(masterPassword string) error {
	command := exec.Command("bw", "unlock", "--passwordenv", bitwardenUnlockEnv, "--raw")
	hideBitwardenWindow(command)
	command.Stdin = nil
	command.Env = append(os.Environ(), bitwardenUnlockEnv+"="+masterPassword)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		if line, _, found := strings.Cut(detail, "\n"); found {
			detail = line
		}
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New(state.messages.BitwardenMissing)
		}
		return fmt.Errorf(state.messages.BitwardenUnlockFailedFmt, detail)
	}
	session := strings.TrimSpace(stdout.String())
	if session == "" {
		return fmt.Errorf(state.messages.BitwardenUnlockFailedFmt, "no session key")
	}
	_ = os.Setenv("BW_SESSION", session)
	return nil
}

// openBitwardenUnlockForm asks for the Bitwarden master password when a host
// needs a password from the vault and this process has no unlocked session.
// A successful unlock continues the connection that was waiting.
func (state *State) openBitwardenUnlockForm() {
	state.openForm(formDialog{
		title:       state.messages.BitwardenUnlockTitle,
		description: state.messages.BitwardenUnlockDescription,
		submit:      state.messages.BitwardenUnlockSubmit,
		run: func(state *State, form *formDialog) string {
			password := form.value(0)
			if password == "" {
				return state.messages.BitwardenUnlockRequired
			}
			if err := state.bitwardenUnlock(password); err != nil {
				return err.Error()
			}
			state.closeModal()
			state.showNextPrompt()
			return ""
		},
	}, formField{label: state.messages.FieldPassword, secure: true})
}
