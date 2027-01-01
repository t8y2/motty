package workbench

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxSFTPLastDirectories = 500

// savedSFTPLastDir records a host's last remote and local SFTP browsing folders
// and the local folder used by the upload picker. It is never synced across devices.
type savedSFTPLastDir struct {
	Remote        string    `json:"remote,omitempty"`
	Local         string    `json:"local,omitempty"`
	Upload        string    `json:"upload,omitempty"`
	Endpoint      string    `json:"endpoint,omitempty"`
	Updated       time.Time `json:"updated,omitempty"`
	RemoteUpdated time.Time `json:"remote_updated,omitempty"`
	LocalUpdated  time.Time `json:"local_updated,omitempty"`
	UploadUpdated time.Time `json:"upload_updated,omitempty"`
}

func laterSFTPLastDirTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (entry savedSFTPLastDir) latestDirectoryUpdate() time.Time {
	return laterSFTPLastDirTime(entry.UploadUpdated, laterSFTPLastDirTime(entry.RemoteUpdated, entry.LocalUpdated))
}

// normalizeSFTPLastDir fills the per-directory timestamps for entries written before
// they existed and keeps the combined Updated timestamp current for eviction.
func normalizeSFTPLastDir(entry savedSFTPLastDir) savedSFTPLastDir {
	entry.Remote = strings.TrimSpace(entry.Remote)
	entry.Endpoint = strings.TrimSpace(entry.Endpoint)
	if entry.Local != "" {
		if validLocalDirectory(entry.Local) {
			entry.Local = filepath.Clean(entry.Local)
		} else {
			entry.Local = ""
		}
	}
	if validLocalDirectory(entry.Upload) {
		entry.Upload = filepath.Clean(entry.Upload)
	} else {
		entry.Upload = ""
		entry.UploadUpdated = time.Time{}
	}
	if entry.Remote != "" && entry.RemoteUpdated.IsZero() {
		entry.RemoteUpdated = entry.Updated
	}
	if entry.Local != "" && entry.LocalUpdated.IsZero() {
		entry.LocalUpdated = entry.Updated
	}
	if entry.Remote == "" {
		entry.RemoteUpdated = time.Time{}
	}
	if entry.Local == "" {
		entry.LocalUpdated = time.Time{}
	}
	entry.Updated = laterSFTPLastDirTime(entry.Updated, entry.latestDirectoryUpdate())
	return entry
}

func sftpLastDirKey(host Host, address string) string {
	if host.ID == localHostID || host.isWSL() || host.isLocalShell() || host.Protocol == protocolFTP && host.PromptCredentials {
		return ""
	}
	if host.CatalogID != "" {
		return host.CatalogID
	}
	return strings.TrimSpace(address)
}

func cleanSFTPLastDirectories(saved map[string]savedSFTPLastDir) map[string]savedSFTPLastDir {
	if len(saved) == 0 {
		return nil
	}
	cleaned := make(map[string]savedSFTPLastDir, len(saved))
	for key, entry := range saved {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		entry = normalizeSFTPLastDir(entry)
		if entry.Remote == "" && entry.Local == "" && entry.Upload == "" {
			continue
		}
		cleaned[key] = entry
	}
	if len(cleaned) == 0 {
		return nil
	}
	pruneSFTPLastDirectories(cleaned)
	return cleaned
}

func cloneSFTPLastDirectories(dirs map[string]savedSFTPLastDir) map[string]savedSFTPLastDir {
	if len(dirs) == 0 {
		return nil
	}
	return maps.Clone(dirs)
}

func pruneSFTPLastDirectories(dirs map[string]savedSFTPLastDir) {
	for len(dirs) > maxSFTPLastDirectories {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for key, entry := range dirs {
			if first || entry.Updated.Before(oldestTime) || (entry.Updated.Equal(oldestTime) && key < oldestKey) {
				oldestKey = key
				oldestTime = entry.Updated
				first = false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(dirs, oldestKey)
	}
}

func (state *State) rememberSFTPLastRemote(host Host, address, remotePath string) {
	if state.restoring {
		return
	}
	key := sftpLastDirKey(host, address)
	remotePath = strings.TrimSpace(remotePath)
	address = strings.TrimSpace(address)
	if key == "" || remotePath == "" {
		return
	}
	if state.sftpLastDirs == nil {
		state.sftpLastDirs = make(map[string]savedSFTPLastDir)
	}
	existing, exists := state.sftpLastDirs[key]
	next := normalizeSFTPLastDir(existing)
	next.Remote = remotePath
	next.Endpoint = address
	now := state.wallNow().UTC()
	next.RemoteUpdated = now
	next.Updated = next.latestDirectoryUpdate()
	if exists && next == existing {
		return
	}
	state.sftpLastDirs[key] = next
	pruneSFTPLastDirectories(state.sftpLastDirs)
	state.save()
}

func (state *State) rememberSFTPLastLocal(host Host, address, localPath string) {
	if state.restoring {
		return
	}
	key := sftpLastDirKey(host, address)
	if key == "" || !validLocalDirectory(localPath) {
		return
	}
	localPath = filepath.Clean(localPath)
	if state.sftpLastDirs == nil {
		state.sftpLastDirs = make(map[string]savedSFTPLastDir)
	}
	address = strings.TrimSpace(address)
	existing, exists := state.sftpLastDirs[key]
	next := normalizeSFTPLastDir(existing)
	next.Local = localPath
	if next.Endpoint == "" {
		next.Endpoint = address
	}
	now := state.wallNow().UTC()
	next.LocalUpdated = now
	next.Updated = next.latestDirectoryUpdate()
	if exists && next == existing {
		return
	}
	state.sftpLastDirs[key] = next
	pruneSFTPLastDirectories(state.sftpLastDirs)
	state.save()
}

func (state *State) rememberSFTPLastUpload(host Host, address, directory string) {
	key := sftpLastDirKey(host, address)
	if state.restoring || key == "" {
		return
	}
	directory = existingLocalDirectory(directory)
	if directory == "" {
		return
	}
	existing := state.sftpLastDirs[key]
	next := normalizeSFTPLastDir(existing)
	next.Upload = directory
	next.UploadUpdated = state.wallNow().UTC()
	next.Updated = next.latestDirectoryUpdate()
	if next == existing {
		return
	}
	if state.sftpLastDirs == nil {
		state.sftpLastDirs = make(map[string]savedSFTPLastDir)
	}
	state.sftpLastDirs[key] = next
	pruneSFTPLastDirectories(state.sftpLastDirs)
	state.save()
}

func (state *State) lastSFTPUploadDir(host Host, address string) string {
	entry := state.sftpLastDirs[sftpLastDirKey(host, address)]
	return existingLocalDirectory(entry.Upload)
}

func (state *State) lastSFTPRemoteDir(host Host, address string) string {
	key := sftpLastDirKey(host, address)
	if key == "" {
		return ""
	}
	entry, ok := state.sftpLastDirs[key]
	if !ok || entry.Remote == "" {
		return ""
	}
	address = strings.TrimSpace(address)
	if entry.Endpoint != "" && address != "" && entry.Endpoint != address {
		return ""
	}
	return entry.Remote
}

func (state *State) lastSFTPLocalDir(host Host, address string) string {
	key := sftpLastDirKey(host, address)
	if key == "" {
		return ""
	}
	entry, ok := state.sftpLastDirs[key]
	if !ok || entry.Local == "" || !validLocalDirectory(entry.Local) {
		return ""
	}
	dir := filepath.Clean(entry.Local)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return ""
	}
	return dir
}
