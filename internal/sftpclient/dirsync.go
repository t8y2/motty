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
	RootA           string
	RootB           string
	Records         []SyncDiffRecord
	IdenticalFiles  int
	IdenticalDirs   int
	SkippedSymlinks int
	SummaryA        WalkSummary
	SummaryB        WalkSummary
	UnreadableDirsA []string
	UnreadableDirsB []string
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

	type walkSideResult struct {
		entries    map[string]SyncEntry
		unreadable []string
		symlinks   int
		summary    WalkSummary
		err        error
	}

	walkOne := func(side SyncSide, isA bool) walkSideResult {
		var reader DirReader
		if side.Local {
			reader = LocalReader{}
		} else {
			if side.OpenRemote == nil {
				return walkSideResult{err: errors.New("sftp: remote connection is unavailable")}
			}
			remote, err := side.OpenRemote()
			if err != nil {
				return walkSideResult{err: err}
			}
			var once sync.Once
			release := func() { once.Do(func() { _ = remote.Close() }) }
			defer release()
			defer context.AfterFunc(ctx, release)()
			reader = remote
		}

		root := cleanSideRoot(side)
		join := func(dir, name string) string { return path.Join(dir, name) }
		parallel := remoteScanParallel
		if side.Local {
			join = func(dir, name string) string { return filepath.Join(dir, name) }
			parallel = 2
		} else if IsApproximate(reader.(Remote)) {
			parallel = 1
		}

		tracked := &trackingDirReader{inner: reader, local: side.Local, root: root}
		entries := make(map[string]SyncEntry)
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
				if !side.Local && slices.Contains(syncPrunedSystemDirs, path.Clean(absDir)) {
					return true
				}
				rel := relativeFromRoot(side.Local, root, absDir)
				return rel != "" && matcher.Match(rel, true)
			},
		}

		summary := Walk(ctx, tracked, root, walkOpts, func(found []Found) {
			if len(found) == 0 {
				return
			}
			added := 0
			for _, item := range found {
				if item.Entry.Mode&os.ModeSymlink != 0 {
					symlinks++
					continue
				}
				isDir := item.Entry.Mode.Type() == os.ModeDir
				if !isDir && !item.Entry.Mode.IsRegular() {
					continue
				}
				rel := item.Entry.Name
				if item.Dir != "" {
					if side.Local {
						rel = filepath.ToSlash(filepath.Join(item.Dir, item.Entry.Name))
					} else {
						rel = path.Join(item.Dir, item.Entry.Name)
					}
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
		unreadable := tracked.failedDirs()
		if summary.RootErr != nil {
			return walkSideResult{entries: entries, unreadable: unreadable, symlinks: symlinks, summary: summary, err: summary.RootErr}
		}
		return walkSideResult{entries: entries, unreadable: unreadable, symlinks: symlinks, summary: summary}
	}

	var resA, resB walkSideResult
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		resA = walkOne(sideA, true)
	}()
	go func() {
		defer wg.Done()
		resB = walkOne(sideB, false)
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
		RootA:           cleanSideRoot(sideA),
		RootB:           cleanSideRoot(sideB),
		SkippedSymlinks: resA.symlinks + resB.symlinks,
		SummaryA:        resA.summary,
		SummaryB:        resB.summary,
		UnreadableDirsA: resA.unreadable,
		UnreadableDirsB: resB.unreadable,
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

// SourceDirUnreadable reports whether rel (or an ancestor directory) failed to
// read on the authoritative source side during comparison.
func (r CompareResult) SourceDirUnreadable(direction SyncDirection, rel string) bool {
	dirs := r.UnreadableDirsA
	if direction == SyncBToA {
		dirs = r.UnreadableDirsB
	}
	if len(dirs) == 0 {
		return false
	}
	rel = path.Clean(rel)
	for _, d := range dirs {
		if d == "" || rel == d || strings.HasPrefix(rel, d+"/") {
			return true
		}
	}
	return false
}

// BuildSyncPlan converts a direction-independent CompareResult into an ordered
// preview of planned transfers and optional deletions for one direction.
// Deletions are disabled when deleteExtra is false OR when the source scan was
// incomplete (unreadable or truncated subtrees): items missing on the source
// remain visible as DiffMissing with SyncActionNone so users can inspect them
// without risking unintended data loss. Destructive type replacements (such as
// replacing an existing destination file with a source directory) are also
// disabled when the source scan is incomplete or the source directory could not
// be read.
func BuildSyncPlan(result CompareResult, direction SyncDirection, deleteExtra bool) []SyncPlanItem {
	sourceIncomplete := result.SourceIncomplete(direction)
	allowDelete := deleteExtra && !sourceIncomplete
	items := make([]SyncPlanItem, 0, len(result.Records))
	for _, rec := range result.Records {
		src, dst := rec.SideA, rec.SideB
		if direction == SyncBToA {
			src, dst = rec.SideB, rec.SideA
		}
		item := SyncPlanItem{
			RelPath: rec.RelPath,
			Source:  src,
			Dest:    dst,
			State:   SyncItemPending,
		}
		switch {
		case src != nil && dst == nil:
			item.Status = DiffNew
			item.Action = SyncActionCopy
			item.IsDir = src.IsDir
			item.Selected = true
			if !src.IsDir {
				item.BytesTotal = src.Size
			}
		case src != nil && dst != nil:
			item.Status = DiffChanged
			item.IsDir = src.IsDir
			item.TypeMismatch = src.IsDir != dst.IsDir
			if item.TypeMismatch && (sourceIncomplete || result.SourceDirUnreadable(direction, rec.RelPath)) {
				// Never destroy an existing destination file/directory when the
				// source tree is incomplete or the replacing directory could not
				// be read.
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
			if allowDelete {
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

	ordered := make([]SyncPlanItem, 0, len(copyDirs)+len(copyFiles)+len(delFiles)+len(delDirs))
	ordered = append(ordered, copyDirs...)
	ordered = append(ordered, copyFiles...)
	ordered = append(ordered, delFiles...)
	ordered = append(ordered, delDirs...)
	summary.Total = len(ordered)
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
		for _, item := range ordered {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: msg})
			summary.Failed++
		}
		return summary
	}

	needSource := len(copyFiles) > 0
	for _, dirItem := range copyDirs {
		if dirItem.TypeMismatch {
			needSource = true
			break
		}
	}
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

	srcRoot := cleanSideRoot(sourceSide)
	dstRoot := cleanSideRoot(destSide)

	for _, item := range ordered {
		if ctx.Err() != nil {
			summary.Canceled = true
			return summary
		}
		if !validSyncRelPath(item.RelPath) {
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesTotal: item.BytesTotal, Err: ErrPathTraversal.Error()})
			summary.Failed++
			continue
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
				return summary
			}
			emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemFailed, BytesDone: written, BytesTotal: item.BytesTotal, Err: err.Error()})
			summary.Failed++
			continue
		}
		summary.Succeeded++
		summary.BytesDone += written
		emit(SyncItemEvent{RelPath: item.RelPath, State: SyncItemDone, BytesDone: item.BytesTotal, BytesTotal: item.BytesTotal})
	}
	return summary
}

