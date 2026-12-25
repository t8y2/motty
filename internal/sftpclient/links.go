package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// SymlinkMode chooses how file transfers handle symbolic links.
type SymlinkMode uint8

const (
	// SymlinkPreserve recreates symbolic links as links at the destination.
	// It is the default so a folder transfer never reads targets outside the
	// selected tree unless the user explicitly opts into SymlinkFollow.
	SymlinkPreserve SymlinkMode = iota
	// SymlinkFollow dereferences symbolic links and transfers their target
	// content, skipping dangling or cyclic links inside a folder.
	SymlinkFollow
	// SymlinkSkip omits symbolic links from transfers.
	SymlinkSkip
)

// String returns the canonical configuration key for mode.
func (mode SymlinkMode) String() string {
	switch mode {
	case SymlinkFollow:
		return "follow"
	case SymlinkSkip:
		return "skip"
	default:
		return "preserve"
	}
}

// ParseSymlinkMode decodes a persisted symlink mode, defaulting to SymlinkPreserve.
func ParseSymlinkMode(raw string) SymlinkMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "follow":
		return SymlinkFollow
	case "skip":
		return SymlinkSkip
	default:
		return SymlinkPreserve
	}
}

// maxSymlinkHops bounds how many symbolic links one path may cross before it is
// treated as a loop.
const maxSymlinkHops = 32

// ErrSymlinkPrivilege reports that the local OS refused to create a symbolic
// link due to missing privileges (for example Windows without Developer Mode
// or Administrator rights).
var ErrSymlinkPrivilege = errors.New("sftp: creating symbolic links requires administrator privileges or Windows Developer Mode")

// ErrSymlinkLoop reports a symbolic link chain that points back at itself.
var ErrSymlinkLoop = errors.New("sftp: symbolic link points back at itself")

// ErrSymlinkBroken reports a symbolic link whose target does not exist.
var ErrSymlinkBroken = errors.New("sftp: symbolic link target does not exist")

func isWindowsSymlinkPrivilegeError(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314))
}

func isLocalSymlinkLoopError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "too many links") || strings.Contains(lower, "too many levels of symbolic links")
}

func isLocalBrokenLinkError(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func isRemoteBrokenLinkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "not a directory")
}

// resolveLocalTarget follows symbolic links and Windows junctions from
// localPath to the target path and its FileInfo.
func resolveLocalTarget(localPath string) (string, os.FileInfo, error) {
	resolved, err := filepath.EvalSymlinks(localPath)
	if err != nil {
		if isLocalSymlinkLoopError(err) {
			return "", nil, fmt.Errorf("%w: %s", ErrSymlinkLoop, localPath)
		}
		if isLocalBrokenLinkError(err) {
			return "", nil, err
		}
		if st, statErr := os.Stat(localPath); statErr == nil {
			return filepath.Clean(localPath), st, nil
		}
		return "", nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, err
	}
	return filepath.Clean(resolved), info, nil
}

