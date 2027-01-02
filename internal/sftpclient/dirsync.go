package sftpclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultSyncMaxEntries    = 200_000
	defaultSyncMaxDepth      = 64
	defaultSyncTimeTolerance = 2 * time.Second
	syncProgressInterval     = 50 * time.Millisecond
)

// ErrSyncDestChanged reports that a destination entry changed (type, size, or
// modification time) after comparison, so a destructive operation was aborted.
var ErrSyncDestChanged = errors.New("sftp: destination changed since comparison")

// ErrSyncSourceChanged reports that a source file changed since comparison
// (for example, truncated, modified, or replaced) or did not stage the expected
// byte count, so publication was aborted to preserve the destination.
var ErrSyncSourceChanged = errors.New("sftp: source changed since comparison")

// ErrSyncRootsOverlap reports that the source and destination roots resolve to
// the same physical directory or one is physically nested inside the other
// (including via symlinks or bind mounts).
var ErrSyncRootsOverlap = errors.New("sftp: source and destination roots overlap")

// ErrSyncRootIdentityUnverified reports that physical root identity could not
// be established for both sides, so destructive sync operations were disabled.
var ErrSyncRootIdentityUnverified = errors.New("sftp: root identity could not be established; destructive sync disabled")

var syncPrunedSystemDirs = []string{"/proc", "/sys", "/dev"}

// SyncDirection selects which side is the authoritative source of a one-way
// directory sync.
type SyncDirection uint8

const (
	SyncAToB SyncDirection = iota
	SyncBToA
)

// DiffStatus classifies one relative path relative to the active sync direction.
type DiffStatus uint8

const (
	DiffNew DiffStatus = iota + 1
	DiffChanged
	DiffMissing
)

// SyncAction describes what executing the sync plan will do for one item.
type SyncAction uint8

const (
	SyncActionNone SyncAction = iota
	SyncActionCopy
	SyncActionUpdate
	SyncActionDelete
)

// SyncItemState tracks execution progress for one planned item.
type SyncItemState uint8

const (
	SyncItemPending SyncItemState = iota
	SyncItemRunning
	SyncItemDone
	SyncItemFailed
	SyncItemSkipped
)

// SyncSide identifies one directory endpoint (either an SFTP server or a local
// directory) for recursive comparison and sync.
type SyncSide struct {
	Root       string
	Local      bool
	HostID     string // optional remote host identity (e.g. verified SSH host key fingerprint)
	OpenRemote RemoteSource
}

// SyncEntry is the normalized metadata of one regular file or directory found
// during a recursive comparison walk.
type SyncEntry struct {
	RelPath string
	Size    int64
	Mode    os.FileMode
	ModTime time.Time
	IsDir   bool
}

// SyncDiffRecord holds the raw comparison pair for a relative path that differs
// between side A and side B, independent of sync direction.
type SyncDiffRecord struct {
	RelPath string
	SideA   *SyncEntry
	SideB   *SyncEntry
}

// CompareOptions bounds and filters a recursive directory comparison.
type CompareOptions struct {
	Excludes      []string
	TimeTolerance time.Duration
	MaxEntries    int
	MaxDepth      int
	Progress      func(CompareProgress)
}

// CompareProgress reports incremental scan counts while both sides are walked.
type CompareProgress struct {
	EntriesA int
	EntriesB int
	FoldersA int
	FoldersB int
}

// CompareResult is the direction-independent outcome of comparing two directory
// trees. BuildSyncPlan projects it onto A->B or B->A without re-scanning.
type CompareResult struct {
	RootA                string
	RootB                string
	Records              []SyncDiffRecord
	IdenticalFiles       int
	IdenticalDirs        int
	SkippedSymlinks      int
	SummaryA             WalkSummary
	SummaryB             WalkSummary
	UnreadableDirsA      []string
	UnreadableDirsB      []string
	SkippedPathsA        []string
	SkippedPathsB        []string
	CaseConflictPaths    []string
	RootIdentityVerified bool
}

// SyncPlanItem is one actionable (or informational kept) entry in the sync
// preview list.
type SyncPlanItem struct {
	RelPath      string
	IsDir        bool
	Status       DiffStatus
	Action       SyncAction
	TypeMismatch bool
	Source       *SyncEntry
	Dest         *SyncEntry
	Selected     bool
	State        SyncItemState
	BytesDone    int64
	BytesTotal   int64
	Err          string
}

// SyncItemEvent notifies the caller of per-item progress or state transitions
// during ExecuteSync.
type SyncItemEvent struct {
	RelPath    string
	State      SyncItemState
	BytesDone  int64
	BytesTotal int64
	Err        string
}

// SyncRunSummary summarizes one completed or canceled ExecuteSync pass.
type SyncRunSummary struct {
	Total     int
	Succeeded int
	Failed    int
	Skipped   int
	BytesDone int64
	Canceled  bool
}

// ExcludeMatcher matches relative POSIX paths against user-provided exclude
// patterns (such as ".git", ".svn", "build/", "*.tmp", "src/dist").
type ExcludeMatcher struct {
	patterns []excludePattern
}

type excludePattern struct {
	raw     string
	dirOnly bool
	hasPath bool
}