type trackingDirReader struct {
	inner  DirReader
	local  bool
	root   string
	mu     sync.Mutex
	failed []string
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
		if typeMismatch {
			if info, err := os.Lstat(target); err == nil && !info.IsDir() {
				if info.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
				}
				if err := verifySourceDirReadable(srcLocal, srcRemote, srcRoot, rel); err != nil {
					return fmt.Errorf("sftp: source directory %s is unreadable: %w", rel, err)
				}
				if err := verifyDestIdentity(target, info, item.Dest); err != nil {
					return err
				}
				if err := os.Remove(target); err != nil {
					return err
				}
			}
		}
		return os.MkdirAll(target, mode|0o700)
	}
	target, err := joinRemoteWithin(dstRoot, rel)
	if err != nil {
		return err
	}
	if err := ensureRemoteParentDirs(dstRemote, dstRoot, path.Dir(rel)); err != nil {
		return err
	}
	if typeMismatch {
		if info, exists, err := remoteLstat(dstRemote, target); err == nil && exists && !info.IsDir() {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: %s", ErrSymbolicLink, target)
			}
			if err := verifySourceDirReadable(srcLocal, srcRemote, srcRoot, rel); err != nil {
				return fmt.Errorf("sftp: source directory %s is unreadable: %w", rel, err)
			}
			if err := verifyDestIdentity(target, info, item.Dest); err != nil {
				return err
			}
			if err := dstRemote.Remove(target); err != nil {
				return err
			}
		}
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