// canonicalLocalPath returns the resolved real path of dir when available,
// falling back to filepath.Clean(dir) for ancestor loop detection.
func canonicalLocalPath(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

// isRemoteCycleTarget reports whether following a symlink to target would enter
// an ancestor already on the walk path or a parent directory containing one
// (for example a link to ".." or "/"), which would recurse back into the tree.
func isRemoteCycleTarget(ancestors []string, target string) bool {
	target = path.Clean(target)
	for _, anc := range ancestors {
		anc = path.Clean(anc)
		if target == anc {
			return true
		}
		if target == "/" && strings.HasPrefix(anc, "/") {
			return true
		}
		if target == "." && !path.IsAbs(anc) && anc != ".." && !strings.HasPrefix(anc, "../") {
			return true
		}
		if strings.HasPrefix(anc, target+"/") {
			return true
		}
	}
	return false
}

// isLocalCycleTarget is isRemoteCycleTarget for local filesystem paths.
func isLocalCycleTarget(ancestors []string, target string) bool {
	target = filepath.Clean(target)
	for _, anc := range ancestors {
		anc = filepath.Clean(anc)
		if runtime.GOOS == "windows" {
			rel, ok := windowsRelativePath(toWindowsSlashPath(target), toWindowsSlashPath(anc))
			if ok && rel != ".." && !strings.HasPrefix(rel, "../") {
				return true
			}
			continue
		}
		if target == anc {
			return true
		}
		if target == "/" && strings.HasPrefix(anc, "/") {
			return true
		}
		if strings.HasPrefix(anc, target+"/") {
			return true
		}
	}
	return false
}

// remoteScanner is the read-only remote metadata surface needed to scan a
// directory tree and resolve symbolic links. Both SFTP (transferRemote) and
// SCP (*scpRemote) implement it.
type remoteScanner interface {
	Remote
	Lstat(path string) (os.FileInfo, error)
}

// canonicalRemotePath resolves remotePath via RealPath when the remote supports
// it, or joins relative paths with Getwd(), falling back to path.Clean for
// ancestor loop detection.
func canonicalRemotePath(client remoteScanner, remotePath string) string {
	if rp, ok := client.(interface{ RealPath(string) (string, error) }); ok {
		if real, err := rp.RealPath(remotePath); err == nil && real != "" {
			return path.Clean(real)
		}
	}
	cleaned := path.Clean(remotePath)
	if !path.IsAbs(cleaned) {
		if cwd, err := client.Getwd(); err == nil && path.IsAbs(cwd) {
			return path.Clean(path.Join(cwd, cleaned))
		}
	}
	return cleaned
}

// readRemoteLink reads the current target of a remote symbolic link. For
// backends that cache ReadDir link targets (such as SCP), it prefers a live
// lookup so transfers always act on the target present at transfer time.
func readRemoteLink(client any, linkPath string) (target string, supported bool, err error) {
	if live, ok := client.(interface{ ReadLinkLive(string) (string, error) }); ok {
		target, err = live.ReadLinkLive(linkPath)
		return target, true, err
	}
	if links, ok := client.(interface{ ReadLink(string) (string, error) }); ok {
		target, err = links.ReadLink(linkPath)
		return target, true, err
	}
	return "", false, nil
}

// resolveRemoteSymlink follows a remote symbolic link chain up to
// maxSymlinkHops, returning the resolved target path and its FileInfo.
func resolveRemoteSymlink(client remoteScanner, linkPath string) (string, os.FileInfo, error) {
	current := path.Clean(linkPath)
	_, hasReadLink := client.(interface{ ReadLink(string) (string, error) })
	_, hasReadLinkLive := client.(interface{ ReadLinkLive(string) (string, error) })
	if hasReadLinkLive || hasReadLink {
		seen := map[string]struct{}{current: {}}
		for range maxSymlinkHops {
			target, _, readErr := readRemoteLink(client, current)
			if readErr != nil {
				if st, statErr := statRemote(client, current); statErr == nil && st.Mode()&os.ModeSymlink == 0 {
					return current, st, nil
				}
				return "", nil, readErr
			}
			if target == "" {
				return "", nil, os.ErrNotExist
			}
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(current), target)
			}
			next := path.Clean(target)
			if _, loop := seen[next]; loop {
				return "", nil, fmt.Errorf("%w: %s", ErrSymlinkLoop, linkPath)
			}
			seen[next] = struct{}{}
			current = next
			info, exists, lstatErr := remoteLstat(client, current)
			if lstatErr != nil {
				return "", nil, lstatErr
			}
			if !exists {
				return "", nil, os.ErrNotExist
			}
			if info.Mode()&os.ModeSymlink == 0 {
				return current, info, nil
			}
		}
		return "", nil, fmt.Errorf("%w: %s", ErrSymlinkLoop, linkPath)
	}
	info, statErr := statRemote(client, current)
	if statErr != nil {
		return "", nil, statErr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", nil, fmt.Errorf("%w: %s", ErrSymbolicLink, linkPath)
	}
	return current, info, nil
}

// ReadLocalLink reports whether info at localPath is a symbolic link or, on
// Windows, an NTFS directory junction / mount-point reparse point (which Go
// reports with ModeIrregular rather than ModeSymlink, and which Node/Nitro and
// pnpm create inside .output/server/node_modules when symbolic-link privilege
// is absent), returning its stored target text.
func ReadLocalLink(localPath string, info os.FileInfo) (target string, isLink bool, err error) {
	if info == nil {
		return "", false, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(localPath)
		return target, true, err
	}
	if runtime.GOOS == "windows" && info.Mode()&os.ModeIrregular != 0 {
		if target, err := os.Readlink(localPath); err == nil {
			return target, true, nil
		}
	}
	return "", false, nil
}

// remoteLinkTargetFromLocal formats a local link's target for the remote SFTP
// server. Real symbolic links keep their stored target text verbatim. Windows
// NTFS junctions always record an absolute Windows path on disk even when
// linking two folders inside the same build output (such as Nuxt's
// .output/server/node_modules); when that junction target lies within the
// uploaded root, rewriting it to a slash-separated path relative to the link's
// parent lets the uploaded bundle resolve on a POSIX server without reading
// outside the root. A junction whose target lies outside the uploaded root
// cannot be represented portably on the remote server and is rejected.
func remoteLinkTargetFromLocal(root, localPath, target string, info os.FileInfo) (string, error) {
	if runtime.GOOS == "windows" && info != nil && info.Mode()&os.ModeSymlink == 0 && info.Mode()&os.ModeIrregular != 0 {
		rel, ok := normalizeWindowsJunctionTarget(root, localPath, target)
		if !ok {
			return "", fmt.Errorf("%w: junction %s points outside transfer root", ErrSymbolicLink, localPath)
		}
		return rel, nil
	}
	return target, nil
}

func normalizeWindowsJunctionTarget(root, localPath, target string) (string, bool) {
	cleanedTarget := toWindowsSlashPath(stripWindowsDevicePrefix(target))
	cleanedRoot := toWindowsSlashPath(stripWindowsDevicePrefix(root))
	linkParent := path.Dir(toWindowsSlashPath(stripWindowsDevicePrefix(localPath)))
	if cleanedRoot != "" && cleanedTarget != "" {
		if relToRoot, ok := windowsRelativePath(cleanedRoot, cleanedTarget); ok &&
			relToRoot != ".." && !strings.HasPrefix(relToRoot, "../") {
			if rel, ok := windowsRelativePath(linkParent, cleanedTarget); ok {
				return rel, true
			}
		}
	}
	return "", false
}

