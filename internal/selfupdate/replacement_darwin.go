package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"motty/internal/update"
)

// MacReplacement remembers the signer and executable before the updater
// renames the bundle. Neither can be recovered from its old path afterwards.
type MacReplacement struct {
	install  Install
	original os.FileInfo
	signer   Identity
}

func (u *Updater) WatchMacReplacement(ctx context.Context) (*MacReplacement, error) {
	if u.install.Kind != KindMacApp {
		return nil, ErrUnsupported
	}
	info, err := os.Stat(u.install.Exe)
	if err != nil {
		return nil, err
	}
	signer, err := macIdentity(ctx, u.install.Root)
	if err != nil {
		return nil, err
	}
	return &MacReplacement{install: u.install, original: info, signer: signer}, nil
}

// Changed is cheap enough to check on demand. The path can briefly be
// absent during the swap; the next check will see the replacement.
func (w *MacReplacement) Changed() bool {
	info, err := os.Stat(w.install.Exe)
	return err == nil && !os.SameFile(w.original, info)
}

// VerifiedExecutable applies the updater's trust policy to the replacement
// and checks that the executable we will run is the signed bundle's main one.
func (w *MacReplacement) VerifiedExecutable(ctx context.Context, appID, current string) (string, os.FileInfo, error) {
	app, exe := w.install.Root, w.install.Exe
	candidate, err := os.Lstat(exe)
	if err != nil || !candidate.Mode().IsRegular() || os.SameFile(w.original, candidate) {
		return "", nil, errors.New("no replacement executable")
	}
	if err := verifyMac(ctx, app, w.signer); err != nil {
		return "", nil, err
	}
	field := func(key string) (string, error) {
		value, err := run(ctx, nil, "/usr/bin/plutil", "-extract", key, "raw", filepath.Join(app, "Contents", "Info.plist"))
		return strings.TrimSpace(value), err
	}
	if id, err := field("CFBundleIdentifier"); err != nil || id != appID {
		return "", nil, errors.New("unexpected replacement bundle identifier")
	}
	if name, err := field("CFBundleExecutable"); err != nil || name != filepath.Base(exe) {
		return "", nil, errors.New("unexpected replacement executable")
	}
	if version, err := field("CFBundleShortVersionString"); err != nil || !update.Newer(current, version) {
		return "", nil, fmt.Errorf("replacement version %q is not newer than %s", version, current)
	}
	if now, err := os.Lstat(exe); err != nil || !os.SameFile(candidate, now) {
		return "", nil, errors.New("replacement changed during verification")
	}
	return exe, candidate, nil
}
