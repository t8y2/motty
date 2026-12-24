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

type localOwnershipResolver struct {
	missedUsers  map[uint32]struct{}
	missedGroups map[uint32]struct{}
}

// fill populates UID, GID, and resolved user/group names from Unix stat
// metadata. Successful lookups are cached process-wide, while misses are only
// deduplicated within a single directory scan so transient NSS/directory
// failures recover on refresh without causing repeated lookups in large folders.
func (r *localOwnershipResolver) fill(entry *sftpclient.Entry, info os.FileInfo) {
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
	entry.Owner = r.lookupUserName(stat.Uid)
	entry.Group = r.lookupGroupName(stat.Gid)
}

func (r *localOwnershipResolver) lookupUserName(uid uint32) string {
	localOwnershipCache.mu.RLock()
	name, ok := localOwnershipCache.users[uid]
	localOwnershipCache.mu.RUnlock()
	if ok {
		return name
	}
	if _, missed := r.missedUsers[uid]; missed {
		return ""
	}
	if account, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && account != nil && account.Username != "" {
		name = account.Username
		localOwnershipCache.mu.Lock()
		if localOwnershipCache.users == nil {
			localOwnershipCache.users = make(map[uint32]string)
		}
		localOwnershipCache.users[uid] = name
		localOwnershipCache.mu.Unlock()
		return name
	}
	if r.missedUsers == nil {
		r.missedUsers = make(map[uint32]struct{})
	}
	r.missedUsers[uid] = struct{}{}
	return ""
}

func (r *localOwnershipResolver) lookupGroupName(gid uint32) string {
	localOwnershipCache.mu.RLock()
	name, ok := localOwnershipCache.groups[gid]
	localOwnershipCache.mu.RUnlock()
	if ok {
		return name
	}
	if _, missed := r.missedGroups[gid]; missed {
		return ""
	}
	if group, err := user.LookupGroupId(strconv.FormatUint(uint64(gid), 10)); err == nil && group != nil && group.Name != "" {
		name = group.Name
		localOwnershipCache.mu.Lock()
		if localOwnershipCache.groups == nil {
			localOwnershipCache.groups = make(map[uint32]string)
		}
		localOwnershipCache.groups[gid] = name
		localOwnershipCache.mu.Unlock()
		return name
	}
	if r.missedGroups == nil {
		r.missedGroups = make(map[uint32]struct{})
	}
	r.missedGroups[gid] = struct{}{}
	return ""
}