func toWindowsSlashPath(p string) string {
	if p == "" {
		return ""
	}
	return path.Clean(strings.ReplaceAll(p, `\`, "/"))
}

func splitWindowsVolume(p string) (volume, rest string) {
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return strings.ToUpper(p[:2]), strings.TrimPrefix(p[2:], "/")
	}
	if strings.HasPrefix(p, "//") {
		trimmed := strings.TrimPrefix(p, "//")
		parts := strings.SplitN(trimmed, "/", 3)
		if len(parts) >= 2 {
			vol := "//" + strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1])
			if len(parts) == 3 {
				return vol, parts[2]
			}
			return vol, ""
		}
	}
	return "", strings.TrimPrefix(p, "/")
}

func windowsRelativePath(base, target string) (string, bool) {
	baseVol, baseRest := splitWindowsVolume(base)
	targetVol, targetRest := splitWindowsVolume(target)
	if baseVol != targetVol {
		return "", false
	}
	if (strings.HasPrefix(base, "/") && !strings.HasPrefix(target, "/")) ||
		(!strings.HasPrefix(base, "/") && strings.HasPrefix(target, "/")) {
		if baseVol == "" {
			return "", false
		}
	}
	var baseParts, targetParts []string
	if baseRest != "" && baseRest != "." {
		baseParts = strings.Split(baseRest, "/")
	}
	if targetRest != "" && targetRest != "." {
		targetParts = strings.Split(targetRest, "/")
	}
	common := 0
	for common < len(baseParts) && common < len(targetParts) && strings.EqualFold(baseParts[common], targetParts[common]) {
		common++
	}
	up := len(baseParts) - common
	out := make([]string, 0, up+len(targetParts)-common)
	for range up {
		out = append(out, "..")
	}
	out = append(out, targetParts[common:]...)
	if len(out) == 0 {
		return ".", true
	}
	return strings.Join(out, "/"), true
}

func stripWindowsDevicePrefix(p string) string {
	switch {
	case strings.HasPrefix(p, `\??\`):
		return p[4:]
	case strings.HasPrefix(p, `\\?\`) && !strings.HasPrefix(strings.ToUpper(p), `\\?\UNC\`):
		return p[4:]
	default:
		return p
	}
}

// remoteLinkStore is what writing a link at a server needs.
type remoteLinkStore interface {
	Lstat(path string) (os.FileInfo, error)
	Remove(path string) error
	ReadLink(path string) (string, error)
	Symlink(target, link string) error
}

// putRemoteLink makes a link at remotePath that points at target. A link
// already there is kept when it points at the same place, and otherwise
// replaced unless the policy refuses or skips it; anything that is not a link
// is a conflict, so a file or a folder is never removed to make room.
func putRemoteLink(client Remote, remotePath, target string, policy ExistingPolicy) error {
	return putRemoteLinkKnown(client, remotePath, target, policy, nil, false, false)
}

// putRemoteLinkKnown is putRemoteLink when the caller may already know from its
// parent folder's listing (or from having just created the parent folder)
// whether remotePath exists, avoiding a per-link Lstat round trip.
func putRemoteLinkKnown(client Remote, remotePath, target string, policy ExistingPolicy, info os.FileInfo, exists, known bool) error {
	store, ok := client.(remoteLinkStore)
	if !ok {
		return fmt.Errorf("sftp: symbolic links are not supported by the remote: %s", remotePath)
	}
	if !known {
		var err error
		info, err = store.Lstat(remotePath)
		switch {
		case err == nil:
			exists = true
		case !errors.Is(err, os.ErrNotExist) && !os.IsNotExist(err):
			return err
		}
	}
	if exists {
		if info.Mode()&os.ModeSymlink == 0 || policy == ExistingFail {
			return &ConflictError{Path: remotePath}
		}
		if policy == ExistingSkip {
			return nil
		}
		if current, _, err := readRemoteLink(store, remotePath); err == nil && current == target {
			return nil
		}
		if err := store.Remove(remotePath); err != nil {
			return err
		}
	}
	return store.Symlink(target, remotePath)
}

// putLocalLink is putRemoteLink for this computer.
func putLocalLink(localPath, target string, policy ExistingPolicy) error {
	info, exists, err := localLstat(localPath)
	if err != nil {
		return err
	}
	if exists {
		if info.Mode()&os.ModeSymlink == 0 || policy == ExistingFail {
			return &ConflictError{Path: localPath}
		}
		if policy == ExistingSkip {
			return nil
		}
		if current, err := os.Readlink(localPath); err == nil && current == target {
			return nil
		}
		if err := os.Remove(localPath); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(target, localPath); err != nil {
		if isWindowsSymlinkPrivilegeError(err) {
			return fmt.Errorf("%w: %s", ErrSymlinkPrivilege, localPath)
		}
		return err
	}
	return nil
}