// ParseExcludePatterns splits a comma-, semicolon-, or newline-separated string
// of exclude patterns into cleaned non-empty patterns.
func ParseExcludePatterns(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		trimmed := strings.TrimSpace(field)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// NewExcludeMatcher compiles exclude patterns into a matcher. Invalid glob
// patterns fall back to literal segment/path comparison so user input never
// crashes a scan.
func NewExcludeMatcher(patterns []string) ExcludeMatcher {
	compiled := make([]excludePattern, 0, len(patterns))
	for _, raw := range patterns {
		p := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
		if p == "" {
			continue
		}
		dirOnly := strings.HasSuffix(p, "/")
		p = strings.TrimRight(p, "/")
		p = strings.TrimLeft(p, "/")
		if p == "" {
			continue
		}
		compiled = append(compiled, excludePattern{
			raw:     p,
			dirOnly: dirOnly,
			hasPath: strings.ContainsRune(p, '/'),
		})
	}
	return ExcludeMatcher{patterns: compiled}
}

// MatchBase reports whether a single path segment (file or directory name)
// matches a basename-only exclude pattern.
func (m ExcludeMatcher) MatchBase(name string, isDir bool) bool {
	for _, pat := range m.patterns {
		if pat.hasPath {
			continue
		}
		if pat.dirOnly && !isDir {
			continue
		}
		if matchGlobSegment(pat.raw, name) {
			return true
		}
	}
	return false
}

// Match reports whether the slash-separated relative path rel should be
// excluded. Any ancestor directory matching a pattern excludes its subtree.
func (m ExcludeMatcher) Match(rel string, isDir bool) bool {
	if len(m.patterns) == 0 || rel == "" {
		return false
	}
	rel = strings.TrimPrefix(path.Clean(strings.ReplaceAll(rel, `\`, "/")), "/")
	if rel == "." || rel == "" {
		return false
	}
	segments := strings.Split(rel, "/")
	for _, pat := range m.patterns {
		if !pat.hasPath {
			for idx, seg := range segments {
				segIsDir := isDir || idx < len(segments)-1
				if pat.dirOnly && !segIsDir {
					continue
				}
				if matchGlobSegment(pat.raw, seg) {
					return true
				}
			}
			continue
		}
		// Check the full path and every directory prefix of rel.
		prefix := ""
		for idx, seg := range segments {
			if idx == 0 {
				prefix = seg
			} else {
				prefix += "/" + seg
			}
			prefixIsDir := isDir || idx < len(segments)-1
			if pat.dirOnly && !prefixIsDir {
				continue
			}
			if matchPathPattern(pat.raw, prefix) {
				return true
			}
		}
	}
	return false
}

func matchGlobSegment(pattern, name string) bool {
	matched, err := path.Match(pattern, name)
	if err != nil {
		return pattern == name
	}
	return matched
}

// matchPathPattern matches slash-separated pattern against rel, supporting "**"
// to match zero or more path segments.
func matchPathPattern(pattern, rel string) bool {
	if !strings.Contains(pattern, "**") {
		return matchGlobSegment(pattern, rel)
	}
	patSegs := strings.Split(pattern, "/")
	relSegs := strings.Split(rel, "/")
	return matchSegments(patSegs, relSegs)
}

func matchSegments(pat, rel []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			pat = pat[1:]
			if len(pat) == 0 {
				return true
			}
			for i := 0; i <= len(rel); i++ {
				if matchSegments(pat, rel[i:]) {
					return true
				}
			}
			return false
		}
		if len(rel) == 0 || !matchGlobSegment(pat[0], rel[0]) {
			return false
		}
		pat = pat[1:]
		rel = rel[1:]
	}
	return len(rel) == 0
}

// CompareDirectories recursively walks both sides in parallel and computes
// every difference between their trees, skipping excluded paths and symlinks.
func CompareDirectories(ctx context.Context, sideA, sideB SyncSide, opts CompareOptions) (CompareResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if sideA.Root == "" || sideB.Root == "" {
		return CompareResult{}, errors.New("sftp: both directories must be specified")
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = defaultSyncMaxEntries
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = defaultSyncMaxDepth
	}
	if opts.TimeTolerance <= 0 {
		opts.TimeTolerance = defaultSyncTimeTolerance
	}
	matcher := NewExcludeMatcher(opts.Excludes)

	var (
		mu       sync.Mutex
		progress CompareProgress
		lastEmit time.Time
	)
	emitProgress := func(force bool) {
		if opts.Progress == nil {
			return
		}
		mu.Lock()
		now := time.Now()
		if !force && now.Sub(lastEmit) < syncProgressInterval {
			mu.Unlock()
			return
		}
		lastEmit = now
		snap := progress
		mu.Unlock()
		opts.Progress(snap)
	}

	// Open both remote connections up front so we can verify physical root
	// ancestry before scanning any directory entries.
	var remA, remB Remote
	if !sideA.Local {
		if sideA.OpenRemote == nil {
			return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, fmt.Errorf("side A (%s): sftp: remote connection is unavailable", sideA.Root)
		}
		opened, err := sideA.OpenRemote()
		if err != nil {
			return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, fmt.Errorf("side A (%s): %w", sideA.Root, err)
		}
		var once sync.Once
		release := func() { once.Do(func() { _ = opened.Close() }) }
		defer release()
		defer context.AfterFunc(ctx, release)()
		remA = opened
	}
	if !sideB.Local {
		if sideB.OpenRemote == nil {
			return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, fmt.Errorf("side B (%s): sftp: remote connection is unavailable", sideB.Root)
		}
		opened, err := sideB.OpenRemote()
		if err != nil {
			return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, fmt.Errorf("side B (%s): %w", sideB.Root, err)
		}
		var once sync.Once
		release := func() { once.Do(func() { _ = opened.Close() }) }
		defer release()
		defer context.AfterFunc(ctx, release)()
		remB = opened
	}

	rootsVerified, overlapErr := checkSyncRootsOverlap(sideA, remA, sideB, remB)
	if overlapErr != nil {
		return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, overlapErr
	}

	type walkSideResult struct {
		entries    map[string]SyncEntry
		unreadable []string
		skipped    []string
		symlinks   int
		summary    WalkSummary
		err        error
	}

	walkOne := func(side SyncSide, remote Remote, isA bool) walkSideResult {
		root := cleanSideRoot(side)
		tracked := &trackingDirReader{local: side.Local, root: root}
		var reader DirReader
		if side.Local {
			reader = syncLocalDirReader{
				readDir: localSyncReadDir,
				onIncomplete: func(dir string) {
					tracked.recordPartialFailure(dir)
				},
			}
		} else {
			reader = remote
		}

		join := func(dir, name string) string { return path.Join(dir, name) }
		parallel := remoteScanParallel
		if side.Local {
			join = func(dir, name string) string { return filepath.Join(dir, name) }
			parallel = 2
		} else if IsApproximate(reader.(Remote)) {
			parallel = 1
		}

		tracked.inner = reader
		entries := make(map[string]SyncEntry)
		var skipped []string
		symlinks := 0
		walkOpts := WalkOptions{
			Join:       join,
			MaxEntries: opts.MaxEntries,
			MaxDepth:   opts.MaxDepth,
			Parallel:   parallel,
			Skip: func(info os.FileInfo) bool {
				return matcher.MatchBase(info.Name(), info.Mode().Type() == os.ModeDir)
			},
			Prune: func(absDir string) bool {
				rel := relativeFromRoot(side.Local, root, absDir)
				if !side.Local && slices.Contains(syncPrunedSystemDirs, path.Clean(absDir)) {
					if validSyncRelPath(rel) {
						skipped = append(skipped, rel)
					}
					return true
				}
				return rel != "" && matcher.Match(rel, true)
			},
		}

		summary := Walk(ctx, tracked, root, walkOpts, func(found []Found) {
			if len(found) == 0 {
				return
			}
			added := 0
			for _, item := range found {
				rel := item.Entry.Name
				if item.Dir != "" {
					if side.Local {
						rel = filepath.ToSlash(filepath.Join(item.Dir, item.Entry.Name))
					} else {
						rel = path.Join(item.Dir, item.Entry.Name)
					}
				}
				if item.Entry.Mode&os.ModeSymlink != 0 {
					symlinks++
					if validSyncRelPath(rel) {
						skipped = append(skipped, rel)
					}
					continue
				}
				isDir := item.Entry.Mode.Type() == os.ModeDir
				if !isDir && !item.Entry.Mode.IsRegular() {
					if validSyncRelPath(rel) {
						skipped = append(skipped, rel)
					}
					continue
				}
				if !validSyncRelPath(rel) || matcher.Match(rel, isDir) {
					continue
				}
				entries[rel] = SyncEntry{
					RelPath: rel,
					Size:    item.Entry.Size,
					Mode:    item.Entry.Mode,
					ModTime: item.Entry.ModTime,
					IsDir:   isDir,
				}
				added++
			}
			if added > 0 {
				mu.Lock()
				if isA {
					progress.EntriesA += added
					progress.FoldersA++
				} else {
					progress.EntriesB += added
					progress.FoldersB++
				}
				mu.Unlock()
				emitProgress(false)
			}
		})
		summary.Failed += tracked.partialFailedCount()
		unreadable := tracked.failedDirs()
		if len(skipped) > 0 {
			slices.Sort(skipped)
			skipped = slices.Compact(skipped)
		}
		if summary.RootErr != nil {
			return walkSideResult{entries: entries, unreadable: unreadable, skipped: skipped, symlinks: symlinks, summary: summary, err: summary.RootErr}
		}
		return walkSideResult{entries: entries, unreadable: unreadable, skipped: skipped, symlinks: symlinks, summary: summary}
	}

	var resA, resB walkSideResult
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		resA = walkOne(sideA, remA, true)
	}()
	go func() {
		defer wg.Done()
		resB = walkOne(sideB, remB, false)
	}()
	wg.Wait()
	emitProgress(true)

	if ctx.Err() != nil {
		return CompareResult{
			RootA:    cleanSideRoot(sideA),
			RootB:    cleanSideRoot(sideB),
			SummaryA: resA.summary,
			SummaryB: resB.summary,
		}, ErrCanceled
	}
	if resA.err != nil {
		return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, fmt.Errorf("side A (%s): %w", sideA.Root, resA.err)
	}
	if resB.err != nil {
		return CompareResult{RootA: cleanSideRoot(sideA), RootB: cleanSideRoot(sideB)}, fmt.Errorf("side B (%s): %w", sideB.Root, resB.err)
	}

	result := CompareResult{
		RootA:                cleanSideRoot(sideA),
		RootB:                cleanSideRoot(sideB),
		SkippedSymlinks:      resA.symlinks + resB.symlinks,
		SummaryA:             resA.summary,
		SummaryB:             resB.summary,
		UnreadableDirsA:      resA.unreadable,
		UnreadableDirsB:      resB.unreadable,
		SkippedPathsA:        resA.skipped,
		SkippedPathsB:        resB.skipped,
		CaseConflictPaths:    collectCaseConflictPaths(resA.entries, resB.entries, resA.skipped, resB.skipped),
		RootIdentityVerified: rootsVerified,
	}

	seen := make(map[string]struct{}, len(resA.entries)+len(resB.entries))
	for rel, entryA := range resA.entries {
		seen[rel] = struct{}{}
		entryB, existsB := resB.entries[rel]
		if !existsB {
			aCopy := entryA
			result.Records = append(result.Records, SyncDiffRecord{RelPath: rel, SideA: &aCopy})
			continue
		}
		if entriesEqual(entryA, entryB, opts.TimeTolerance) {
			if entryA.IsDir {
				result.IdenticalDirs++
			} else {
				result.IdenticalFiles++
			}
			continue
		}
		aCopy, bCopy := entryA, entryB
		result.Records = append(result.Records, SyncDiffRecord{RelPath: rel, SideA: &aCopy, SideB: &bCopy})
	}
	for rel, entryB := range resB.entries {
		if _, ok := seen[rel]; ok {
			continue
		}
		bCopy := entryB
		result.Records = append(result.Records, SyncDiffRecord{RelPath: rel, SideB: &bCopy})
	}

	slices.SortFunc(result.Records, func(a, b SyncDiffRecord) int {
		if c := compareFold(a.RelPath, b.RelPath); c != 0 {
			return c
		}
		return strings.Compare(a.RelPath, b.RelPath)
	})
	return result, nil
}

// SourceIncomplete reports whether the authoritative source side failed to read
// one or more subfolders, hit a walk bound (MaxEntries/MaxDepth), or was
// canceled. When true, missing entries on the source cannot be distinguished
// from unread entries, so destination deletion must be disabled.
func (r CompareResult) SourceIncomplete(direction SyncDirection) bool {
	s := r.SummaryA
	if direction == SyncBToA {
		s = r.SummaryB
	}
	return walkSummaryIncomplete(s)
}

// Incomplete reports whether either side's recursive scan failed on any
// subfolder, hit a walk bound, or was canceled.
func (r CompareResult) Incomplete() bool {
	return walkSummaryIncomplete(r.SummaryA) || walkSummaryIncomplete(r.SummaryB)
}

func walkSummaryIncomplete(s WalkSummary) bool {
	return s.Failed > 0 || s.Truncated || s.Canceled || s.RootErr != nil
}

func foldSyncPath(rel string) string {
	return strings.ToLower(path.Clean(rel))
}

func collectCaseConflictPaths(entriesA, entriesB map[string]SyncEntry, skippedA, skippedB []string) []string {
	firstSpelling := make(map[string]string, len(entriesA)+len(entriesB)+len(skippedA)+len(skippedB))
	var conflicts []string
	conflictSet := map[string]struct{}{}
	recordPath := func(rel string) {
		rel = path.Clean(rel)
		if !validSyncRelPath(rel) {
			return
		}
		// Check every prefix segment as well as the full path so a case-only
		// directory difference (e.g. Docs/a.txt vs docs/b.txt) protects the
		// entire aliased subtree on case-insensitive destinations.
		for cur := rel; cur != "." && cur != "/" && cur != ""; cur = path.Dir(cur) {
			folded := foldSyncPath(cur)
			if prev, exists := firstSpelling[folded]; !exists {
				firstSpelling[folded] = cur
			} else if prev != cur {
				if _, seen := conflictSet[folded]; !seen {
					conflictSet[folded] = struct{}{}
					conflicts = append(conflicts, folded)
				}
			}
			if !strings.ContainsRune(cur, '/') {
				break
			}
		}
	}
	for rel := range entriesA {
		recordPath(rel)
	}
	for rel := range entriesB {
		recordPath(rel)
	}
	for _, rel := range skippedA {
		recordPath(rel)
	}
	for _, rel := range skippedB {
		recordPath(rel)
	}
	if len(conflicts) == 0 {
		return nil
	}
	slices.Sort(conflicts)
	return slices.Compact(conflicts)
}

func pathMatchesAnyPrefixFold(rel string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return false
	}
	relFold := foldSyncPath(rel)
	for _, p := range prefixes {
		if p == "" {
			return true
		}
		pFold := foldSyncPath(p)
		if relFold == pFold || strings.HasPrefix(relFold, pFold+"/") {
			return true
		}
	}
	return false
}

// SourceDirUnreadable reports whether rel (or an ancestor directory) failed to
// read on the authoritative source side during comparison. Matching is
// case-folded so an unreadable directory protects case-aliasing paths on
// case-insensitive destinations too.
func (r CompareResult) SourceDirUnreadable(direction SyncDirection, rel string) bool {
	dirs := r.UnreadableDirsA
	if direction == SyncBToA {
		dirs = r.UnreadableDirsB
	}
	return pathMatchesAnyPrefixFold(rel, dirs)
}

// PathProtectedBySkip reports whether rel equals or descends from any skipped
// path (such as a symlink, special file, or pruned system directory) on either
// side of the comparison, matched case-insensitively so skipped paths protect
// case-aliasing entries on case-insensitive destinations too.
func (r CompareResult) PathProtectedBySkip(rel string) bool {
	return pathMatchesAnyPrefixFold(rel, r.SkippedPathsA) || pathMatchesAnyPrefixFold(rel, r.SkippedPathsB)
}

// PathHasCaseConflict reports whether rel (or one of its parent directories)
// differs only in letter case from another entry or skipped path in the
// comparison and could therefore alias on a case-insensitive destination.
func (r CompareResult) PathHasCaseConflict(rel string) bool {
	return pathMatchesAnyPrefixFold(rel, r.CaseConflictPaths)
}

// PathProtected reports whether rel must remain non-actionable because it
// collides with a skipped path or a case-aliasing path.
func (r CompareResult) PathProtected(rel string) bool {
	return r.PathProtectedBySkip(rel) || r.PathHasCaseConflict(rel)
}

// DestructiveBlocked reports whether deletions and destructive type
// replacements must be disabled for direction (either because the source scan
// was incomplete or because physical root identity could not be established).
func (r CompareResult) DestructiveBlocked(direction SyncDirection) bool {
	return r.SourceIncomplete(direction) || !r.RootIdentityVerified
}

// BuildSyncPlan converts a direction-independent CompareResult into an ordered
// preview of planned transfers and optional deletions for one direction.
// Deletions are disabled when deleteExtra is false OR when the source scan was
// incomplete (unreadable or truncated subtrees) OR when physical root identity
// could not be verified: items missing on the source remain visible as
// DiffMissing with SyncActionNone so users can inspect them without risking
// unintended data loss. Destructive type replacements (such as replacing an
// existing destination file with a source directory) are also disabled when
// destructive sync is blocked or the source directory could not be read. Paths
// equal to or descending from a skipped entry (symlink, special file, or pruned
// system directory) or a case-aliasing conflict are protected in both
// directions.
func BuildSyncPlan(result CompareResult, direction SyncDirection, deleteExtra bool) []SyncPlanItem {
	destructiveBlocked := result.DestructiveBlocked(direction)
	allowDelete := deleteExtra && !destructiveBlocked
	var blockedTypeMismatch []string
	for _, rec := range result.Records {
		src, dst := rec.SideA, rec.SideB
		if direction == SyncBToA {
			src, dst = rec.SideB, rec.SideA
		}
		if src != nil && dst != nil && src.IsDir != dst.IsDir {
			if result.PathProtected(rec.RelPath) || destructiveBlocked || result.SourceDirUnreadable(direction, rec.RelPath) {
				blockedTypeMismatch = append(blockedTypeMismatch, rec.RelPath)
			}
		}
	}
	items := make([]SyncPlanItem, 0, len(result.Records))
	for _, rec := range result.Records {
		src, dst := rec.SideA, rec.SideB
		if direction == SyncBToA {
			src, dst = rec.SideB, rec.SideA
		}
		protected := result.PathProtected(rec.RelPath) || pathMatchesAnyPrefixFold(rec.RelPath, blockedTypeMismatch)
		item := SyncPlanItem{
			RelPath: rec.RelPath,
			Source:  src,
			Dest:    dst,
			State:   SyncItemPending,
		}
		switch {
		case src != nil && dst == nil:
			item.Status = DiffNew
			item.IsDir = src.IsDir
			if protected {
				item.Action = SyncActionNone
				item.Selected = false
			} else {
				item.Action = SyncActionCopy
				item.Selected = true
				if !src.IsDir {
					item.BytesTotal = src.Size
				}
			}
		case src != nil && dst != nil:
			item.Status = DiffChanged
			item.IsDir = src.IsDir
			item.TypeMismatch = src.IsDir != dst.IsDir
			if protected || (item.TypeMismatch && (destructiveBlocked || result.SourceDirUnreadable(direction, rec.RelPath))) {
				// Never destroy an existing destination file/directory when the
				// source tree is incomplete, root identity is unverified, the
				// replacing directory could not be read, or the path collides
				// with a skipped or case-aliased entry.
				item.Action = SyncActionNone
				item.Selected = false
			} else {
				item.Action = SyncActionUpdate
				item.Selected = true
				if !src.IsDir {
					item.BytesTotal = src.Size
				}
			}
		case src == nil && dst != nil:
			item.Status = DiffMissing
			item.IsDir = dst.IsDir
			if allowDelete && !protected {
				item.Action = SyncActionDelete
				item.Selected = true
			} else {
				item.Action = SyncActionNone
				item.Selected = false
			}
		}
		items = append(items, item)
	}
	return items
}

// ExecuteSync performs all selected items from plan, streaming file bytes
// directly in memory between source and destination without writing temporary
// copies on this computer when syncing two remote servers.
//
// Execution order is safe by construction:
//  1. Create directories (shallowest first)
//  2. Copy and update regular files (ensuring parent directories exist)
//  3. Delete extra regular files
//  4. Remove extra directories (deepest first; non-empty directories are left intact)
//
// Individual item failures are reported via onEvent and do not stop remaining
// items, so the caller can display errors and retry only failed items.
func ExecuteSync(ctx context.Context, sourceSide, destSide SyncSide, items []SyncPlanItem, onEvent func(SyncItemEvent)) SyncRunSummary {
	if ctx == nil {
		ctx = context.Background()
	}
	var summary SyncRunSummary

	// Filter to selected, actionable items and group by execution phase.
	var (
		copyDirs  []SyncPlanItem
		copyFiles []SyncPlanItem
		delFiles  []SyncPlanItem
		delDirs   []SyncPlanItem
	)
	for _, item := range items {
		if !item.Selected || item.Action == SyncActionNone {
			continue
		}
		if !item.TypeMismatch && item.Dest != nil && item.IsDir != item.Dest.IsDir {
			item.TypeMismatch = true
		}
		switch item.Action {
		case SyncActionCopy, SyncActionUpdate:
			if item.IsDir {
				copyDirs = append(copyDirs, item)
			} else {
				copyFiles = append(copyFiles, item)
			}
		case SyncActionDelete:
			if item.IsDir {
				delDirs = append(delDirs, item)
			} else {
				delFiles = append(delFiles, item)
			}
		}
	}

	sortShallowFirst := func(list []SyncPlanItem) {
		slices.SortFunc(list, func(a, b SyncPlanItem) int {
			da, db := strings.Count(a.RelPath, "/"), strings.Count(b.RelPath, "/")
			if da != db {
				return da - db
			}
			return strings.Compare(a.RelPath, b.RelPath)
		})
	}
	sortDeepFirst := func(list []SyncPlanItem) {
		slices.SortFunc(list, func(a, b SyncPlanItem) int {
			da, db := strings.Count(a.RelPath, "/"), strings.Count(b.RelPath, "/")
			if da != db {
				return db - da
			}
			return strings.Compare(b.RelPath, a.RelPath)
		})
	}
	sortShallowFirst(copyDirs)
	sortShallowFirst(copyFiles)
	sortDeepFirst(delFiles)
	sortDeepFirst(delDirs)

	// Group file-to-directory type replacements with all selected descendants
	// under them so the entire selected replacement subtree is staged before
	// moving or removing the original destination file.
	type fileToDirGroup struct {
		root       SyncPlanItem
		childDirs  []SyncPlanItem
		childFiles []SyncPlanItem
	}
	// Group directory-to-file type replacements with all selected descendant
	// deletions under them so the colliding directory and its descendants are
	// validated and replaced as a single rollback-safe unit; if replacement
	// fails for any reason, the old directory tree remains intact.
	type dirToFileGroup struct {
		root     SyncPlanItem
		delFiles []SyncPlanItem
		delDirs  []SyncPlanItem
	}
	var (
		regularDirs     []SyncPlanItem
		regularFiles    []SyncPlanItem
		replaceGroups   []fileToDirGroup
		dirToFileGroups []dirToFileGroup
	)
	for _, dirItem := range copyDirs {
		if dirItem.TypeMismatch {
			replaceGroups = append(replaceGroups, fileToDirGroup{root: dirItem})
		} else {
			regularDirs = append(regularDirs, dirItem)
		}
	}
	attachToGroup := func(rel string) int {
		for gi := range replaceGroups {
			if strings.HasPrefix(rel, replaceGroups[gi].root.RelPath+"/") {
				return gi
			}
		}
		return -1
	}
	if len(replaceGroups) > 0 {
		filteredDirs := regularDirs[:0]
		for _, dirItem := range regularDirs {
			if gi := attachToGroup(dirItem.RelPath); gi >= 0 {
				replaceGroups[gi].childDirs = append(replaceGroups[gi].childDirs, dirItem)
			} else {
				filteredDirs = append(filteredDirs, dirItem)
			}
		}
		regularDirs = filteredDirs
		for _, fileItem := range copyFiles {
			if gi := attachToGroup(fileItem.RelPath); gi >= 0 {
				replaceGroups[gi].childFiles = append(replaceGroups[gi].childFiles, fileItem)
			} else if fileItem.TypeMismatch {
				dirToFileGroups = append(dirToFileGroups, dirToFileGroup{root: fileItem})
			} else {
				regularFiles = append(regularFiles, fileItem)
			}
		}
	} else {
		for _, fileItem := range copyFiles {
			if fileItem.TypeMismatch {
				dirToFileGroups = append(dirToFileGroups, dirToFileGroup{root: fileItem})
			} else {
				regularFiles = append(regularFiles, fileItem)
			}
		}
	}
	if len(dirToFileGroups) > 0 {
		attachDeleteToGroup := func(rel string) int {
			for gi := range dirToFileGroups {
				if strings.HasPrefix(rel, dirToFileGroups[gi].root.RelPath+"/") {
					return gi
				}
			}
			return -1
		}
		filteredDelFiles := delFiles[:0]
		for _, df := range delFiles {
			if gi := attachDeleteToGroup(df.RelPath); gi >= 0 {
				dirToFileGroups[gi].delFiles = append(dirToFileGroups[gi].delFiles, df)
			} else {
				filteredDelFiles = append(filteredDelFiles, df)
			}
		}
		delFiles = filteredDelFiles
		filteredDelDirs := delDirs[:0]
		for _, dd := range delDirs {
			if gi := attachDeleteToGroup(dd.RelPath); gi >= 0 {
				dirToFileGroups[gi].delDirs = append(dirToFileGroups[gi].delDirs, dd)
			} else {
				filteredDelDirs = append(filteredDelDirs, dd)
			}
		}
		delDirs = filteredDelDirs
	}

	totalItems := len(regularDirs) + len(regularFiles) + len(delFiles) + len(delDirs)
	for _, g := range replaceGroups {
		totalItems += 1 + len(g.childDirs) + len(g.childFiles)
	}
	for _, g := range dirToFileGroups {
		totalItems += 1 + len(g.delFiles) + len(g.delDirs)
	}
	summary.Total = totalItems
	if summary.Total == 0 {
		return summary
	}

	emit := func(ev SyncItemEvent) {
		if onEvent != nil {
			onEvent(ev)
		}
	}
	failAll := func(err error) SyncRunSummary {
		msg := err.Error()
		failItem := func(item SyncPlanItem) {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: msg})
			summary.Failed++
		}
		for _, item := range regularDirs {
			failItem(item)
		}
		for _, item := range regularFiles {
			failItem(item)
		}
		for _, g := range replaceGroups {
			failItem(g.root)
			for _, c := range g.childDirs {
				failItem(c)
			}
			for _, c := range g.childFiles {
				failItem(c)
			}
		}
		for _, g := range dirToFileGroups {
			failItem(g.root)
			for _, c := range g.delFiles {
				failItem(c)
			}
			for _, c := range g.delDirs {
				failItem(c)
			}
		}
		for _, item := range delFiles {
			failItem(item)
		}
		for _, item := range delDirs {
			failItem(item)
		}
		return summary
	}

	hasDestructive := len(replaceGroups) > 0 || len(dirToFileGroups) > 0 || len(delFiles) > 0 || len(delDirs) > 0
	needSource := len(regularFiles) > 0 || len(replaceGroups) > 0 || len(dirToFileGroups) > 0 || (!sourceSide.Local && !destSide.Local)
	var srcRemote Remote
	if needSource && !sourceSide.Local {
		if sourceSide.OpenRemote == nil {
			return failAll(errors.New("sftp: source connection is unavailable"))
		}
		opened, err := sourceSide.OpenRemote()
		if err != nil {
			return failAll(fmt.Errorf("open source: %w", err))
		}
		var once sync.Once
		release := func() { once.Do(func() { _ = opened.Close() }) }
		defer release()
		defer context.AfterFunc(ctx, release)()
		srcRemote = opened
	}

	var dstRemote transferRemote
	if !destSide.Local {
		if destSide.OpenRemote == nil {
			return failAll(errors.New("sftp: destination connection is unavailable"))
		}
		opened, err := destSide.OpenRemote()
		if err != nil {
			return failAll(fmt.Errorf("open destination: %w", err))
		}
		var once sync.Once
		release := func() { once.Do(func() { _ = opened.Close() }) }
		defer release()
		defer context.AfterFunc(ctx, release)()
		tr, ok := opened.(transferRemote)
		if !ok || IsSCP(opened) {
			return failAll(errors.New("sftp: directory sync requires SFTP on the destination server"))
		}
		dstRemote = tr
	}

	// Re-verify physical root ancestry right before execution so a symlink or
	// bind mount created after comparison can never cause source data loss.
	rootsVerified, overlapErr := checkSyncRootsOverlap(sourceSide, srcRemote, destSide, dstRemote)
	if overlapErr != nil {
		return failAll(overlapErr)
	}
	if !rootsVerified && hasDestructive {
		// Root identity could not be established; refuse all destructive items
		// (type replacements and deletions) before executing them.
		unverifiedMsg := ErrSyncRootIdentityUnverified.Error()
		for _, g := range replaceGroups {
			emit(SyncItemEvent{RelPath: g.root.RelPath, State: SyncItemFailed, BytesTotal: g.root.BytesTotal, Err: unverifiedMsg})
			summary.Failed++
			for _, c := range g.childDirs {
				emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemFailed, BytesTotal: c.BytesTotal, Err: unverifiedMsg})
				summary.Failed++
			}
			for _, c := range g.childFiles {
				emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemFailed, BytesTotal: c.BytesTotal, Err: unverifiedMsg})
				summary.Failed++
			}
		}
		for _, g := range dirToFileGroups {
			emit(SyncItemEvent{RelPath: g.root.RelPath, State: SyncItemFailed, BytesTotal: g.root.BytesTotal, Err: unverifiedMsg})
			summary.Failed++
			for _, c := range g.delFiles {
				emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemFailed, BytesTotal: c.BytesTotal, Err: unverifiedMsg})
				summary.Failed++
			}
			for _, c := range g.delDirs {
				emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemFailed, BytesTotal: c.BytesTotal, Err: unverifiedMsg})
				summary.Failed++
			}
		}
		for _, item := range delFiles {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: unverifiedMsg})
			summary.Failed++
		}
		for _, item := range delDirs {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: unverifiedMsg})
			summary.Failed++
		}
		replaceGroups = nil
		dirToFileGroups = nil
		delFiles = nil
		delDirs = nil
	}

	srcRoot := cleanSideRoot(sourceSide)
	dstRoot := cleanSideRoot(destSide)

	runSingle := func(item SyncPlanItem) (stop bool) {
		if ctx.Err() != nil {
			summary.Canceled = true
			return true
		}
		if !validSyncRelPath(item.RelPath) {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: ErrPathTraversal.Error()})
			summary.Failed++
			return false
		}
		emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemRunning, BytesTotal: item.BytesTotal})

		var (
			written int64
			err     error
		)
		switch item.Action {
		case SyncActionCopy, SyncActionUpdate:
			if item.IsDir {
				err = syncEnsureDir(sourceSide.Local, srcRemote, srcRoot, destSide.Local, dstRemote, dstRoot, item)
			} else {
				written, err = syncCopyFile(ctx, sourceSide.Local, srcRemote, srcRoot, destSide.Local, dstRemote, dstRoot, item, func(done int64) {
					emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemRunning, BytesDone: done, BytesTotal: item.BytesTotal})
				})
			}
		case SyncActionDelete:
			err = syncDeleteEntry(destSide.Local, dstRemote, dstRoot, item.RelPath, item.IsDir, item.Dest)
		}

		if err != nil {
			if ctx.Err() != nil || errors.Is(err, ErrCanceled) || errors.Is(err, context.Canceled) {
				summary.Canceled = true
				emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesDone: written, BytesTotal: item.BytesTotal, Err: ErrCanceled.Error()})
				summary.Failed++
				return true
			}
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesDone: written, BytesTotal: item.BytesTotal, Err: err.Error()})
			summary.Failed++
			return false
		}
		summary.Succeeded++
		summary.BytesDone += written
		emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemDone, BytesDone: item.BytesTotal, BytesTotal: item.BytesTotal})
		return false
	}

	for _, item := range regularDirs {
		if runSingle(item) {
			return summary
		}
	}
	for _, item := range regularFiles {
		if runSingle(item) {
			return summary
		}
	}
	for _, group := range replaceGroups {
		if ctx.Err() != nil {
			summary.Canceled = true
			return summary
		}
		if syncReplaceFileWithDirSubtree(ctx, sourceSide.Local, srcRemote, srcRoot, destSide.Local, dstRemote, dstRoot, group.root, group.childDirs, group.childFiles, emit, &summary) {
			return summary
		}
	}
	for _, group := range dirToFileGroups {
		if ctx.Err() != nil {
			summary.Canceled = true
			return summary
		}
		if syncReplaceDirWithFileUnit(ctx, sourceSide.Local, srcRemote, srcRoot, destSide.Local, dstRemote, dstRoot, group.root, group.delFiles, group.delDirs, emit, &summary) {
			return summary
		}
	}
	// Never run destination deletions when any copy, update, or replacement in
	// this run failed (for example, if the source connection dropped mid-run).
	if summary.Failed > 0 && (len(delFiles) > 0 || len(delDirs) > 0) {
		const skipReason = "skipped deletion because earlier copy/update failed"
		for _, item := range delFiles {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: skipReason})
			summary.Failed++
		}
		for _, item := range delDirs {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: skipReason})
			summary.Failed++
		}
		return summary
	}
	for _, item := range delFiles {
		if runSingle(item) {
			return summary
		}
	}
	for _, item := range delDirs {
		if runSingle(item) {
			return summary
		}
	}
	return summary
}

// localSyncReadDir wraps os.ReadDir so unit tests can deterministically
// simulate DirEntry.Info failures on local scans.
var localSyncReadDir = os.ReadDir

// syncLocalDirReader reads local folders for directory comparison without
// silently dropping entries whose Info() stat fails. Any entry stat error is
// reported via onIncomplete so the scan is marked incomplete and destination
// deletion is suppressed.
type syncLocalDirReader struct {
	readDir      func(string) ([]os.DirEntry, error)
	onIncomplete func(dir string)
}

func (r syncLocalDirReader) ReadDir(dir string) ([]os.FileInfo, error) {
	fn := r.readDir
	if fn == nil {
		fn = os.ReadDir
	}
	items, err := fn(dir)
	infos := make([]os.FileInfo, 0, len(items))
	infoFailed := false
	for _, item := range items {
		info, statErr := item.Info()
		if statErr != nil {
			infoFailed = true
			continue
		}
		infos = append(infos, info)
	}
	if infoFailed && r.onIncomplete != nil {
		r.onIncomplete(dir)
	}
	if err != nil && len(infos) == 0 {
		return nil, err
	}
	return infos, err
}

type trackingDirReader struct {
	inner         DirReader
	local         bool
	root          string
	mu            sync.Mutex
	failed        []string
	partialFailed int
}

func (r *trackingDirReader) recordPartialFailure(dir string) {
	rel := relativeFromRoot(r.local, r.root, dir)
	r.mu.Lock()
	r.failed = append(r.failed, rel)
	r.partialFailed++
	r.mu.Unlock()
}

func (r *trackingDirReader) partialFailedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.partialFailed
}

func (r *trackingDirReader) ReadDir(dir string) ([]os.FileInfo, error) {
	entries, err := r.inner.ReadDir(dir)
	if err != nil {
		rel := relativeFromRoot(r.local, r.root, dir)
		r.mu.Lock()
		r.failed = append(r.failed, rel)
		r.mu.Unlock()
	}
	return entries, err
}

func (r *trackingDirReader) failedDirs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.failed) == 0 {
		return nil
	}
	out := slices.Clone(r.failed)
	slices.Sort(out)
	return slices.Compact(out)
}

func verifySourceDirReadable(srcLocal bool, srcRemote Remote, srcRoot, rel string) error {
	if srcLocal {
		srcPath, err := joinLocalSyncPath(srcRoot, rel)
		if err != nil {
			return err
		}
		_, err = os.ReadDir(srcPath)
		return err
	}
	if srcRemote == nil {
		return errors.New("sftp: source connection is unavailable")
	}
	srcPath, err := joinRemoteWithin(srcRoot, rel)
	if err != nil {
		return err
	}
	_, err = srcRemote.ReadDir(srcPath)
	return err
}

func verifySourceFileIdentity(srcLocal bool, srcRemote Remote, srcRoot, rel string, expected *SyncEntry) error {
	if expected == nil {
		return nil
	}
	var (
		srcPath string
		info    os.FileInfo
		err     error
	)
	if srcLocal {
		srcPath, err = joinLocalSyncPath(srcRoot, rel)
		if err != nil {
			return err
		}
		info, err = os.Lstat(srcPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncSourceChanged, srcPath)
			}
			return err
		}
	} else {
		if srcRemote == nil {
			return errors.New("sftp: source connection is unavailable")
		}
		srcPath, err = joinRemoteWithin(srcRoot, rel)
		if err != nil {
			return err
		}
		if statter, ok := srcRemote.(interface {
			Lstat(string) (os.FileInfo, error)
		}); ok {
			info, err = statter.Lstat(srcPath)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
					return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncSourceChanged, srcPath)
				}
				return err
			}
		} else {
			entries, readErr := srcRemote.ReadDir(path.Dir(srcPath))
			if readErr != nil {
				return readErr
			}
			base := path.Base(srcPath)
			for _, e := range entries {
				if e.Name() == base {
					info = e
					break
				}
			}
			if info == nil {
				return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncSourceChanged, srcPath)
			}
		}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, srcPath)
	}
	if info.IsDir() != expected.IsDir || (!expected.IsDir && !info.Mode().IsRegular()) {
		return fmt.Errorf("%w: %s (entry type changed)", ErrSyncSourceChanged, srcPath)
	}
	if !expected.IsDir {
		if info.Size() != expected.Size {
			return fmt.Errorf("%w: %s (size changed from %d to %d)", ErrSyncSourceChanged, srcPath, expected.Size, info.Size())
		}
		if !expected.ModTime.IsZero() && !info.ModTime().IsZero() && !info.ModTime().Equal(expected.ModTime) {
			return fmt.Errorf("%w: %s (modified since comparison)", ErrSyncSourceChanged, srcPath)
		}
	}
	return nil
}

func verifyStagedFileBytes(written int64, destLocal bool, dstRemote transferRemote, stagePath string, expected *SyncEntry) error {
	if expected == nil || expected.IsDir {
		return nil
	}
	if written != expected.Size {
		return fmt.Errorf("%w: staged %d bytes, expected %d", ErrSyncSourceChanged, written, expected.Size)
	}
	if destLocal {
		info, err := os.Lstat(stagePath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() != expected.Size {
			return fmt.Errorf("%w: staged file %s size %d, expected %d", ErrSyncSourceChanged, stagePath, info.Size(), expected.Size)
		}
		return nil
	}
	info, exists, err := remoteLstat(dstRemote, stagePath)
	if err != nil {
		return err
	}
	if !exists || !info.Mode().IsRegular() || info.Size() != expected.Size {
		size := int64(-1)
		if exists {
			size = info.Size()
		}
		return fmt.Errorf("%w: staged file %s size %d, expected %d", ErrSyncSourceChanged, stagePath, size, expected.Size)
	}
	return nil
}

func verifyDestIdentity(target string, info os.FileInfo, expected *SyncEntry) error {
	if expected == nil {
		return nil
	}
	if info.IsDir() != expected.IsDir {
		return fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, target)
	}
	if expected.IsDir {
		return nil
	}
	if info.Size() != expected.Size {
		return fmt.Errorf("%w: %s (size changed from %d to %d)", ErrSyncDestChanged, target, expected.Size, info.Size())
	}
	if !expected.ModTime.IsZero() && !info.ModTime().IsZero() && !info.ModTime().Equal(expected.ModTime) {
		return fmt.Errorf("%w: %s (modified since comparison)", ErrSyncDestChanged, target)
	}
	return nil
}

func syncEnsureDir(srcLocal bool, srcRemote Remote, srcRoot string, destLocal bool, dstRemote transferRemote, dstRoot string, item SyncPlanItem) error {
	rel, source, typeMismatch := item.RelPath, item.Source, item.TypeMismatch
	mode := os.FileMode(0o755)
	if source != nil && source.Mode.Perm() != 0 {
		mode = source.Mode.Perm()
	}
	if destLocal {
		target, err := joinLocalSyncPath(dstRoot, rel)
		if err != nil {
			return err
		}
		if !typeMismatch {
			if info, statErr := os.Lstat(target); statErr == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
				}
				if !info.IsDir() {
					return fmt.Errorf("%w: %s (expected absent or directory)", ErrSyncDestChanged, target)
				}
				return nil
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return statErr
			}
			return os.MkdirAll(target, mode|0o700)
		}
		return syncReplaceLocalFileWithDir(srcLocal, srcRemote, srcRoot, target, rel, mode, item.Dest)
	}
	target, err := joinRemoteWithin(dstRoot, rel)
	if err != nil {
		return err
	}
	if err := ensureRemoteParentDirs(dstRemote, dstRoot, path.Dir(rel)); err != nil {
		return err
	}
	if !typeMismatch {
		if info, exists, err := remoteLstat(dstRemote, target); err != nil {
			return err
		} else if exists {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
			}
			if !info.IsDir() {
				return fmt.Errorf("%w: %s (expected absent or directory)", ErrSyncDestChanged, target)
			}
			return nil
		}
		_, _, err = ensureRemoteDirectory(dstRemote, target)
		if err != nil {
			return err
		}
		if source != nil && source.Mode.Perm() != 0 {
			_ = dstRemote.Chmod(target, source.Mode.Perm())
		}
		return nil
	}
	return syncReplaceRemoteFileWithDir(srcLocal, srcRemote, srcRoot, dstRemote, target, rel, mode, source, item.Dest)
}

// syncReplaceLocalFileWithDir stages a fresh directory beside target before
// touching the colliding destination file, moves the file aside only once the
// replacement is ready, and restores it if publishing the directory fails.
func syncReplaceLocalFileWithDir(srcLocal bool, srcRemote Remote, srcRoot, target, rel string, mode os.FileMode, expectedDest *SyncEntry) error {
	if err := verifySourceDirReadable(srcLocal, srcRemote, srcRoot, rel); err != nil {
		return fmt.Errorf("sftp: source directory %s is unreadable: %w", rel, err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target)
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedDest); err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}

	parent := filepath.Dir(target)
	stageDir, err := os.MkdirTemp(parent, ".motty-sync-dir-*")
	if err != nil {
		return err
	}
	stagePublished := false
	defer func() {
		if !stagePublished {
			_ = os.Remove(stageDir)
		}
	}()
	_ = os.Chmod(stageDir, mode|0o700)

	// Revalidate the colliding file at the publish boundary before moving it aside.
	live, err := os.Lstat(target)
	if err != nil {
		return fmt.Errorf("%w: %s (changed before publish)", ErrSyncDestChanged, target)
	}
	if live.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, live, expectedDest); err != nil {
		return err
	}

	aside := localSyncAsideName(target)
	if err := os.Rename(target, aside); err != nil {
		return fmt.Errorf("sftp: move existing file aside: %w", err)
	}
	if err := os.Rename(stageDir, target); err != nil {
		if restoreErr := os.Rename(aside, target); restoreErr != nil {
			return fmt.Errorf("sftp: publish directory %s: %w; previous file kept as %s: %v", target, err, aside, restoreErr)
		}
		return fmt.Errorf("sftp: publish directory %s: %w", target, err)
	}
	stagePublished = true
	_ = os.Remove(aside)
	return nil
}

// syncReplaceRemoteFileWithDir stages a fresh directory on the remote server
// before moving the colliding file aside, and restores the file if publishing
// the staged directory fails.
func syncReplaceRemoteFileWithDir(srcLocal bool, srcRemote Remote, srcRoot string, dstRemote transferRemote, target, rel string, mode os.FileMode, source, expectedDest *SyncEntry) error {
	if err := verifySourceDirReadable(srcLocal, srcRemote, srcRoot, rel); err != nil {
		return fmt.Errorf("sftp: source directory %s is unreadable: %w", rel, err)
	}
	info, exists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedDest); err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}

	stageDir := remoteSyncStageName(target)
	if err := dstRemote.Mkdir(stageDir); err != nil {
		return err
	}
	stagePublished := false
	defer func() {
		if !stagePublished {
			if remover, ok := dstRemote.(remoteDirectoryRemover); ok {
				_ = remover.RemoveDirectory(stageDir)
			}
		}
	}()

	// Revalidate the colliding file right at the publish boundary.
	live, liveExists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return err
	}
	if !liveExists {
		return fmt.Errorf("%w: %s (removed before publish)", ErrSyncDestChanged, target)
	}
	if live.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, live, expectedDest); err != nil {
		return err
	}

	aside := remoteAsideName(target)
	if err := dstRemote.Rename(target, aside); err != nil {
		return fmt.Errorf("sftp: move existing file aside: %w", err)
	}
	if err := dstRemote.Rename(stageDir, target); err != nil {
		if restoreErr := dstRemote.Rename(aside, target); restoreErr != nil {
			return fmt.Errorf("sftp: publish directory %s: %w; previous file kept as %s: %v", target, err, aside, restoreErr)
		}
		return fmt.Errorf("sftp: publish directory %s: %w", target, err)
	}
	stagePublished = true
	_ = dstRemote.Remove(aside)
	if source != nil && source.Mode.Perm() != 0 {
		_ = dstRemote.Chmod(target, source.Mode.Perm())
	}
	return nil
}

func localSyncAsideName(target string) string {
	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	return filepath.Join(filepath.Dir(target), fmt.Sprintf(".motty-sync-aside.%s.%s", filepath.Base(target), hex.EncodeToString(nonce[:])))
}

// syncReplaceFileWithDirSubtree replaces an existing destination file with a
// source directory AND all of its selected descendant directories and files by
// staging the entire replacement subtree inside a sibling staging directory
// first. The existing destination file is never moved or removed until every
// selected child has been staged cleanly; if any child fails or ctx is
// canceled, the staging subtree is cleaned up and the original file remains
// completely intact. If publishing stageDir -> target fails after moving the
// original file aside, the original file is restored.
func syncReplaceFileWithDirSubtree(
	ctx context.Context,
	srcLocal bool, srcRemote Remote, srcRoot string,
	destLocal bool, dstRemote transferRemote, dstRoot string,
	rootItem SyncPlanItem, childDirs, childFiles []SyncPlanItem,
	emit func(SyncItemEvent), summary *SyncRunSummary,
) (canceled bool) {
	failGroup := func(failedRel string, err error) bool {
		isCanceled := ctx.Err() != nil || errors.Is(err, ErrCanceled) || errors.Is(err, context.Canceled)
		if isCanceled {
			summary.Canceled = true
			err = ErrCanceled
		}
		msg := err.Error()
		markFail := func(item SyncPlanItem) {
			reason := msg
			if failedRel != "" && item.RelPath != failedRel && !isCanceled {
				reason = fmt.Sprintf("aborted because %s failed: %s", failedRel, msg)
			}
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: reason})
			summary.Failed++
		}
		markFail(rootItem)
		for _, c := range childDirs {
			markFail(c)
		}
		for _, c := range childFiles {
			markFail(c)
		}
		return isCanceled
	}

	if !validSyncRelPath(rootItem.RelPath) {
		return failGroup(rootItem.RelPath, ErrPathTraversal)
	}
	emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemRunning, BytesTotal: rootItem.BytesTotal})

	if err := verifySourceDirReadable(srcLocal, srcRemote, srcRoot, rootItem.RelPath); err != nil {
		return failGroup(rootItem.RelPath, fmt.Errorf("sftp: source directory %s is unreadable: %w", rootItem.RelPath, err))
	}

	mode := os.FileMode(0o755)
	if rootItem.Source != nil && rootItem.Source.Mode.Perm() != 0 {
		mode = rootItem.Source.Mode.Perm()
	}

	var (
		target     string
		stageDir   string
		err        error
		stagedDirs []string // remote cleanup tracking (deepest-first on rollback)
		stagedFile []string
	)
	if destLocal {
		target, err = joinLocalSyncPath(dstRoot, rootItem.RelPath)
		if err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		info, statErr := os.Lstat(target)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target))
			}
			return failGroup(rootItem.RelPath, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s", ErrSymbolicLink, target))
		}
		if err := verifyDestIdentity(target, info, rootItem.Dest); err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		stageDir, err = os.MkdirTemp(filepath.Dir(target), ".motty-sync-dir-*")
		if err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		_ = os.Chmod(stageDir, mode|0o700)
	} else {
		target, err = joinRemoteWithin(dstRoot, rootItem.RelPath)
		if err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		if err := ensureRemoteParentDirs(dstRemote, dstRoot, path.Dir(rootItem.RelPath)); err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		info, exists, statErr := remoteLstat(dstRemote, target)
		if statErr != nil {
			return failGroup(rootItem.RelPath, statErr)
		}
		if !exists {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target))
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s", ErrSymbolicLink, target))
		}
		if err := verifyDestIdentity(target, info, rootItem.Dest); err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		stageDir = remoteSyncStageName(target)
		if err := dstRemote.Mkdir(stageDir); err != nil {
			return failGroup(rootItem.RelPath, err)
		}
	}

	stagePublished := false
	defer func() {
		if stagePublished {
			return
		}
		if destLocal {
			_ = os.RemoveAll(stageDir)
			return
		}
		for i := len(stagedFile) - 1; i >= 0; i-- {
			_ = dstRemote.Remove(stagedFile[i])
		}
		if remover, ok := dstRemote.(remoteDirectoryRemover); ok {
			for i := len(stagedDirs) - 1; i >= 0; i-- {
				_ = remover.RemoveDirectory(stagedDirs[i])
			}
			_ = remover.RemoveDirectory(stageDir)
		}
	}()

	prefix := rootItem.RelPath + "/"
	// Stage all selected child directories inside stageDir (shallow-first).
	for _, dirItem := range childDirs {
		if ctx.Err() != nil {
			return failGroup(dirItem.RelPath, ErrCanceled)
		}
		childRel := strings.TrimPrefix(dirItem.RelPath, prefix)
		if !validSyncRelPath(childRel) {
			return failGroup(dirItem.RelPath, ErrPathTraversal)
		}
		emit(SyncItemEvent{RelPath: dirItem.RelPath, State: SyncItemRunning})
		childMode := os.FileMode(0o755)
		if dirItem.Source != nil && dirItem.Source.Mode.Perm() != 0 {
			childMode = dirItem.Source.Mode.Perm()
		}
		if destLocal {
			p, pathErr := joinLocalSyncPath(stageDir, childRel)
			if pathErr != nil {
				return failGroup(dirItem.RelPath, pathErr)
			}
			if mkErr := os.MkdirAll(p, childMode|0o700); mkErr != nil {
				return failGroup(dirItem.RelPath, mkErr)
			}
		} else {
			if mkErr := ensureStagedRemoteDirs(dstRemote, stageDir, childRel, &stagedDirs); mkErr != nil {
				return failGroup(dirItem.RelPath, mkErr)
			}
		}
	}

	// Stage all selected child files inside stageDir BEFORE touching target.
	var totalBytes int64
	for _, fileItem := range childFiles {
		if ctx.Err() != nil {
			return failGroup(fileItem.RelPath, ErrCanceled)
		}
		childRel := strings.TrimPrefix(fileItem.RelPath, prefix)
		if !validSyncRelPath(childRel) {
			return failGroup(fileItem.RelPath, ErrPathTraversal)
		}
		emit(SyncItemEvent{RelPath: fileItem.RelPath, State: SyncItemRunning, BytesTotal: fileItem.BytesTotal})
		written, copyErr := stageChildFileInSubtree(
			ctx,
			srcLocal, srcRemote, srcRoot, fileItem,
			destLocal, dstRemote, stageDir, childRel,
			&stagedDirs, &stagedFile,
			func(done int64) {
				emit(SyncItemEvent{RelPath: fileItem.RelPath, State: SyncItemRunning, BytesDone: done, BytesTotal: fileItem.BytesTotal})
			},
		)
		if copyErr != nil {
			return failGroup(fileItem.RelPath, copyErr)
		}
		totalBytes += written
	}

	if ctx.Err() != nil {
		return failGroup(rootItem.RelPath, ErrCanceled)
	}

	// Revalidate the original destination file right at the publish boundary,
	// move it aside, publish the complete staged directory, and restore on failure.
	if destLocal {
		live, statErr := os.Lstat(target)
		if statErr != nil {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s (changed before publish)", ErrSyncDestChanged, target))
		}
		if live.Mode()&os.ModeSymlink != 0 {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s", ErrSymbolicLink, target))
		}
		if err := verifyDestIdentity(target, live, rootItem.Dest); err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		aside := localSyncAsideName(target)
		if err := os.Rename(target, aside); err != nil {
			return failGroup(rootItem.RelPath, fmt.Errorf("sftp: move existing file aside: %w", err))
		}
		if err := os.Rename(stageDir, target); err != nil {
			if restoreErr := os.Rename(aside, target); restoreErr != nil {
				return failGroup(rootItem.RelPath, fmt.Errorf("sftp: publish directory %s: %w; previous file kept as %s: %v", target, err, aside, restoreErr))
			}
			return failGroup(rootItem.RelPath, fmt.Errorf("sftp: publish directory %s: %w", target, err))
		}
		stagePublished = true
		_ = os.Remove(aside)
		for i := len(childDirs) - 1; i >= 0; i-- {
			if childDirs[i].Source != nil && childDirs[i].Source.Mode.Perm() != 0 {
				if p, err := joinLocalSyncPath(dstRoot, childDirs[i].RelPath); err == nil {
					_ = os.Chmod(p, childDirs[i].Source.Mode.Perm())
				}
			}
		}
		if rootItem.Source != nil && rootItem.Source.Mode.Perm() != 0 {
			_ = os.Chmod(target, rootItem.Source.Mode.Perm())
		}
	} else {
		live, liveExists, statErr := remoteLstat(dstRemote, target)
		if statErr != nil {
			return failGroup(rootItem.RelPath, statErr)
		}
		if !liveExists {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s (removed before publish)", ErrSyncDestChanged, target))
		}
		if live.Mode()&os.ModeSymlink != 0 {
			return failGroup(rootItem.RelPath, fmt.Errorf("%w: %s", ErrSymbolicLink, target))
		}
		if err := verifyDestIdentity(target, live, rootItem.Dest); err != nil {
			return failGroup(rootItem.RelPath, err)
		}
		aside := remoteAsideName(target)
		if err := dstRemote.Rename(target, aside); err != nil {
			return failGroup(rootItem.RelPath, fmt.Errorf("sftp: move existing file aside: %w", err))
		}
		if err := dstRemote.Rename(stageDir, target); err != nil {
			if restoreErr := dstRemote.Rename(aside, target); restoreErr != nil {
				return failGroup(rootItem.RelPath, fmt.Errorf("sftp: publish directory %s: %w; previous file kept as %s: %v", target, err, aside, restoreErr))
			}
			return failGroup(rootItem.RelPath, fmt.Errorf("sftp: publish directory %s: %w", target, err))
		}
		stagePublished = true
		_ = dstRemote.Remove(aside)
		for i := len(childDirs) - 1; i >= 0; i-- {
			if childDirs[i].Source != nil && childDirs[i].Source.Mode.Perm() != 0 {
				if p, err := joinRemoteWithin(dstRoot, childDirs[i].RelPath); err == nil {
					_ = dstRemote.Chmod(p, childDirs[i].Source.Mode.Perm())
				}
			}
		}
		if rootItem.Source != nil && rootItem.Source.Mode.Perm() != 0 {
			_ = dstRemote.Chmod(target, rootItem.Source.Mode.Perm())
		}
	}

	summary.BytesDone += totalBytes
	summary.Succeeded++
	emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemDone, BytesDone: rootItem.BytesTotal, BytesTotal: rootItem.BytesTotal})
	for _, c := range childDirs {
		summary.Succeeded++
		emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemDone})
	}
	for _, c := range childFiles {
		summary.Succeeded++
		emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemDone, BytesDone: c.BytesTotal, BytesTotal: c.BytesTotal})
	}
	return false
}

func ensureStagedRemoteDirs(dstRemote transferRemote, stageRoot, relDir string, created *[]string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	cur := stageRoot
	for _, part := range strings.Split(relDir, "/") {
		if !safeRemoteName(part) {
			return fmt.Errorf("%w: %q", ErrPathTraversal, part)
		}
		cur = path.Join(cur, part)
		existing, _, err := ensureRemoteDirectory(dstRemote, cur)
		if err != nil {
			return err
		}
		if !existing {
			*created = append(*created, cur)
		}
	}
	return nil
}

func stageChildFileInSubtree(
	ctx context.Context,
	srcLocal bool, srcRemote Remote, srcRoot string, item SyncPlanItem,
	destLocal bool, dstRemote transferRemote, stageRoot, childRel string,
	stagedDirs, stagedFiles *[]string, report func(int64),
) (int64, error) {
	if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, item.RelPath, item.Source); err != nil {
		return 0, err
	}
	var (
		reader io.ReadCloser
		err    error
	)
	if srcLocal {
		srcPath, pathErr := joinLocalSyncPath(srcRoot, item.RelPath)
		if pathErr != nil {
			return 0, pathErr
		}
		reader, err = os.Open(srcPath)
	} else {
		srcPath, pathErr := joinRemoteWithin(srcRoot, item.RelPath)
		if pathErr != nil {
			return 0, pathErr
		}
		if tr, ok := srcRemote.(transferRemote); ok {
			reader, err = tr.OpenTransferFile(srcPath, os.O_RDONLY)
		} else {
			reader, err = srcRemote.Open(srcPath)
		}
	}
	if err != nil {
		return 0, err
	}
	defer reader.Close()

	mode := os.FileMode(0o644)
	var modTime time.Time
	if item.Source != nil {
		if perm := item.Source.Mode.Perm(); perm != 0 {
			mode = perm
		}
		modTime = item.Source.ModTime
	}

	if destLocal {
		dstPath, pathErr := joinLocalSyncPath(stageRoot, childRel)
		if pathErr != nil {
			return 0, pathErr
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return 0, err
		}
		out, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return 0, err
		}
		written, copyErr := copyWithProgress(ctx, out, reader, report)
		if copyErr == nil {
			_ = out.Chmod(mode)
		}
		closeErr := out.Close()
		if copyErr != nil {
			return written, copyErr
		}
		if closeErr != nil {
			return written, closeErr
		}
		if err := verifyStagedFileBytes(written, true, nil, dstPath, item.Source); err != nil {
			return written, err
		}
		if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, item.RelPath, item.Source); err != nil {
			return written, err
		}
		if !modTime.IsZero() {
			_ = os.Chtimes(dstPath, modTime, modTime)
		}
		return written, nil
	}

	if parent := path.Dir(childRel); parent != "." && parent != "" {
		if err := ensureStagedRemoteDirs(dstRemote, stageRoot, parent, stagedDirs); err != nil {
			return 0, err
		}
	}
	dstPath, pathErr := joinRemoteWithin(stageRoot, childRel)
	if pathErr != nil {
		return 0, pathErr
	}
	out, err := dstRemote.OpenTransferFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return 0, err
	}
	*stagedFiles = append(*stagedFiles, dstPath)
	written, copyErr := copyWithProgress(ctx, out, reader, report)
	closeErr := out.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if err := verifyStagedFileBytes(written, false, dstRemote, dstPath, item.Source); err != nil {
		return written, err
	}
	if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, item.RelPath, item.Source); err != nil {
		return written, err
	}
	if mode != 0 {
		_ = dstRemote.Chmod(dstPath, mode)
	}
	if !modTime.IsZero() {
		if timer, ok := dstRemote.(remoteChtimes); ok {
			_ = timer.Chtimes(dstPath, modTime, modTime)
		}
	}
	return written, nil
}

// syncReplaceDirWithFileUnit replaces an existing destination directory AND its
// selected descendant deletions with a source regular file as one atomic,
// rollback-safe unit. Every live entry inside the destination directory must be
// accounted for in the selected delete set and match its compared identity; if
// any entry is unselected, excluded, modified, or unreadable, or if staging or
// publishing the replacement file fails, the entire unit fails and the original
// directory tree is left completely intact.
func syncReplaceDirWithFileUnit(
	ctx context.Context,
	srcLocal bool, srcRemote Remote, srcRoot string,
	destLocal bool, dstRemote transferRemote, dstRoot string,
	rootItem SyncPlanItem, delFiles, delDirs []SyncPlanItem,
	emit func(SyncItemEvent), summary *SyncRunSummary,
) (canceled bool) {
	failUnit := func(err error, written int64) bool {
		isCanceled := ctx.Err() != nil || errors.Is(err, ErrCanceled) || errors.Is(err, context.Canceled)
		if isCanceled {
			summary.Canceled = true
			err = ErrCanceled
		}
		msg := err.Error()
		emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemFailed, BytesDone: written, BytesTotal: rootItem.BytesTotal, Err: msg})
		summary.Failed++
		childReason := msg
		if !isCanceled {
			childReason = fmt.Sprintf("aborted because %s failed: %s", rootItem.RelPath, msg)
		}
		for _, c := range delFiles {
			emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemFailed, BytesTotal: c.BytesTotal, Err: childReason})
			summary.Failed++
		}
		for _, c := range delDirs {
			emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemFailed, BytesTotal: c.BytesTotal, Err: childReason})
			summary.Failed++
		}
		return isCanceled
	}

	if !validSyncRelPath(rootItem.RelPath) {
		return failUnit(ErrPathTraversal, 0)
	}
	emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemRunning, BytesTotal: rootItem.BytesTotal})

	prefix := rootItem.RelPath + "/"
	expected := make(map[string]*SyncEntry, len(delFiles)+len(delDirs))
	expectedIsDir := make(map[string]bool, len(delFiles)+len(delDirs))
	for _, f := range delFiles {
		subRel := strings.TrimPrefix(f.RelPath, prefix)
		expected[subRel] = f.Dest
		expectedIsDir[subRel] = false
	}
	for _, d := range delDirs {
		subRel := strings.TrimPrefix(d.RelPath, prefix)
		expected[subRel] = d.Dest
		expectedIsDir[subRel] = true
	}

	mode := os.FileMode(0o644)
	var modTime time.Time
	if rootItem.Source != nil {
		if perm := rootItem.Source.Mode.Perm(); perm != 0 {
			mode = perm
		}
		modTime = rootItem.Source.ModTime
	}

	openSource := func() (io.ReadCloser, error) {
		if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, rootItem.RelPath, rootItem.Source); err != nil {
			return nil, err
		}
		if srcLocal {
			srcPath, err := joinLocalSyncPath(srcRoot, rootItem.RelPath)
			if err != nil {
				return nil, err
			}
			return os.Open(srcPath)
		}
		srcPath, err := joinRemoteWithin(srcRoot, rootItem.RelPath)
		if err != nil {
			return nil, err
		}
		if tr, ok := srcRemote.(transferRemote); ok {
			return tr.OpenTransferFile(srcPath, os.O_RDONLY)
		}
		return srcRemote.Open(srcPath)
	}

	var written int64
	if destLocal {
		target, err := joinLocalSyncPath(dstRoot, rootItem.RelPath)
		if err != nil {
			return failUnit(err, 0)
		}
		if err := checkLocalDirForFileReplace(target, rootItem.Dest, expected, expectedIsDir); err != nil {
			return failUnit(err, 0)
		}
		reader, err := openSource()
		if err != nil {
			return failUnit(err, 0)
		}
		defer reader.Close()

		stage, err := os.CreateTemp(filepath.Dir(target), ".motty-sync-*")
		if err != nil {
			return failUnit(err, 0)
		}
		stagePath := stage.Name()
		committed := false
		defer func() {
			if !committed {
				_ = os.Remove(stagePath)
			}
		}()

		var copyErr error
		written, copyErr = copyWithProgress(ctx, stage, reader, func(done int64) {
			emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemRunning, BytesDone: done, BytesTotal: rootItem.BytesTotal})
		})
		if copyErr == nil {
			_ = stage.Chmod(mode)
		}
		closeErr := stage.Close()
		if copyErr != nil {
			return failUnit(copyErr, written)
		}
		if closeErr != nil {
			return failUnit(closeErr, written)
		}
		if !modTime.IsZero() {
			_ = os.Chtimes(stagePath, modTime, modTime)
		}
		if ctx.Err() != nil {
			return failUnit(ErrCanceled, written)
		}
		// Validate staged byte count and source metadata before touching the
		// existing destination directory tree.
		if err := verifyStagedFileBytes(written, true, nil, stagePath, rootItem.Source); err != nil {
			return failUnit(err, written)
		}
		if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, rootItem.RelPath, rootItem.Source); err != nil {
			return failUnit(err, written)
		}
		if err := checkLocalDirForFileReplace(target, rootItem.Dest, expected, expectedIsDir); err != nil {
			return failUnit(err, written)
		}
		aside := localSyncAsideName(target)
		if err := os.Rename(target, aside); err != nil {
			return failUnit(fmt.Errorf("sftp: move existing directory aside: %w", err), written)
		}
		if err := verifyLocalDirTreeForReplace(aside, "", expected, expectedIsDir); err != nil {
			_ = os.Rename(aside, target)
			return failUnit(err, written)
		}
		if err := os.Rename(stagePath, target); err != nil {
			if restoreErr := os.Rename(aside, target); restoreErr != nil {
				return failUnit(fmt.Errorf("sftp: publish file %s: %w; previous directory kept as %s: %v", target, err, aside, restoreErr), written)
			}
			return failUnit(fmt.Errorf("sftp: publish file %s: %w", target, err), written)
		}
		committed = true
		_ = os.RemoveAll(aside)
	} else {
		target, err := joinRemoteWithin(dstRoot, rootItem.RelPath)
		if err != nil {
			return failUnit(err, 0)
		}
		if parent := path.Dir(rootItem.RelPath); parent != "." && parent != "" {
			if err := ensureRemoteParentDirs(dstRemote, dstRoot, parent); err != nil {
				return failUnit(err, 0)
			}
		}
		if _, _, err := checkRemoteDirForFileReplace(dstRemote, target, rootItem.Dest, expected, expectedIsDir); err != nil {
			return failUnit(err, 0)
		}
		reader, err := openSource()
		if err != nil {
			return failUnit(err, 0)
		}
		defer reader.Close()

		stagePath := remoteSyncStageName(target)
		stage, err := dstRemote.OpenTransferFile(stagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return failUnit(err, 0)
		}
		committed := false
		defer func() {
			if !committed {
				_ = dstRemote.Remove(stagePath)
			}
		}()

		var copyErr error
		written, copyErr = copyWithProgress(ctx, stage, reader, func(done int64) {
			emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemRunning, BytesDone: done, BytesTotal: rootItem.BytesTotal})
		})
		closeErr := stage.Close()
		if copyErr != nil {
			return failUnit(copyErr, written)
		}
		if closeErr != nil {
			return failUnit(closeErr, written)
		}
		if mode != 0 {
			_ = dstRemote.Chmod(stagePath, mode)
		}
		if !modTime.IsZero() {
			if timer, ok := dstRemote.(remoteChtimes); ok {
				_ = timer.Chtimes(stagePath, modTime, modTime)
			}
		}
		if ctx.Err() != nil {
			return failUnit(ErrCanceled, written)
		}
		// Validate staged byte count and source metadata before touching the
		// existing destination directory tree.
		if err := verifyStagedFileBytes(written, false, dstRemote, stagePath, rootItem.Source); err != nil {
			return failUnit(err, written)
		}
		if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, rootItem.RelPath, rootItem.Source); err != nil {
			return failUnit(err, written)
		}
		if _, _, err := checkRemoteDirForFileReplace(dstRemote, target, rootItem.Dest, expected, expectedIsDir); err != nil {
			return failUnit(err, written)
		}
		aside := remoteAsideName(target)
		if err := dstRemote.Rename(target, aside); err != nil {
			return failUnit(fmt.Errorf("sftp: move existing directory aside: %w", err), written)
		}
		asideFiles, asideDirs, verifyErr := verifyRemoteDirTreeForReplace(dstRemote, aside, "", expected, expectedIsDir)
		if verifyErr != nil {
			_ = dstRemote.Rename(aside, target)
			return failUnit(verifyErr, written)
		}
		if err := dstRemote.Rename(stagePath, target); err != nil {
			if restoreErr := dstRemote.Rename(aside, target); restoreErr != nil {
				return failUnit(fmt.Errorf("sftp: publish file %s: %w; previous directory kept as %s: %v", target, err, aside, restoreErr), written)
			}
			return failUnit(fmt.Errorf("sftp: publish file %s: %w", target, err), written)
		}
		committed = true
		for _, f := range asideFiles {
			_ = dstRemote.Remove(f)
		}
		if remover, ok := dstRemote.(remoteDirectoryRemover); ok {
			for i := len(asideDirs) - 1; i >= 0; i-- {
				_ = remover.RemoveDirectory(asideDirs[i])
			}
			_ = remover.RemoveDirectory(aside)
		}
	}

	summary.BytesDone += written
	summary.Succeeded++
	emit(SyncItemEvent{RelPath: rootItem.RelPath, State: SyncItemDone, BytesDone: rootItem.BytesTotal, BytesTotal: rootItem.BytesTotal})
	for _, c := range delFiles {
		summary.Succeeded++
		emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemDone})
	}
	for _, c := range delDirs {
		summary.Succeeded++
		emit(SyncItemEvent{RelPath: c.RelPath, State: SyncItemDone})
	}
	return false
}

func checkLocalDirForFileReplace(target string, expectedRoot *SyncEntry, expected map[string]*SyncEntry, expectedIsDir map[string]bool) error {
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target)
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedRoot); err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, target)
	}
	return verifyLocalDirTreeForReplace(target, "", expected, expectedIsDir)
}

func verifyLocalDirTreeForReplace(dirPath, relPrefix string, expected map[string]*SyncEntry, expectedIsDir map[string]bool) error {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(dirPath, name)
		subRel := name
		if relPrefix != "" {
			subRel = relPrefix + "/" + name
		}
		info, statErr := os.Lstat(full)
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymbolicLink, full)
		}
		wantDir, allowed := expectedIsDir[subRel]
		if !allowed {
			return fmt.Errorf("sftp: destination %s is a non-empty directory", dirPath)
		}
		if info.IsDir() != wantDir {
			return fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, full)
		}
		if err := verifyDestIdentity(full, info, expected[subRel]); err != nil {
			return err
		}
		if info.IsDir() {
			if err := verifyLocalDirTreeForReplace(full, subRel, expected, expectedIsDir); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkRemoteDirForFileReplace(dstRemote transferRemote, target string, expectedRoot *SyncEntry, expected map[string]*SyncEntry, expectedIsDir map[string]bool) ([]string, []string, error) {
	if _, ok := dstRemote.(remoteDirectoryRemover); !ok {
		return nil, nil, fmt.Errorf("sftp: cannot remove directory at %s", target)
	}
	info, exists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedRoot); err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, target)
	}
	return verifyRemoteDirTreeForReplace(dstRemote, target, "", expected, expectedIsDir)
}

func verifyRemoteDirTreeForReplace(dstRemote transferRemote, dirPath, relPrefix string, expected map[string]*SyncEntry, expectedIsDir map[string]bool) (files []string, dirs []string, err error) {
	entries, err := dstRemote.ReadDir(dirPath)
	if err != nil {
		return nil, nil, err
	}
	for _, info := range entries {
		name := info.Name()
		if name == "." || name == ".." {
			continue
		}
		full := path.Join(dirPath, name)
		subRel := name
		if relPrefix != "" {
			subRel = relPrefix + "/" + name
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, full)
		}
		wantDir, allowed := expectedIsDir[subRel]
		if !allowed {
			return nil, nil, fmt.Errorf("sftp: destination %s is a non-empty directory", dirPath)
		}
		if info.IsDir() != wantDir {
			return nil, nil, fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, full)
		}
		if err := verifyDestIdentity(full, info, expected[subRel]); err != nil {
			return nil, nil, err
		}
		if info.IsDir() {
			dirs = append(dirs, full)
			subFiles, subDirs, subErr := verifyRemoteDirTreeForReplace(dstRemote, full, subRel, expected, expectedIsDir)
			if subErr != nil {
				return nil, nil, subErr
			}
			files = append(files, subFiles...)
			dirs = append(dirs, subDirs...)
		} else {
			files = append(files, full)
		}
	}
	return files, dirs, nil
}

func syncCopyFile(ctx context.Context, srcLocal bool, srcRemote Remote, srcRoot string, destLocal bool, dstRemote transferRemote, dstRoot string, item SyncPlanItem, report func(int64)) (int64, error) {
	if err := verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, item.RelPath, item.Source); err != nil {
		return 0, err
	}
	var (
		reader io.ReadCloser
		err    error
	)
	if srcLocal {
		srcPath, pathErr := joinLocalSyncPath(srcRoot, item.RelPath)
		if pathErr != nil {
			return 0, pathErr
		}
		reader, err = os.Open(srcPath)
	} else {
		srcPath, pathErr := joinRemoteWithin(srcRoot, item.RelPath)
		if pathErr != nil {
			return 0, pathErr
		}
		if tr, ok := srcRemote.(transferRemote); ok {
			reader, err = tr.OpenTransferFile(srcPath, os.O_RDONLY)
		} else {
			reader, err = srcRemote.Open(srcPath)
		}
	}
	if err != nil {
		return 0, err
	}
	defer reader.Close()

	mode := os.FileMode(0o644)
	var modTime time.Time
	if item.Source != nil {
		if perm := item.Source.Mode.Perm(); perm != 0 {
			mode = perm
		}
		modTime = item.Source.ModTime
	}

	validateSource := func(written int64, stagePath string) error {
		if err := verifyStagedFileBytes(written, destLocal, dstRemote, stagePath, item.Source); err != nil {
			return err
		}
		return verifySourceFileIdentity(srcLocal, srcRemote, srcRoot, item.RelPath, item.Source)
	}

	expectAbsent := item.Action == SyncActionCopy && item.Dest == nil
	if destLocal {
		return syncWriteLocalFile(ctx, reader, dstRoot, item.RelPath, mode, modTime, item.TypeMismatch, expectAbsent, item.Dest, validateSource, report)
	}
	return syncWriteRemoteFile(ctx, reader, dstRemote, dstRoot, item.RelPath, mode, modTime, item.TypeMismatch, expectAbsent, item.Dest, validateSource, report)
}

func syncWriteLocalFile(ctx context.Context, src io.Reader, dstRoot, rel string, mode os.FileMode, modTime time.Time, typeMismatch, expectAbsent bool, expectedDest *SyncEntry, validateSource func(written int64, stagePath string) error, report func(int64)) (int64, error) {
	target, err := joinLocalSyncPath(dstRoot, rel)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	// Fast pre-check before transferring bytes; destination is never removed
	// until the staged replacement is complete and revalidated at publish time.
	if err := checkLocalFileDest(target, typeMismatch, expectAbsent, expectedDest); err != nil {
		return 0, err
	}

	stage, err := os.CreateTemp(filepath.Dir(target), ".motty-sync-*.part")
	if err != nil {
		return 0, err
	}
	stagePath := stage.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(stagePath)
		}
	}()

	written, copyErr := copyWithProgress(ctx, stage, src, report)
	if copyErr == nil {
		_ = stage.Chmod(mode)
	}
	closeErr := stage.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if !modTime.IsZero() {
		_ = os.Chtimes(stagePath, modTime, modTime)
	}
	if validateSource != nil {
		if err := validateSource(written, stagePath); err != nil {
			return written, err
		}
	}

	// Revalidate the live destination right at the publish boundary so edits or
	// creations made while the data was being staged are never clobbered.
	info, statErr := os.Lstat(target)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return written, statErr
	}
	if expectAbsent {
		if exists {
			return written, fmt.Errorf("%w: %s (created during transfer)", ErrSyncDestChanged, target)
		}
		if err := createLocalFile(stagePath, target); err != nil {
			if errors.Is(err, os.ErrExist) {
				return written, fmt.Errorf("%w: %s (created during transfer)", ErrSyncDestChanged, target)
			}
			return written, err
		}
		committed = true
		return written, nil
	}
	if !exists {
		return written, fmt.Errorf("%w: %s (removed during transfer)", ErrSyncDestChanged, target)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return written, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedDest); err != nil {
		return written, err
	}
	if info.IsDir() {
		if !typeMismatch {
			return written, fmt.Errorf("sftp: destination %s is a directory", target)
		}
		if entries, readErr := os.ReadDir(target); readErr != nil {
			return written, readErr
		} else if len(entries) > 0 {
			return written, fmt.Errorf("sftp: destination %s is a non-empty directory", target)
		}
		aside := localSyncAsideName(target)
		if err := os.Rename(target, aside); err != nil {
			return written, fmt.Errorf("sftp: move existing directory aside: %w", err)
		}
		if entries, readErr := os.ReadDir(aside); readErr != nil || len(entries) > 0 {
			_ = os.Rename(aside, target)
			if readErr != nil {
				return written, readErr
			}
			return written, fmt.Errorf("sftp: destination %s is a non-empty directory", target)
		}
		if err := createLocalFile(stagePath, target); err != nil {
			if restoreErr := os.Rename(aside, target); restoreErr != nil {
				return written, fmt.Errorf("sftp: publish file %s: %w; previous directory kept as %s: %v", target, err, aside, restoreErr)
			}
			return written, fmt.Errorf("sftp: publish file %s: %w", target, err)
		}
		committed = true
		_ = os.Remove(aside)
		return written, nil
	}
	if err := replaceLocalFile(stagePath, target); err != nil {
		return written, err
	}
	committed = true
	return written, nil
}

func checkLocalFileDest(target string, typeMismatch, expectAbsent bool, expectedDest *SyncEntry) error {
	info, statErr := os.Lstat(target)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			if !expectAbsent && expectedDest != nil {
				return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target)
			}
			return nil
		}
		return statErr
	}
	if expectAbsent {
		return fmt.Errorf("%w: %s (already exists)", ErrSyncDestChanged, target)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedDest); err != nil {
		return err
	}
	if info.IsDir() {
		if !typeMismatch {
			return fmt.Errorf("sftp: destination %s is a directory", target)
		}
		entries, err := os.ReadDir(target)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("sftp: destination %s is a non-empty directory", target)
		}
	}
	return nil
}

func syncWriteRemoteFile(ctx context.Context, src io.Reader, dstRemote transferRemote, dstRoot, rel string, mode os.FileMode, modTime time.Time, typeMismatch, expectAbsent bool, expectedDest *SyncEntry, validateSource func(written int64, stagePath string) error, report func(int64)) (int64, error) {
	target, err := joinRemoteWithin(dstRoot, rel)
	if err != nil {
		return 0, err
	}
	if parent := path.Dir(rel); parent != "." && parent != "" {
		if err := ensureRemoteParentDirs(dstRemote, dstRoot, parent); err != nil {
			return 0, err
		}
	}
	// Fast pre-check before transferring bytes; never remove a colliding
	// destination directory until the staged replacement is complete.
	if err := checkRemoteFileDest(dstRemote, target, typeMismatch, expectAbsent, expectedDest); err != nil {
		return 0, err
	}

	stagePath := remoteSyncStageName(target)
	stage, err := dstRemote.OpenTransferFile(stagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = dstRemote.Remove(stagePath)
		}
	}()

	written, copyErr := copyWithProgress(ctx, stage, src, report)
	closeErr := stage.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if mode != 0 {
		_ = dstRemote.Chmod(stagePath, mode)
	}
	if !modTime.IsZero() {
		if timer, ok := dstRemote.(remoteChtimes); ok {
			_ = timer.Chtimes(stagePath, modTime, modTime)
		}
	}
	if validateSource != nil {
		if err := validateSource(written, stagePath); err != nil {
			return written, err
		}
	}

	// Revalidate the live destination right at the publish boundary so edits or
	// creations made while the data was staged are never clobbered.
	info, exists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return written, err
	}
	if expectAbsent {
		if exists {
			return written, fmt.Errorf("%w: %s (created during transfer)", ErrSyncDestChanged, target)
		}
		// Plain SFTP v3 Rename (not PosixRename) refuses to replace an entry
		// created concurrently in the race window after Lstat.
		if err := dstRemote.Rename(stagePath, target); err != nil {
			if errors.Is(err, os.ErrExist) {
				return written, fmt.Errorf("%w: %s (created during transfer)", ErrSyncDestChanged, target)
			}
			return written, err
		}
		committed = true
		return written, nil
	}
	if !exists {
		return written, fmt.Errorf("%w: %s (removed during transfer)", ErrSyncDestChanged, target)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return written, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedDest); err != nil {
		return written, err
	}
	if info.IsDir() {
		if !typeMismatch {
			return written, fmt.Errorf("sftp: destination %s is a directory", target)
		}
		remover, ok := dstRemote.(remoteDirectoryRemover)
		if !ok {
			return written, fmt.Errorf("sftp: cannot remove directory at %s", target)
		}
		if entries, readErr := dstRemote.ReadDir(target); readErr != nil {
			return written, readErr
		} else if len(entries) > 0 {
			return written, fmt.Errorf("sftp: destination %s is a non-empty directory", target)
		}
		aside := remoteAsideName(target)
		if err := dstRemote.Rename(target, aside); err != nil {
			return written, fmt.Errorf("sftp: move existing directory aside: %w", err)
		}
		if entries, readErr := dstRemote.ReadDir(aside); readErr != nil || len(entries) > 0 {
			_ = dstRemote.Rename(aside, target)
			if readErr != nil {
				return written, readErr
			}
			return written, fmt.Errorf("sftp: destination %s is a non-empty directory", target)
		}
		if err := dstRemote.Rename(stagePath, target); err != nil {
			if restoreErr := dstRemote.Rename(aside, target); restoreErr != nil {
				return written, fmt.Errorf("sftp: publish file %s: %w; previous directory kept as %s: %v", target, err, aside, restoreErr)
			}
			return written, fmt.Errorf("sftp: publish file %s: %w", target, err)
		}
		committed = true
		_ = remover.RemoveDirectory(aside)
		return written, nil
	}
	if err := commitRemote(dstRemote, stagePath, target, true); err != nil {
		return written, err
	}
	committed = true
	return written, nil
}

func checkRemoteFileDest(dstRemote transferRemote, target string, typeMismatch, expectAbsent bool, expectedDest *SyncEntry) error {
	info, exists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return err
	}
	if !exists {
		if !expectAbsent && expectedDest != nil {
			return fmt.Errorf("%w: %s (removed since comparison)", ErrSyncDestChanged, target)
		}
		return nil
	}
	if expectAbsent {
		return fmt.Errorf("%w: %s (already exists)", ErrSyncDestChanged, target)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if err := verifyDestIdentity(target, info, expectedDest); err != nil {
		return err
	}
	if info.IsDir() {
		if !typeMismatch {
			return fmt.Errorf("sftp: destination %s is a directory", target)
		}
		if _, ok := dstRemote.(remoteDirectoryRemover); !ok {
			return fmt.Errorf("sftp: cannot remove directory at %s", target)
		}
		entries, err := dstRemote.ReadDir(target)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("sftp: destination %s is a non-empty directory", target)
		}
	}
	return nil
}

func syncDeleteEntry(destLocal bool, dstRemote transferRemote, dstRoot, rel string, isDir bool, expected *SyncEntry) error {
	if destLocal {
		target, err := joinLocalSyncPath(dstRoot, rel)
		if err != nil {
			return err
		}
		info, err := os.Lstat(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
		}
		if info.IsDir() != isDir {
			return fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, target)
		}
		if err := verifyDestIdentity(target, info, expected); err != nil {
			return err
		}
		err = os.Remove(target)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	target, err := joinRemoteWithin(dstRoot, rel)
	if err != nil {
		return err
	}
	info, exists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
	}
	if info.IsDir() != isDir {
		return fmt.Errorf("%w: %s (entry type changed)", ErrSyncDestChanged, target)
	}
	if err := verifyDestIdentity(target, info, expected); err != nil {
		return err
	}
	if isDir {
		remover, ok := dstRemote.(remoteDirectoryRemover)
		if !ok {
			return errors.New("sftp: server does not support removing directories")
		}
		err = remover.RemoveDirectory(target)
	} else {
		err = dstRemote.Remove(target)
	}
	if IsPathNotFound(err) {
		return nil
	}
	return err
}

func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, report func(int64)) (int64, error) {
	bufs := bufferPool.Get().(*[2][32 * 1024]byte)
	defer bufferPool.Put(bufs)
	buf := bufs[0][:]
	var (
		total    int64
		lastEmit time.Time
	)
	for {
		if err := ctx.Err(); err != nil {
			return total, ErrCanceled
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			nw, werr := dst.Write(buf[:n])
			total += int64(nw)
			if werr != nil {
				return total, werr
			}
			if nw != n {
				return total, io.ErrShortWrite
			}
			if report != nil {
				if now := time.Now(); now.Sub(lastEmit) >= syncProgressInterval {
					lastEmit = now
					report(total)
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if report != nil {
					report(total)
				}
				return total, nil
			}
			return total, rerr
		}
	}
}

func ensureRemoteParentDirs(client transferRemote, root, relDir string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	parts := strings.Split(relDir, "/")
	current := root
	for _, part := range parts {
		if !safeRemoteName(part) {
			return fmt.Errorf("%w: %q", ErrPathTraversal, part)
		}
		current = path.Join(current, part)
		if _, _, err := ensureRemoteDirectory(client, current); err != nil {
			return err
		}
	}
	return nil
}

func remoteSyncStageName(final string) string {
	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	base := fmt.Sprintf("%s.%s", path.Base(final), hex.EncodeToString(nonce[:]))
	return path.Join(path.Dir(final), transferStageName(base, ".part", false))
}

func entriesEqual(a, b SyncEntry, tolerance time.Duration) bool {
	if a.IsDir != b.IsDir {
		return false
	}
	if a.IsDir {
		return true
	}
	if a.Size != b.Size {
		return false
	}
	if a.ModTime.IsZero() || b.ModTime.IsZero() {
		return true
	}
	diff := a.ModTime.Sub(b.ModTime)
	if diff < 0 {
		diff = -diff
	}
	return diff <= tolerance
}

func cleanSideRoot(side SyncSide) string {
	if side.Local {
		return filepath.Clean(side.Root)
	}
	return path.Clean(side.Root)
}

func relativeFromRoot(local bool, root, abs string) string {
	if local {
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return ""
		}
		return filepath.ToSlash(rel)
	}
	root = path.Clean(root)
	abs = path.Clean(abs)
	switch {
	case abs == root:
		return ""
	case root == "/" && strings.HasPrefix(abs, "/"):
		return strings.TrimPrefix(abs, "/")
	case strings.HasPrefix(abs, root+"/"):
		return strings.TrimPrefix(abs, root+"/")
	default:
		return ""
	}
}

func validSyncRelPath(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, '\x00') {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

type localRootIdentity struct {
	canonical string
	stat      os.FileInfo
	ancestors []os.FileInfo
	verified  bool
}

func resolveLocalRootIdentity(root string) localRootIdentity {
	clean := filepath.Clean(root)
	if clean == "" {
		return localRootIdentity{}
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		return localRootIdentity{}
	}
	canon, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return localRootIdentity{}
	}
	canon, err = filepath.Abs(canon)
	if err != nil {
		return localRootIdentity{}
	}
	info, err := os.Stat(canon)
	if err != nil || !info.IsDir() {
		return localRootIdentity{canonical: canon}
	}
	ancestors := make([]os.FileInfo, 0, 8)
	cur := canon
	allStatOK := true
	for {
		st, statErr := os.Stat(cur)
		if statErr != nil {
			allStatOK = false
			break
		}
		ancestors = append(ancestors, st)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return localRootIdentity{
		canonical: canon,
		stat:      info,
		ancestors: ancestors,
		verified:  allStatOK,
	}
}

func localSyncPathsOverlap(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == "" || b == "" {
		return false
	}
	if a == b || strings.EqualFold(a, b) {
		return true
	}
	if rel, err := filepath.Rel(a, b); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return true
	}
	if rel, err := filepath.Rel(b, a); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return true
	}
	aLow, bLow := strings.ToLower(a), strings.ToLower(b)
	if rel, err := filepath.Rel(aLow, bLow); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return true
	}
	if rel, err := filepath.Rel(bLow, aLow); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return true
	}
	return false
}

func remoteSyncPathsOverlap(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	if a == "" || b == "" {
		return false
	}
	if a == b || a == "/" || b == "/" || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
		return true
	}
	aFold, bFold := foldSyncPath(a), foldSyncPath(b)
	return aFold == bFold || strings.HasPrefix(aFold, bFold+"/") || strings.HasPrefix(bFold, aFold+"/")
}

func resolveRemoteCanonicalRoot(remote Remote, root string) (string, bool) {
	if remote == nil {
		return "", false
	}
	rp, ok := remote.(interface{ RealPath(string) (string, error) })
	if !ok {
		return "", false
	}
	canon, err := rp.RealPath(path.Clean(root))
	if err != nil {
		return "", false
	}
	canon = path.Clean(canon)
	if !path.IsAbs(canon) {
		return "", false
	}
	return canon, true
}

func effectiveRemoteHostID(side SyncSide, remote Remote) string {
	if id := endpointIdentity(remote); id != "" {
		return id
	}
	return strings.TrimSpace(side.HostID)
}

// checkSyncRootsOverlap verifies physical ancestry and root identity for sideA
// and sideB. It returns ErrSyncRootsOverlap when the two roots resolve to the
// same directory or one is nested inside the other (including via symlinks or
// bind mounts). When physical disjointness cannot be established (for example,
// missing RealPath support, unknown remote host identity, or a mixed local and
// SFTP pair where the remote endpoint could expose the same storage), verified
// is false so callers keep comparison available while disabling destructive
// sync operations.
func checkSyncRootsOverlap(sideA SyncSide, remA Remote, sideB SyncSide, remB Remote) (verified bool, err error) {
	if sideA.Local && sideB.Local {
		if localSyncPathsOverlap(sideA.Root, sideB.Root) {
			return false, fmt.Errorf("%w: %s and %s", ErrSyncRootsOverlap, sideA.Root, sideB.Root)
		}
		idA := resolveLocalRootIdentity(sideA.Root)
		idB := resolveLocalRootIdentity(sideB.Root)
		if idA.canonical != "" && idB.canonical != "" && localSyncPathsOverlap(idA.canonical, idB.canonical) {
			return false, fmt.Errorf("%w: %s (%s) and %s (%s)", ErrSyncRootsOverlap, sideA.Root, idA.canonical, sideB.Root, idB.canonical)
		}
		if idA.stat != nil {
			for _, anc := range idB.ancestors {
				if os.SameFile(anc, idA.stat) {
					return false, fmt.Errorf("%w: %s is an ancestor of %s", ErrSyncRootsOverlap, sideA.Root, sideB.Root)
				}
			}
		}
		if idB.stat != nil {
			for _, anc := range idA.ancestors {
				if os.SameFile(anc, idB.stat) {
					return false, fmt.Errorf("%w: %s is an ancestor of %s", ErrSyncRootsOverlap, sideB.Root, sideA.Root)
				}
			}
		}
		return idA.verified && idB.verified, nil
	}

	if !sideA.Local && !sideB.Local {
		hostA := effectiveRemoteHostID(sideA, remA)
		hostB := effectiveRemoteHostID(sideB, remB)
		if hostA != "" && hostB != "" && hostA != hostB {
			// Distinct verified remote hosts cannot overlap on a single local
			// directory tree.
			return true, nil
		}
		canonA, okA := resolveRemoteCanonicalRoot(remA, sideA.Root)
		canonB, okB := resolveRemoteCanonicalRoot(remB, sideB.Root)
		if hostA != "" && hostA == hostB {
			if remoteSyncPathsOverlap(sideA.Root, sideB.Root) {
				return false, fmt.Errorf("%w: %s and %s", ErrSyncRootsOverlap, sideA.Root, sideB.Root)
			}
			if okA && okB && remoteSyncPathsOverlap(canonA, canonB) {
				return false, fmt.Errorf("%w: %s (%s) and %s (%s)", ErrSyncRootsOverlap, sideA.Root, canonA, sideB.Root, canonB)
			}
			return okA && okB, nil
		}
		// Host identity could not be established for one or both remote sides:
		// disable destructive sync rather than assuming they are different hosts.
		return false, nil
	}

	// Local vs Remote: an SFTP endpoint can expose the same underlying storage
	// as the local directory (for example via localhost SSH, container/VM bind
	// mounts, chroot, or network filesystems). Without evidence that the two
	// roots are physically disjoint, keep comparison available and disable
	// destructive sync operations.
	return false, nil
}

// LocalPathsOverlapPhysically reports whether two local paths overlap by
// spelling, resolved symlink path, or physical ancestor inode (os.SameFile).
func LocalPathsOverlapPhysically(a, b string) bool {
	if localSyncPathsOverlap(a, b) {
		return true
	}
	idA := resolveLocalRootIdentity(a)
	idB := resolveLocalRootIdentity(b)
	if idA.canonical != "" && idB.canonical != "" && localSyncPathsOverlap(idA.canonical, idB.canonical) {
		return true
	}
	if idA.stat != nil {
		for _, anc := range idB.ancestors {
			if os.SameFile(anc, idA.stat) {
				return true
			}
		}
	}
	if idB.stat != nil {
		for _, anc := range idA.ancestors {
			if os.SameFile(anc, idB.stat) {
				return true
			}
		}
	}
	return false
}

func joinLocalSyncPath(root, rel string) (string, error) {
	if !validSyncRelPath(rel) {
		return "", fmt.Errorf("%w: %q", ErrPathTraversal, rel)
	}
	native := filepath.FromSlash(rel)
	if !filepath.IsLocal(native) {
		return "", fmt.Errorf("%w: %q", ErrPathTraversal, rel)
	}
	return filepath.Join(root, native), nil
}
