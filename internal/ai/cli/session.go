package cli

import (
	"context"
	"encoding/json"
	"errors"
	"motty/internal/ai/store"
	"os"
	"strings"
)

// SupportsSessionTitle reports whether a provider kind can have its
// provider-side session titles updated after the sessions were created.
func SupportsSessionTitle(kind string) bool { return kind == store.KindOpenCodeCLI }

// buildRenameSessionCommand prepares the OpenCode call that changes a
// provider-side session's title. OpenCode's run command sets a title only when
// it creates a session, so an existing session is renamed through its API.
func buildRenameSessionCommand(kind, path, sessionID, title string) (command, error) {
	if kind != store.KindOpenCodeCLI {
		return command{}, errors.New("cli: unsupported_provider")
	}
	sessionID, title = strings.TrimSpace(sessionID), strings.TrimSpace(title)
	if sessionID == "" || title == "" {
		return command{}, errors.New("cli: invalid_argument")
	}
	c, err := resolve(kind, path)
	if err != nil {
		return command{}, err
	}
	payload, err := json.Marshal(map[string]string{"title": title})
	if err != nil {
		return command{}, errors.New("cli: invalid_argument")
	}
	c.args = append(c.args, "--standalone", "api", "session.update", "--param", "sessionID="+sessionID, "--data", string(payload))
	c.env = append(c.env, openCodeV2Env(map[string]any{})...)
	return c, nil
}

// RenameSession changes the title of a provider-side OpenCode session that
// Motty created for a conversation. The work happens in a private server so it
// cannot attach to or alter the user's running OpenCode daemon.
func RenameSession(ctx context.Context, kind, path, sessionID, title string) error {
	c, err := buildRenameSessionCommand(kind, path, sessionID, title)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "motty-cli-rename-")
	if err != nil {
		return errors.New("cli: runtime_directory_failed")
	}
	defer os.RemoveAll(dir)
	c.dir = dir
	_, err = capture(ctx, c, 1<<20)
	return err
}