func syncCopyFile(ctx context.Context, srcLocal bool, srcRemote Remote, srcRoot string, destLocal bool, dstRemote transferRemote, dstRoot string, item SyncPlanItem, report func(int64)) (int64, error) {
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
		return syncWriteLocalFile(ctx, reader, dstRoot, item.RelPath, mode, modTime, item.TypeMismatch, item.Dest, report)
	}
	return syncWriteRemoteFile(ctx, reader, dstRemote, dstRoot, item.RelPath, mode, modTime, item.TypeMismatch, item.Dest, report)
}

func syncWriteLocalFile(ctx context.Context, src io.Reader, dstRoot, rel string, mode os.FileMode, modTime time.Time, typeMismatch bool, expectedDest *SyncEntry, report func(int64)) (int64, error) {
	target, err := joinLocalSyncPath(dstRoot, rel)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	if info, statErr := os.Lstat(target); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return 0, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
		}
		if expectedDest != nil {
			if err := verifyDestIdentity(target, info, expectedDest); err != nil {
				return 0, err
			}
		}
		if info.IsDir() {
			if !typeMismatch {
				return 0, fmt.Errorf("sftp: destination %s is a directory", target)
			}
			if err := os.Remove(target); err != nil {
				return 0, fmt.Errorf("destination is a non-empty directory: %w", err)
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return 0, statErr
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
	if err := replaceLocalFile(stagePath, target); err != nil {
		return written, err
	}
	committed = true
	return written, nil
}

func syncWriteRemoteFile(ctx context.Context, src io.Reader, dstRemote transferRemote, dstRoot, rel string, mode os.FileMode, modTime time.Time, typeMismatch bool, expectedDest *SyncEntry, report func(int64)) (int64, error) {
	target, err := joinRemoteWithin(dstRoot, rel)
	if err != nil {
		return 0, err
	}
	if parent := path.Dir(rel); parent != "." && parent != "" {
		if err := ensureRemoteParentDirs(dstRemote, dstRoot, parent); err != nil {
			return 0, err
		}
	}
	info, exists, err := remoteLstat(dstRemote, target)
	if err != nil {
		return 0, err
	}
	if exists {
		if info.Mode()&os.ModeSymlink != 0 {
			return 0, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
		}
		if expectedDest != nil {
			if err := verifyDestIdentity(target, info, expectedDest); err != nil {
				return 0, err
			}
		}
		if info.IsDir() {
			if !typeMismatch {
				return 0, fmt.Errorf("sftp: destination %s is a directory", target)
			}
			remover, ok := dstRemote.(remoteDirectoryRemover)
			if !ok {
				return 0, fmt.Errorf("sftp: cannot remove directory at %s", target)
			}
			if err := remover.RemoveDirectory(target); err != nil {
				return 0, fmt.Errorf("destination is a non-empty directory: %w", err)
			}
			exists = false
		}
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
	if err := commitRemote(dstRemote, stagePath, target, exists); err != nil {
		return written, err
	}
	committed = true
	return written, nil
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
