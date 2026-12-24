//go:build unix

package workbench

import (
	"os"
	"os/user"
	"strconv"
	"sync"
	"syscall"

	"motty/internal/sftpclient"
)

var localOwnershipCache struct {
	mu     sync.RWMutex
	users  map[uint32]string
	groups map[uint32]string
}

// fillLocalOwnership populates UID, GID, and resolved user/group names from
// Unix stat metadata. Name lookups are cached process-wide so scanning large
// local directories avoids repeated account lookups.
func fillLocalOwnership(entry *sftpclient.Entry, info os.FileInfo) {
	if entry == nil || info == nil {
		return
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return
	}
	entry.UID = stat.Uid
	entry.GID = stat.Gid
	entry.HasOwner = true
	entry.Owner = lookupLocalUserName(stat.Uid)
	entry.Group = lookupLocalGroupName(stat.Gid)
}

func lookupLocalUserName(uid uint32) string {
	localOwnershipCache.mu.RLock()
	name, ok := localOwnershipCache.users[uid]
	localOwnershipCache.mu.RUnlock()
	if ok {
		return name
	}
	if account, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && account != nil {
		name = account.Username
	}
	localOwnershipCache.mu.Lock()
	if localOwnershipCache.users == nil {
		localOwnershipCache.users = make(map[uint32]string)
	}
	localOwnershipCache.users[uid] = name
	localOwnershipCache.mu.Unlock()
	return name
}

func lookupLocalGroupName(gid uint32) string {
	localOwnershipCache.mu.RLock()
	name, ok := localOwnershipCache.groups[gid]
	localOwnershipCache.mu.RUnlock()
	if ok {
		return name
	}
	if group, err := user.LookupGroupId(strconv.FormatUint(uint64(gid), 10)); err == nil && group != nil {
		name = group.Name
	}
	localOwnershipCache.mu.Lock()
	if localOwnershipCache.groups == nil {
		localOwnershipCache.groups = make(map[uint32]string)
	}
	localOwnershipCache.groups[gid] = name
	localOwnershipCache.mu.Unlock()
	return name
}
