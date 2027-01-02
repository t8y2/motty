// Package sftpsync provides SFTP-backed cloud sync storage and an embedded
// sandboxed single-file SFTP server for direct intranet synchronization
// between Motty installations.
package sftpsync

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/sshconn"
)

const (
	// DefaultPath is the default remote backup file path used by both the
	// SFTP client backend and the embedded virtual SFTP server.
	DefaultPath = "motty/backup.mottybak"
	// DefaultListenPort is the default TCP port for the embedded SFTP server.
	DefaultListenPort = 22222
	// DefaultUser is the default login username for the embedded SFTP server.
	DefaultUser = "motty-sync"
	// DefaultPollInterval is the default remote Stat polling interval for
	// quasi-real-time SFTP sync.
	DefaultPollInterval = 3 * time.Second
	// MinPollInterval is the shortest allowed Stat polling interval.
	MinPollInterval = 2 * time.Second
	// MaxPollInterval is the longest allowed Stat polling interval.
	MaxPollInterval = 60 * time.Second
	// MaxBytes matches backup.OpenEnvelope's maximum accepted sealed file size.
	MaxBytes = backup.MaxSize + 64<<10
)

var (
	// ErrUnauthorized mirrors cloudsync.ErrUnauthorized.
	ErrUnauthorized = cloudsync.ErrUnauthorized
	// ErrNotFound mirrors cloudsync.ErrNotFound.
	ErrNotFound = cloudsync.ErrNotFound
	// ErrTooLarge mirrors cloudsync.ErrTooLarge.
	ErrTooLarge = cloudsync.ErrTooLarge

	// ErrInteractiveOnly reports that the selected SSH host is marked interactive-only.
	ErrInteractiveOnly = errors.New("sftpsync: host is marked interactive-only")
	// ErrNoCredentials reports that non-interactive authentication had no usable credentials.
	ErrNoCredentials = errors.New("sftpsync: no saved password or usable key for non-interactive login")
	// ErrUnsupportedAuth reports an auth method that cannot run non-interactively
	// (such as hardware keys, OTP/2FA prompts, or ProxyCommand).
	ErrUnsupportedAuth = errors.New("sftpsync: host authentication requires interactive input or unsupported proxy command")
	// ErrHostMissing reports that the referenced saved SSH host no longer exists.
	ErrHostMissing = errors.New("sftpsync: selected SSH host no longer exists")
	// ErrServerClosed reports an operation against a stopped embedded server.
	ErrServerClosed = errors.New("sftpsync: server is closed")
	// ErrStoreClosed reports an operation against a permanently closed LiveStore.
	ErrStoreClosed = errors.New("sftpsync: store is closed")
	// ErrLockBusy reports that another client held the remote publish lock for
	// longer than the wait window. It is distinct from cloudsync.ErrChanged so
	// callers retry without downgrading to an unconditional overwrite.
	ErrLockBusy = errors.New("sftpsync: remote publish lock is busy")
	// ErrLockUnsupported reports that the remote SFTP server refused exclusive
	// lockfile creation (O_CREATE|O_EXCL), so atomic conditional publish cannot
	// be guaranteed.
	ErrLockUnsupported = errors.New("sftpsync: remote server does not support atomic publish locking")
	// ErrAtomicReplaceUnsupported reports that the remote SFTP server neither
	// supports posix-rename@openssh.com nor atomic overwrite via Rename, so
	// replacing an existing backup file would risk leaving no canonical snapshot
	// on disconnect. The existing remote snapshot is preserved untouched.
	ErrAtomicReplaceUnsupported = errors.New("sftpsync: remote server does not support atomic file replacement")
	// ErrSnapshotRecovery reports that the embedded SFTP server holds an
	// unreadable shared snapshot awaiting password recovery and refuses peer
	// uploads so unsynced pass-through records cannot be overwritten.
	ErrSnapshotRecovery = errors.New("sftpsync: existing shared snapshot requires password recovery")
	// ErrSnapshotUnreadable reports that the persisted shared snapshot file
	// exists on disk but could not be opened, read, or exceeded MaxBytes.
	// StartServer fails closed so a subsequent publish or peer upload cannot
	// overwrite the original file.
	ErrSnapshotUnreadable = errors.New("sftpsync: existing shared snapshot could not be read")
)

// HostKeyError reports an untrusted or changed SSH host key presented during
// non-interactive sync dialing.
type HostKeyError struct {
	Info sshconn.HostKeyInfo
}

func (e *HostKeyError) Error() string {
	if e.Info.Changed {
		return fmt.Sprintf("sftpsync: host key changed for %s (offered %s)", e.Info.Address, e.Info.Fingerprint)
	}
	return fmt.Sprintf("sftpsync: host key %s (%s) for %s is not trusted yet", e.Info.Fingerprint, e.Info.Type, e.Info.Address)
}

// RemoteStat captures the lightweight SFTP v3 metadata used to detect remote
// changes without downloading the backup file.
type RemoteStat struct {
	Size    int64
	ModTime int64 // Unix seconds
}

// CleanRemotePath validates and normalizes a remote backup file path.
// Both relative paths ("motty/backup.mottybak") and absolute paths
// ("/motty/backup.mottybak") are accepted; traversal and control characters are rejected.
func CleanRemotePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultPath, nil
	}
	if strings.ContainsAny(trimmed, "\x00\r\n\\") {
		return "", errors.New("sftpsync: invalid remote file path")
	}
	// SFTP resolves relative paths against the login home directory and never
	// expands "~", so accept the shell-style spelling as the same relative path.
	if trimmed == "~" {
		return "", errors.New("sftpsync: remote file path must name a file without parent traversal")
	}
	trimmed = strings.TrimPrefix(trimmed, "~/")
	absolute := strings.HasPrefix(trimmed, "/")
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == "/" || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("sftpsync: remote file path must name a file without parent traversal")
	}
	if absolute && !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned, nil
}
