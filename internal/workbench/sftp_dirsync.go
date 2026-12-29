package workbench

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

const defaultDirSyncExcludes = ".git, .svn"

type dirSyncFilter uint8

const (
	dirSyncFilterAll dirSyncFilter = iota
	dirSyncFilterNew
	dirSyncFilterChanged
	dirSyncFilterMissing
	dirSyncFilterFailed
)

type dirSyncEndpoint struct {
	tabID    uint64
	title    string
	address  string
	root     string
	local    bool
	hostID   string
	encoding string
	view     *sftpView
	open     sftpclient.RemoteSource
}

// sftpDirSync owns the state of the dual-pane directory compare & sync modal
// dialog for an sftpWindow.
type sftpDirSync struct {
	open       bool
	instanceID uint64

	sideA dirSyncEndpoint
	sideB dirSyncEndpoint

	direction   sftpclient.SyncDirection
	deleteExtra bool
	useDirect   bool
	directAvail bool

	excludeEditor      text.Editor
	excludeField       ui.Field
	excludeBound       bool
	excludeInput       app.TextInput
	comparedExcludeRaw string
	comparedExcludes   []string

	comparing       bool
	compareGen      uint64
	compareCancel   context.CancelFunc
	compareProgress sftpclient.CompareProgress
	compareErr      string
	hasCompare      bool
	inventoryStale  bool
	compareResult   sftpclient.CompareResult

	plan       []sftpclient.SyncPlanItem
	indexByRel map[string]int
	filter     dirSyncFilter
	visible    []int
	list       ui.ListState

	syncing        bool
	syncGen        uint64
	syncCancel     context.CancelFunc
	syncTotal      int
	syncDone       int
	syncFailed     int
	syncBytesDone  int64
	syncBytesTotal int64
	syncCurrent    string
	syncFinished   bool
	syncCanceled   bool
	directFallback bool
	directUsed     bool
}

// dirSyncScanBatch coalesces high-frequency scan progress updates for one
// compare run without sharing mutable fields with subsequent dialog instances.
type dirSyncScanBatch struct {
	mu     sync.Mutex
	latest *sftpclient.CompareProgress
	posted bool
}

// dirSyncEventBatch coalesces per-item sync progress events for one sync run
// without sharing mutable fields with subsequent dialog instances.
type dirSyncEventBatch struct {
	mu     sync.Mutex
	events []sftpclient.SyncItemEvent
	posted bool
}

// canOpenDirSync reports whether the two currently visible panes hold two ready
// directories that can be compared and synced against each other.
func (w *sftpWindow) canOpenDirSync() bool {
	if w == nil || w.closed || w.anyModalOpen() || w.browse.pending != nil {
		return false
	}
	l, r := w.visibleTabOn(0), w.visibleTabOn(1)
	if !dirSyncTabEligible(l) || !dirSyncTabEligible(r) {
		return false
	}
	lp, rp := cleanPanePath(l.isLocal(), l.folder().path), cleanPanePath(r.isLocal(), r.folder().path)
	if lp == "" || rp == "" {
		return false
	}
	if l.isLocal() && r.isLocal() && localPathsOverlap(lp, rp) {
		return false
	}
	if !l.isLocal() && !r.isLocal() && sameRemoteServerTab(l, r) && remotePathsOverlap(lp, rp) {
		return false
	}
	return true
}

func localPathsOverlap(a, b string) bool {
	if sameLocalFolder(a, b) {
		return true
	}
	return sftpclient.LocalPathsOverlapPhysically(a, b)
}

func remotePathsOverlap(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	if a == b || a == "/" || b == "/" || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
		return true
	}
	aLow, bLow := strings.ToLower(a), strings.ToLower(b)
	return aLow == bLow || strings.HasPrefix(aLow, bLow+"/") || strings.HasPrefix(bLow, aLow+"/")
}

func dirSyncTabEligible(tab *sftpPaneTab) bool {
	if tab == nil || tab.closed || !tab.ready() || tab.view == nil || tab.container != nil {
		return false
	}
	folder := tab.folder()
	if folder == nil || folder.path == "" {
		return false
	}
	if tab.isLocal() {
		return tab.pendingLocal == "" && !tab.view.localBusy
	}
	if !tab.connected() || tab.view.openFiles == nil || tab.view.worker == nil {
		return false
	}
	// Directory sync uses SFTP read/write/stat/rename/remove operations.
	if tab.session.host.Protocol != protocolSSH || tab.view.approximate {
		return false
	}
	return true
}

func (w *sftpWindow) openDirSync() {
	if !w.canOpenDirSync() {
		return
	}
	l, r := w.visibleTabOn(0), w.visibleTabOn(1)
	w.clearTransientUI()
	nextInst := w.dirSync.instanceID + 1
	nextCompareGen := w.dirSync.compareGen + 1
	nextSyncGen := w.dirSync.syncGen + 1
	w.dirSync.stopAll()
	w.dirSync = sftpDirSync{
		open:        true,
		instanceID:  nextInst,
		compareGen:  nextCompareGen,
		syncGen:     nextSyncGen,
		sideA:       captureDirSyncEndpoint(l),
		sideB:       captureDirSyncEndpoint(r),
		direction:   sftpclient.SyncAToB,
		deleteExtra: false,
		useDirect:   false,
	}
	w.dirSync.excludeEditor.Insert(defaultDirSyncExcludes)
	w.dirSync.excludeField.Bind(&w.dirSync.excludeEditor)
	w.dirSync.excludeBound = true
	w.dirSync.directAvail = w.dirSyncDirectAvailable()
	w.startDirSyncCompare()
	w.invalidate()
}

func captureDirSyncEndpoint(tab *sftpPaneTab) dirSyncEndpoint {
	folder := tab.folder()
	var hostID string
	if !tab.isLocal() {
		switch {
		case tab.session.hostKey.Fingerprint != "":
			hostID = "hostkey:" + tab.session.hostKey.Fingerprint
		case tab.session.Address != "":
			hostID = "addr:" + tab.session.Address + "|" + tab.session.jumpPath + "|" + tab.session.proxyRoute
		}
	}
	return dirSyncEndpoint{
		tabID:    tab.id,
		title:    tab.title(),
		address:  tab.address(),
		root:     cleanPanePath(tab.isLocal(), folder.path),
		local:    tab.isLocal(),
		hostID:   hostID,
		encoding: folder.filenameEncoding,
		view:     tab.view,
		open:     tab.view.openFiles,
	}
}

func (d *sftpDirSync) stopAll() {
	if d == nil {
		return
	}
	if d.compareCancel != nil {
		d.compareCancel()
		d.compareCancel = nil
	}
	if d.syncCancel != nil {
		d.syncCancel()
		d.syncCancel = nil
	}
	d.comparing = false
	d.syncing = false
}

func (w *sftpWindow) closeDirSync() {
	if !w.dirSync.open {
		return
	}
	w.dirSync.stopAll()
	w.dirSync.open = false
	w.dirSync.instanceID++
	w.dirSync.compareGen++
	w.dirSync.syncGen++
	w.invalidate()
}

func (d *sftpDirSync) endpointsForDirection() (src, dst dirSyncEndpoint) {
	if d.direction == sftpclient.SyncBToA {
		return d.sideB, d.sideA
	}
	return d.sideA, d.sideB
}

func (w *sftpWindow) dirSyncDirectAvailable() bool {
	if w == nil || w.owner == nil || !w.dirSync.open {
		return false
	}
	src, dst := w.dirSync.endpointsForDirection()
	if src.local || dst.local || src.view == nil || dst.view == nil {
		return false
	}
	if sameRemoteCopyServer(w.owner, copySourceFromView(src.view), dst.view) {
		if src.view.sudo || dst.view.sudo {
			return false
		}
		srcSession, srcOK := w.owner.sftpSession(src.view)
		dstSession, dstOK := w.owner.sftpSession(dst.view)
		if !srcOK || !dstOK || srcSession == nil || dstSession == nil ||
			srcSession.host.probesDisabled() || dstSession.host.probesDisabled() {
			return false
		}
		conn := dst.view.fileConnection(dstSession)
		_, ok := conn.(interface {
			RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
		})
		return ok
	}
	_, _, ok := w.owner.directCopier(src.view)
	if !ok {
		return false
	}
	_, host, port, ok := w.owner.directTarget(dst.view)
	return ok && w.owner.directKnownHosts(host, port) != ""
}

func (w *sftpWindow) startDirSyncCompare() {
	d := &w.dirSync
	if !d.open || d.syncing {
		return
	}
	if d.compareCancel != nil {
		d.compareCancel()
		d.compareCancel = nil
	}
	d.compareGen++
	inst := d.instanceID
	gen := d.compareGen
	ctx, cancel := context.WithCancel(context.Background())
	d.compareCancel = cancel
	d.comparing = true
	d.compareErr = ""
	d.compareProgress = sftpclient.CompareProgress{}
	d.hasCompare = false
	d.inventoryStale = false
	d.plan = nil
	d.indexByRel = nil
	d.visible = nil
	d.syncFinished = false
	d.syncCanceled = false
	d.directFallback = false
	d.directUsed = false

	sideA := sftpclient.SyncSide{Root: d.sideA.root, Local: d.sideA.local, HostID: d.sideA.hostID, OpenRemote: d.sideA.open}
	sideB := sftpclient.SyncSide{Root: d.sideB.root, Local: d.sideB.local, HostID: d.sideB.hostID, OpenRemote: d.sideB.open}
	rawExcludes := strings.TrimSpace(d.excludeEditor.String())
	excludes := sftpclient.ParseExcludePatterns(rawExcludes)
	d.comparedExcludeRaw = rawExcludes
	d.comparedExcludes = excludes
	state := w.owner
	scanBatch := &dirSyncScanBatch{}

	go func() {
		defer cancel()
		result, err := sftpclient.CompareDirectories(ctx, sideA, sideB, sftpclient.CompareOptions{
			Excludes: excludes,
			Progress: func(p sftpclient.CompareProgress) {
				scanBatch.mu.Lock()
				pCopy := p
				scanBatch.latest = &pCopy
				shouldPost := !scanBatch.posted
				scanBatch.posted = true
				scanBatch.mu.Unlock()
				if !shouldPost {
					return
				}
				state.aiPost(func(*State) {
					scanBatch.mu.Lock()
					latest := scanBatch.latest
					scanBatch.latest = nil
					scanBatch.posted = false
					scanBatch.mu.Unlock()
					if !d.open || d.instanceID != inst || d.compareGen != gen || latest == nil {
						return
					}
					d.compareProgress = *latest
					w.invalidate()
				})
			},
		})
		state.aiPost(func(*State) {
			if !d.open || d.instanceID != inst || d.compareGen != gen {
				return
			}
			d.comparing = false
			d.compareCancel = nil
			if err != nil {
				if errors.Is(err, sftpclient.ErrCanceled) {
					w.invalidate()
					return
				}
				d.compareErr = err.Error()
				w.invalidate()
				return
			}
			// Reject the scan result if exclusions were edited while scanning.
			if strings.TrimSpace(d.excludeEditor.String()) != rawExcludes {
				d.invalidatePlan()
				w.invalidate()
				return
			}
			d.hasCompare = true
			d.inventoryStale = false
			d.compareResult = result
			w.rebuildDirSyncPlan()
			w.invalidate()
		})
	}()
}

func (d *sftpDirSync) excludesChanged() bool {
	if !d.hasCompare && !d.comparing {
		return false
	}
	curRaw := strings.TrimSpace(d.excludeEditor.String())
	if curRaw != d.comparedExcludeRaw {
		return true
	}
	return !slices.Equal(sftpclient.ParseExcludePatterns(curRaw), d.comparedExcludes)
}

func (d *sftpDirSync) invalidatePlan() {
	d.hasCompare = false
	d.inventoryStale = true
	d.deleteExtra = false
	d.plan = nil
	d.indexByRel = nil
	d.visible = nil
	d.syncFinished = false
	d.syncCanceled = false
	d.syncDone = 0
	d.syncTotal = 0
	d.syncFailed = 0
	d.syncBytesDone = 0
	d.syncBytesTotal = 0
	d.syncCurrent = ""
	d.directFallback = false
	d.directUsed = false
	d.filter = dirSyncFilterAll
}

// syncInputInvalidation invalidates any existing comparison plan and pending
// retries whenever the user has edited the exclusion patterns since the last
// comparison.
func (d *sftpDirSync) syncInputInvalidation() bool {
	if d.syncing {
		return false
	}
	if !d.hasCompare || !d.excludesChanged() {
		return false
	}
	d.invalidatePlan()
	return true
}

func (d *sftpDirSync) sourceIncomplete() bool {
	return d.hasCompare && d.compareResult.DestructiveBlocked(d.direction)
}

func (d *sftpDirSync) deleteExtraBlocked() bool {
	return !d.hasCompare || d.inventoryStale || d.excludesChanged() || d.sourceIncomplete()
}

func (w *sftpWindow) setDirSyncDirection(direction sftpclient.SyncDirection) {
	d := &w.dirSync
	if !d.open || d.syncing || d.direction == direction {
		return
	}
	d.syncInputInvalidation()
	d.direction = direction
	if d.inventoryStale || !d.hasCompare {
		// Previous writes or changed exclusions invalidated the comparison
		// inventory; clear it and run a fresh comparison before planning or
		// deleting in the new direction.
		d.invalidatePlan()
		d.directAvail = w.dirSyncDirectAvailable()
		if !d.directAvail {
			d.useDirect = false
		}
		w.startDirSyncCompare()
		return
	}
	w.rebuildDirSyncPlan()
}

func (w *sftpWindow) rebuildDirSyncPlan() {
	d := &w.dirSync
	d.syncInputInvalidation()
	d.directAvail = w.dirSyncDirectAvailable()
	if !d.directAvail {
		d.useDirect = false
	}
	if !d.hasCompare || d.inventoryStale {
		d.deleteExtra = false
		d.plan = nil
		d.indexByRel = nil
		d.visible = nil
		return
	}
	if d.sourceIncomplete() {
		d.deleteExtra = false
	}
	d.plan = sftpclient.BuildSyncPlan(d.compareResult, d.direction, d.deleteExtra)
	d.indexByRel = make(map[string]int, len(d.plan))
	for i := range d.plan {
		d.indexByRel[d.plan[i].RelPath] = i
	}
	d.syncFinished = false
	d.syncCanceled = false
	d.syncDone = 0
	d.syncTotal = 0
	d.syncFailed = 0
	d.syncBytesDone = 0
	d.syncBytesTotal = 0
	d.syncCurrent = ""
	d.directFallback = false
	d.directUsed = false
	if d.filter == dirSyncFilterFailed {
		d.filter = dirSyncFilterAll
	}
	d.rebuildVisible()
}

func (d *sftpDirSync) setDeleteExtra(enabled bool) {
	if d.syncing || d.comparing || (enabled && d.deleteExtraBlocked()) || d.deleteExtra == enabled {
		return
	}
	d.deleteExtra = enabled
	for i := range d.plan {
		if d.plan[i].Status != sftpclient.DiffMissing {
			continue
		}
		if enabled && !d.compareResult.PathProtected(d.plan[i].RelPath) {
			d.plan[i].Action = sftpclient.SyncActionDelete
			d.plan[i].Selected = true
		} else {
			d.plan[i].Action = sftpclient.SyncActionNone
			d.plan[i].Selected = false
		}
		d.plan[i].State = sftpclient.SyncItemPending
		d.plan[i].Err = ""
	}
	d.rebuildVisible()
}

func (d *sftpDirSync) rebuildVisible() {
	d.visible = d.visible[:0]
	for i := range d.plan {
		item := &d.plan[i]
		switch d.filter {
		case dirSyncFilterNew:
			if item.Status != sftpclient.DiffNew {
				continue
			}
		case dirSyncFilterChanged:
			if item.Status != sftpclient.DiffChanged {
				continue
			}
		case dirSyncFilterMissing:
			if item.Status != sftpclient.DiffMissing {
				continue
			}
		case dirSyncFilterFailed:
			if item.State != sftpclient.SyncItemFailed {
				continue
			}
		}
		d.visible = append(d.visible, i)
	}
}

func (d *sftpDirSync) selectAllVisible(selected bool) {
	if d.syncing || d.comparing {
		return
	}
	for _, idx := range d.visible {
		if d.plan[idx].Action == sftpclient.SyncActionNone {
			continue
		}
		d.plan[idx].Selected = selected
	}
}

func (d *sftpDirSync) toggleItemSelected(planIdx int) {
	if d.syncing || d.comparing || planIdx < 0 || planIdx >= len(d.plan) {
		return
	}
	if d.plan[planIdx].Action == sftpclient.SyncActionNone {
		return
	}
	d.plan[planIdx].Selected = !d.plan[planIdx].Selected
}

type dirSyncCounts struct {
	total            int
	newCount         int
	changedCount     int
	missingCount     int
	failedCount      int
	retryableFailCnt int
	selectedCopy     int
	selectedUpd      int
	selectedDel      int
	selectedTotal    int
	selectedBytes    int64
}

func (d *sftpDirSync) itemDestructive(item *sftpclient.SyncPlanItem) bool {
	return item.Action == sftpclient.SyncActionDelete || item.TypeMismatch
}

func (d *sftpDirSync) itemRetryable(item *sftpclient.SyncPlanItem) bool {
	if !d.hasCompare || d.excludesChanged() {
		return false
	}
	if item.State != sftpclient.SyncItemFailed || item.Action == sftpclient.SyncActionNone {
		return false
	}
	// Never reuse a stale delete or destructive type replacement on retry
	// without re-comparing first.
	if d.itemDestructive(item) && (d.inventoryStale || d.sourceIncomplete()) {
		return false
	}
	return true
}

func (d *sftpDirSync) counts() dirSyncCounts {
	var c dirSyncCounts
	if !d.hasCompare || d.excludesChanged() {
		return c
	}
	c.total = len(d.plan)
	for i := range d.plan {
		item := &d.plan[i]
		switch item.Status {
		case sftpclient.DiffNew:
			c.newCount++
		case sftpclient.DiffChanged:
			c.changedCount++
		case sftpclient.DiffMissing:
			c.missingCount++
		}
		if item.State == sftpclient.SyncItemFailed {
			c.failedCount++
			if d.itemRetryable(item) {
				c.retryableFailCnt++
			}
		}
		if item.Selected && item.Action != sftpclient.SyncActionNone {
			c.selectedTotal++
			switch item.Action {
			case sftpclient.SyncActionCopy:
				c.selectedCopy++
				c.selectedBytes += item.BytesTotal
			case sftpclient.SyncActionUpdate:
				c.selectedUpd++
				c.selectedBytes += item.BytesTotal
			case sftpclient.SyncActionDelete:
				c.selectedDel++
			}
		}
	}
	return c
}

func (w *sftpWindow) startDirSync(retryOnly bool) {
	d := &w.dirSync
	if !d.open || d.comparing || d.syncing {
		return
	}
	if d.syncInputInvalidation() {
		w.invalidate()
		return
	}
	if !d.hasCompare || len(d.plan) == 0 {
		return
	}
	if !retryOnly && d.inventoryStale {
		return
	}

	var batch []sftpclient.SyncPlanItem
	var totalBytes int64
	for i := range d.plan {
		item := &d.plan[i]
		if retryOnly {
			if !d.itemRetryable(item) {
				continue
			}
			item.Selected = true
		} else if !item.Selected || item.Action == sftpclient.SyncActionNone {
			continue
		} else if item.Action == sftpclient.SyncActionDelete && d.deleteExtraBlocked() {
			continue
		} else if d.compareResult.PathProtected(item.RelPath) {
			continue
		} else if item.TypeMismatch && d.sourceIncomplete() {
			continue
		}
		item.State = sftpclient.SyncItemPending
		item.BytesDone = 0
		item.Err = ""
		totalBytes += item.BytesTotal
		batch = append(batch, *item)
	}
	if len(batch) == 0 {
		return
	}

	srcEp, dstEp := d.endpointsForDirection()
	srcSide := sftpclient.SyncSide{Root: srcEp.root, Local: srcEp.local, HostID: srcEp.hostID, OpenRemote: srcEp.open}
	dstSide := sftpclient.SyncSide{Root: dstEp.root, Local: dstEp.local, HostID: dstEp.hostID, OpenRemote: dstEp.open}

	d.syncGen++
	inst := d.instanceID
	gen := d.syncGen
	ctx, cancel := context.WithCancel(context.Background())
	d.syncCancel = cancel
	d.syncing = true
	d.syncFinished = false
	d.syncCanceled = false
	d.syncTotal = len(batch)
	d.syncDone = 0
	d.syncFailed = 0
	d.syncBytesDone = 0
	d.syncBytesTotal = totalBytes
	d.syncCurrent = ""
	d.directFallback = false
	d.directUsed = false

	directRunner := w.prepareDirectSyncRunner(srcEp, dstEp, d.useDirect)
	state := w.owner
	dstTabID := dstEp.tabID
	eventBatch := &dirSyncEventBatch{}

	postEvent := func(ev sftpclient.SyncItemEvent) {
		eventBatch.mu.Lock()
		eventBatch.events = append(eventBatch.events, ev)
		shouldPost := !eventBatch.posted
		eventBatch.posted = true
		eventBatch.mu.Unlock()
		if !shouldPost {
			return
		}
		state.aiPost(func(*State) {
			w.drainDirSyncEvents(inst, gen, eventBatch)
			w.invalidate()
		})
	}

	go func() {
		defer cancel()
		var (
			summary       sftpclient.SyncRunSummary
			usedDirect    bool
			directFellBak bool
		)
		if directRunner != nil {
			directSummary, fellBack := runDirectThenRelaySync(ctx, directRunner, srcSide, dstSide, batch, postEvent)
			summary = directSummary
			usedDirect = !fellBack
			directFellBak = fellBack
		} else {
			summary = sftpclient.ExecuteSync(ctx, srcSide, dstSide, batch, postEvent)
		}

		state.aiPost(func(*State) {
			w.drainDirSyncEvents(inst, gen, eventBatch)
			if !d.open || d.instanceID != inst || d.syncGen != gen {
				return
			}
			d.syncing = false
			d.syncCancel = nil
			d.syncFinished = true
			d.syncCanceled = summary.Canceled
			d.syncCurrent = ""
			d.directUsed = usedDirect
			d.directFallback = directFellBak
			// Any completed write/delete (or a direct run that started publishing)
			// makes the pre-sync comparison inventory stale; prevent destructive
			// follow-up runs or reversed plans until the user re-compares.
			if summary.Succeeded > 0 || usedDirect {
				d.inventoryStale = true
				d.deleteExtra = false
				for i := range d.plan {
					if d.plan[i].Status == sftpclient.DiffMissing && d.plan[i].State != sftpclient.SyncItemDone && d.plan[i].State != sftpclient.SyncItemFailed {
						d.plan[i].Action = sftpclient.SyncActionNone
						d.plan[i].Selected = false
					}
				}
			}
			d.rebuildVisible()
			if summary.Succeeded > 0 {
				w.refreshDirSyncDestination(dstTabID)
			}
			w.invalidate()
		})
	}()
}

func (w *sftpWindow) drainDirSyncEvents(inst, gen uint64, batch *dirSyncEventBatch) {
	d := &w.dirSync
	batch.mu.Lock()
	events := batch.events
	batch.events = nil
	batch.posted = false
	batch.mu.Unlock()
	if !d.open || d.instanceID != inst || d.syncGen != gen || len(events) == 0 {
		return
	}
	for _, ev := range events {
		idx, ok := d.indexByRel[ev.RelPath]
		if !ok || idx < 0 || idx >= len(d.plan) {
			continue
		}
		item := &d.plan[idx]
		prevState := item.State
		prevBytes := item.BytesDone
		item.State = ev.State
		item.BytesDone = ev.BytesDone
		item.Err = ev.Err
		if ev.BytesDone > prevBytes {
			d.syncBytesDone += ev.BytesDone - prevBytes
		}
		switch ev.State {
		case sftpclient.SyncItemRunning:
			d.syncCurrent = ev.RelPath
		case sftpclient.SyncItemDone:
			if prevState != sftpclient.SyncItemDone {
				d.syncDone++
			}
			if item.BytesTotal > item.BytesDone {
				d.syncBytesDone += item.BytesTotal - item.BytesDone
				item.BytesDone = item.BytesTotal
			}
		case sftpclient.SyncItemFailed:
			if prevState != sftpclient.SyncItemFailed {
				d.syncFailed++
			}
		}
	}
}

func (w *sftpWindow) refreshDirSyncDestination(tabID uint64) {
	tab, side := w.findTabByID(tabID)
	if tab == nil || side < 0 || tab.closed || !tab.ready() {
		return
	}
	if tab.isLocal() {
		_ = w.owner.refreshLocalDirectory(tab.view)
		return
	}
	if tab.connected() && !tab.view.busy && tab.view.path != "" {
		tab.view.forgetListings()
		w.owner.refreshSFTPDirectory(tab.view, tab.view.path)
	}
}

// directSyncExecutor runs the copy/update portion of a server-to-server sync
// directly between the two SSH servers without relaying bytes through this
// computer. It returns ErrDirectUnsupported (before modifying the destination)
// when the direct route cannot run so the caller falls back to memory relay.
type directSyncExecutor func(ctx context.Context, copyItems []sftpclient.SyncPlanItem, report func(bytesDone, bytesTotal int64)) error

// directSyncPartialError reports a direct sync failure after one or more items
// were already published. Callers must NOT replay the whole batch via SFTP;
// published indices are marked done and only unpublished items fail.
type directSyncPartialError struct {
	published map[int]bool
	err       error
}

func (e *directSyncPartialError) Error() string { return e.err.Error() }
func (e *directSyncPartialError) Unwrap() error { return e.err }

// runDirectThenRelaySync runs copy/update items via directRunner when requested
// and falls back to relayed ExecuteSync ONLY when direct transfer failed before
// publication started. If publication started and a later item failed, already-
// published items are reported done and unpublished items fail without replay.
// Deletions always execute item-by-item via SFTP so unchecked files are never
// touched.
func runDirectThenRelaySync(ctx context.Context, directRunner directSyncExecutor, srcSide, dstSide sftpclient.SyncSide, batch []sftpclient.SyncPlanItem, onEvent func(sftpclient.SyncItemEvent)) (summary sftpclient.SyncRunSummary, fellBack bool) {
	for _, item := range batch {
		if item.TypeMismatch {
			// Type replacements and their descendants must run together as a
			// rollback-safe unit via SFTP rather than splitting copies/deletes.
			return sftpclient.ExecuteSync(ctx, srcSide, dstSide, batch, onEvent), true
		}
	}
	var copyItems, deleteItems []sftpclient.SyncPlanItem
	var copyBytes int64
	for _, item := range batch {
		if item.Action == sftpclient.SyncActionDelete {
			deleteItems = append(deleteItems, item)
		} else {
			copyItems = append(copyItems, item)
			copyBytes += item.BytesTotal
		}
	}

	if len(copyItems) > 0 {
		for _, item := range copyItems {
			onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemRunning, BytesTotal: item.BytesTotal})
		}
		err := directRunner(ctx, copyItems, nil)
		if err != nil {
			var partial *directSyncPartialError
			if errors.As(err, &partial) && len(partial.published) > 0 {
				failMsg := partial.err.Error()
				if ctx.Err() != nil {
					summary.Canceled = true
					failMsg = sftpclient.ErrCanceled.Error()
				}
				for idx, item := range copyItems {
					if partial.published[idx] {
						onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemDone, BytesDone: item.BytesTotal, BytesTotal: item.BytesTotal})
						summary.Succeeded++
						summary.BytesDone += item.BytesTotal
					} else {
						onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemFailed, BytesTotal: item.BytesTotal, Err: failMsg})
						summary.Failed++
					}
					summary.Total++
				}
			} else if ctx.Err() != nil {
				for _, item := range copyItems {
					onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemFailed, BytesTotal: item.BytesTotal, Err: sftpclient.ErrCanceled.Error()})
				}
				return sftpclient.SyncRunSummary{Total: len(batch), Failed: len(copyItems), Canceled: true}, false
			} else if errors.Is(err, sftpclient.ErrDirectUnsupported) {
				// Direct route failed before publication started: safely fall
				// back to relayed SFTP transfer for the whole batch.
				return sftpclient.ExecuteSync(ctx, srcSide, dstSide, batch, onEvent), true
			} else {
				for _, item := range copyItems {
					onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemFailed, BytesTotal: item.BytesTotal, Err: err.Error()})
				}
				summary.Failed += len(copyItems)
				summary.Total += len(copyItems)
			}
		} else {
			for _, item := range copyItems {
				onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemDone, BytesDone: item.BytesTotal, BytesTotal: item.BytesTotal})
			}
			summary.Succeeded += len(copyItems)
			summary.Total += len(copyItems)
			summary.BytesDone += copyBytes
		}
	}

	if len(deleteItems) > 0 && ctx.Err() == nil {
		if summary.Failed > 0 {
			const skipReason = "skipped deletion because earlier copy/update failed"
			for _, item := range deleteItems {
				onEvent(sftpclient.SyncItemEvent{RelPath: item.RelPath, State: sftpclient.SyncItemFailed, BytesTotal: item.BytesTotal, Err: skipReason})
				summary.Failed++
				summary.Total++
			}
		} else {
			delSummary := sftpclient.ExecuteSync(ctx, srcSide, dstSide, deleteItems, onEvent)
			summary.Total += delSummary.Total
			summary.Succeeded += delSummary.Succeeded
			summary.Failed += delSummary.Failed
			summary.Canceled = summary.Canceled || delSummary.Canceled
		}
	}
	return summary, false
}

func (w *sftpWindow) prepareDirectSyncRunner(srcEp, dstEp dirSyncEndpoint, enabled bool) directSyncExecutor {
	if !enabled || srcEp.local || dstEp.local || srcEp.view == nil || dstEp.view == nil || !w.dirSyncDirectAvailable() {
		return nil
	}
	if sameRemoteCopyServer(w.owner, copySourceFromView(srcEp.view), dstEp.view) {
		dstSession, ok := w.owner.sftpSession(dstEp.view)
		if !ok || dstSession == nil {
			return nil
		}
		conn := dstEp.view.fileConnection(dstSession)
		if conn == nil {
			return nil
		}
		inputRunner, ok := conn.(interface {
			RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
		})
		if !ok {
			return nil
		}
		return func(ctx context.Context, copyItems []sftpclient.SyncPlanItem, _ func(int64, int64)) error {
			return runSameServerDirectSync(ctx, inputRunner.RunCommandInput, srcEp.root, dstEp.root, copyItems)
		}
	}
	runner, _, ok := w.owner.directCopier(srcEp.view)
	if !ok {
		return nil
	}
	target, host, port, ok := w.owner.directTarget(dstEp.view)
	if !ok {
		return nil
	}
	records := w.owner.directKnownHosts(host, port)
	if records == "" {
		return nil
	}
	return func(ctx context.Context, copyItems []sftpclient.SyncPlanItem, report func(int64, int64)) error {
		return runRemoteDirectSync(ctx, runner, srcEp.root, dstEp.root, target, port, records, copyItems, report)
	}
}

// buildSameServerDirectSyncScript stages each regular file directly inside its
// target parent directory (so staging always lives on the actual target
// filesystem, even across nested mount points) and publishes via a strict
// rename-only/link-only helper (python3, perl, or python) that revalidates the
// compared destination at the publish boundary (expected absence for new files
// via atomic link+unlink, or matching regular-file size and mtime for updates
// via os.replace/rename) without ever falling back to mv's EXDEV copy.
// If no rename-only tool is available, the script reports motty-direct-no-rename
// before creating or modifying anything so the caller falls back to SFTP.
func buildSameServerDirectSyncScript(srcRoot, dstRoot string, items []sftpclient.SyncPlanItem) string {
	type stagedDir struct {
		itemIdx int
		relPath string
	}
	type stagedFile struct {
		itemIdx        int
		varName        string
		srcPath        string
		relPath        string
		relDir         string
		expectAbsent   bool
		expectSize     int64
		expectMtime    int64
		expectSrcSize  int64
		expectSrcMtime int64
	}
	var dirs []stagedDir
	var files []stagedFile
	for idx, item := range items {
		if item.IsDir {
			dirs = append(dirs, stagedDir{itemIdx: idx, relPath: item.RelPath})
			continue
		}
		relDir := path.Dir(item.RelPath)
		if relDir == "." {
			relDir = ""
		}
		expectAbsent := item.Action == sftpclient.SyncActionCopy && item.Dest == nil
		var expSize, expMtime int64
		expMtime = -1
		if !expectAbsent && item.Dest != nil {
			expSize = item.Dest.Size
			if !item.Dest.ModTime.IsZero() {
				expMtime = item.Dest.ModTime.Unix()
			}
		}
		expSrcSize, expSrcMtime := int64(-1), int64(-1)
		if item.Source != nil {
			expSrcSize = item.Source.Size
			if !item.Source.ModTime.IsZero() {
				expSrcMtime = item.Source.ModTime.Unix()
			}
		}
		files = append(files, stagedFile{
			itemIdx:        idx,
			varName:        fmt.Sprintf("st_%d", len(files)),
			srcPath:        path.Join(srcRoot, item.RelPath),
			relPath:        item.RelPath,
			relDir:         relDir,
			expectAbsent:   expectAbsent,
			expectSize:     expSize,
			expectMtime:    expMtime,
			expectSrcSize:  expSrcSize,
			expectSrcMtime: expSrcMtime,
		})
	}

	const pyPublish = `import errno,os,stat,sys
stage,dst,mode,es,em,src,ss,sm=sys.argv[1],sys.argv[2],sys.argv[3],int(sys.argv[4]),int(sys.argv[5]),sys.argv[6],int(sys.argv[7]),int(sys.argv[8])
try:
 sst=os.lstat(src)
 fst=os.lstat(stage)
except OSError as e:
 sys.stderr.write("motty-direct-source-changed: %s\n"%e)
 sys.exit(4)
if not stat.S_ISREG(sst.st_mode) or not stat.S_ISREG(fst.st_mode) or fst.st_size!=sst.st_size or (ss>=0 and (sst.st_size!=ss or fst.st_size!=ss)) or (sm>=0 and int(sst.st_mtime)!=sm):
 sys.stderr.write("motty-direct-source-changed: source or staged bytes changed\n")
 sys.exit(4)
if mode=="absent":
 try:
  os.lstat(dst)
  sys.stderr.write("motty-direct-dest-changed: destination exists\n")
  sys.exit(2)
 except OSError as e:
  if e.errno!=errno.ENOENT:
   raise
 try:
  os.link(stage,dst)
 except OSError as e:
  if e.errno==errno.EEXIST:
   sys.stderr.write("motty-direct-dest-changed: destination created during transfer\n")
   sys.exit(2)
  if e.errno in (errno.EPERM,getattr(errno,"ENOTSUP",-1),getattr(errno,"EOPNOTSUPP",-1),errno.ENOSYS):
   sys.stderr.write("motty-direct-no-rename\n")
   sys.exit(3)
  raise
 os.unlink(stage)
else:
 try:
  st=os.lstat(dst)
 except OSError as e:
  if e.errno==errno.ENOENT:
   sys.stderr.write("motty-direct-dest-changed: destination removed\n")
   sys.exit(2)
  raise
 if not stat.S_ISREG(st.st_mode) or st.st_size!=es or (em>=0 and int(st.st_mtime)!=em):
  sys.stderr.write("motty-direct-dest-changed: destination changed\n")
  sys.exit(2)
 os.replace(stage,dst) if hasattr(os,"replace") else os.rename(stage,dst)`

	const perlPublish = `use Errno qw(ENOENT EEXIST EPERM ENOSYS);
my ($stage,$dst,$mode,$es,$em,$src,$ss,$sm)=@ARGV;
my @sst=lstat($src);
my $sreg=@sst && (-f _ && !-l _);
my @fst=lstat($stage);
my $freg=@fst && (-f _ && !-l _);
if (!$sreg || !$freg || $fst[7]!=$sst[7] || ($ss>=0 && ($sst[7]!=$ss || $fst[7]!=$ss)) || ($sm>=0 && int($sst[9])!=$sm)) {
 print STDERR "motty-direct-source-changed: source or staged bytes changed\n"; exit 4;
}
if ($mode eq "absent") {
 if (lstat($dst)) { print STDERR "motty-direct-dest-changed: destination exists\n"; exit 2; }
 if (!link($stage,$dst)) {
  if ($! == EEXIST) { print STDERR "motty-direct-dest-changed: destination created during transfer\n"; exit 2; }
  if ($! == EPERM || $! == ENOSYS) { print STDERR "motty-direct-no-rename\n"; exit 3; }
  die "link: $!\n";
 }
 unlink($stage) or die "unlink: $!\n";
} else {
 my @st=lstat($dst);
 if (!@st) { print STDERR "motty-direct-dest-changed: destination removed\n"; exit 2; }
 if (!(-f _ && !-l _) || $st[7]!=$es || ($em>=0 && int($st[9])!=$em)) {
  print STDERR "motty-direct-dest-changed: destination changed\n"; exit 2;
 }
 rename($stage,$dst) or die "rename: $!\n";
}`

	const pyCheckRoots = `import os,sys
def norm(p):
 return os.path.realpath(p)
a,b=norm(sys.argv[1]),norm(sys.argv[2])
if a==b or a=="/" or b=="/" or a.startswith(b+"/") or b.startswith(a+"/"):
 sys.stderr.write("motty-direct-roots-overlap\n")
 sys.exit(5)
try:
 sa,sb=os.stat(a),os.stat(b)
except OSError:
 sys.exit(0)
for start,target in ((a,sb),(b,sa)):
 cur=start
 while True:
  try:
   if os.path.samestat(os.stat(cur),target):
    sys.stderr.write("motty-direct-roots-overlap\n")
    sys.exit(5)
  except OSError:
   break
  parent=os.path.dirname(cur)
  if parent==cur:
   break
  cur=parent`

	const perlCheckRoots = `use Cwd qw(abs_path);
use File::Basename qw(dirname);
my ($a,$b)=@ARGV;
my $ra=abs_path($a); $a=$ra if defined $ra;
my $rb=abs_path($b); $b=$rb if defined $rb;
$a=~s{/+$}{}; $a="/" if $a eq "";
$b=~s{/+$}{}; $b="/" if $b eq "";
if ($a eq $b || $a eq "/" || $b eq "/" || index($a,$b."/")==0 || index($b,$a."/")==0) {
 print STDERR "motty-direct-roots-overlap\n"; exit 5;
}
my @sa=stat($a); my @sb=stat($b);
exit 0 if !@sa || !@sb;
for my $pair ([$a,\@sb],[$b,\@sa]) {
 my ($cur,$tgt)=@$pair;
 while (1) {
  my @st=stat($cur);
  last if !@st;
  if ($st[0]==$tgt->[0] && $st[1]==$tgt->[1]) {
   print STDERR "motty-direct-roots-overlap\n"; exit 5;
  }
  my $p=dirname($cur);
  last if $p eq $cur;
  $cur=$p;
 }
}`

	var b strings.Builder
	b.WriteString("set -u\nexport LC_ALL=C\n")
	// Require a rename-only publisher with publish-boundary destination checks
	// (literal link+unlink / rename(2), never mv's EXDEV copy fallback).
	// Redirect child stdin from /dev/null because the script itself is streamed
	// on sh -s stdin.
	b.WriteString("if command -v python3 >/dev/null 2>&1; then\n")
	b.WriteString("  check_roots_disjoint() { python3 -c " + shellQuote(pyCheckRoots) + " \"$1\" \"$2\" </dev/null; }\n")
	b.WriteString("  publish_checked() { python3 -c " + shellQuote(pyPublish) + " \"$1\" \"$2\" \"$3\" \"$4\" \"$5\" \"$6\" \"$7\" \"$8\" </dev/null; }\n")
	b.WriteString("elif command -v perl >/dev/null 2>&1; then\n")
	b.WriteString("  check_roots_disjoint() { perl -e " + shellQuote(perlCheckRoots) + " \"$1\" \"$2\" </dev/null; }\n")
	b.WriteString("  publish_checked() { perl -e " + shellQuote(perlPublish) + " \"$1\" \"$2\" \"$3\" \"$4\" \"$5\" \"$6\" \"$7\" \"$8\" </dev/null; }\n")
	b.WriteString("elif command -v python >/dev/null 2>&1; then\n")
	b.WriteString("  check_roots_disjoint() { python -c " + shellQuote(pyCheckRoots) + " \"$1\" \"$2\" </dev/null; }\n")
	b.WriteString("  publish_checked() { python -c " + shellQuote(pyPublish) + " \"$1\" \"$2\" \"$3\" \"$4\" \"$5\" \"$6\" \"$7\" \"$8\" </dev/null; }\n")
	b.WriteString("else\n")
	b.WriteString("  echo motty-direct-no-rename\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")

	b.WriteString("check_roots_disjoint " + shellQuote(srcRoot) + " " + shellQuote(dstRoot) + " || exit $?\n")
	b.WriteString("if [ ! -d " + shellQuote(dstRoot) + " ]; then mkdir -p -- " + shellQuote(dstRoot) + " </dev/null || exit 1; fi\n")
	b.WriteString("cd -- " + shellQuote(dstRoot) + " || exit 1\n")

	for _, f := range files {
		b.WriteString(f.varName + "=\n")
	}
	b.WriteString("cleanup_stage() {\n")
	if len(files) == 0 {
		b.WriteString("  :\n")
	} else {
		for _, f := range files {
			b.WriteString("  [ -z \"$" + f.varName + "\" ] || rm -f -- \"$" + f.varName + "\" </dev/null\n")
		}
	}
	b.WriteString("}\n")
	b.WriteString("trap cleanup_stage EXIT\n")
	b.WriteString("trap 'cleanup_stage; exit 143' INT TERM HUP\n")

	// Phase 1: validate sources/targets and stage each regular file inside its
	// own target parent directory (on the actual target filesystem).
	for _, d := range dirs {
		dstRel := "./" + d.relPath
		b.WriteString("if [ -L " + shellQuote(dstRel) + " ] || { [ -e " + shellQuote(dstRel) + " ] && [ ! -d " + shellQuote(dstRel) + " ]; }; then echo motty-direct-type-conflict; exit 1; fi\n")
	}
	for _, f := range files {
		dstRel := "./" + f.relPath
		b.WriteString("if [ ! -f " + shellQuote(f.srcPath) + " ] || [ -L " + shellQuote(f.srcPath) + " ]; then echo motty-direct-type-conflict; exit 1; fi\n")
		b.WriteString("if [ -L " + shellQuote(dstRel) + " ] || [ -d " + shellQuote(dstRel) + " ]; then echo motty-direct-type-conflict; exit 1; fi\n")
		template := "./.motty-sync.XXXXXX"
		if f.relDir != "" {
			parentRel := "./" + f.relDir
			b.WriteString("if [ ! -d " + shellQuote(parentRel) + " ]; then mkdir -p -- " + shellQuote(parentRel) + " </dev/null || exit 1; fi\n")
			template = parentRel + "/.motty-sync.XXXXXX"
		}
		b.WriteString(f.varName + "=$(mktemp " + shellQuote(template) + " </dev/null) || exit 1\n")
		b.WriteString("cp -p -- " + shellQuote(f.srcPath) + " \"$" + f.varName + "\" </dev/null || exit 1\n")
	}

	// Phase 2: create directories and publish every staged sibling via strict
	// rename(2)/link(2) after revalidating destination identity at publish time.
	// Emit motty-direct-published:<idx> after each published item so a mid-batch
	// failure never replays already-published items.
	b.WriteString("echo motty-direct-sync-started\n")
	for _, d := range dirs {
		dstRel := "./" + d.relPath
		b.WriteString("if [ ! -d " + shellQuote(dstRel) + " ]; then mkdir -p -- " + shellQuote(dstRel) + " </dev/null || exit 1; fi\n")
		b.WriteString(fmt.Sprintf("printf 'motty-direct-published:%d\\n'\n", d.itemIdx))
	}
	for _, f := range files {
		dstRel := "./" + f.relPath
		mode := "file"
		if f.expectAbsent {
			mode = "absent"
		}
		b.WriteString(fmt.Sprintf("publish_checked \"$%s\" %s %s %d %d %s %d %d || exit $?\n",
			f.varName, shellQuote(dstRel), mode, f.expectSize, f.expectMtime, shellQuote(f.srcPath), f.expectSrcSize, f.expectSrcMtime))
		b.WriteString(f.varName + "=\n")
		b.WriteString(fmt.Sprintf("printf 'motty-direct-published:%d\\n'\n", f.itemIdx))
	}
	return b.String()
}

func parseDirectPublishedIndices(stdout string, total int) map[int]bool {
	var published map[int]bool
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		const prefix = "motty-direct-published:"
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(line, prefix))
		if err != nil || idx < 0 || idx >= total {
			continue
		}
		if published == nil {
			published = make(map[int]bool)
		}
		published[idx] = true
	}
	return published
}

// runSameServerDirectSync streams the generated sync script over stdin to
// "sh -s 2>&1" so large batches never hit the OS per-argument length limit
// (e.g. Linux's 128 KiB MAX_ARG_STRLEN).
func runSameServerDirectSync(ctx context.Context, runInput func(context.Context, string, []byte, int) ([]byte, error), srcRoot, dstRoot string, items []sftpclient.SyncPlanItem) error {
	if !path.IsAbs(srcRoot) || !path.IsAbs(dstRoot) {
		return sftpclient.ErrDirectUnsupported
	}
	for _, item := range items {
		if item.TypeMismatch {
			return sftpclient.ErrDirectUnsupported
		}
		// Updates must carry compared destination metadata so the publisher can
		// revalidate destination identity before replacing.
		if !item.IsDir && item.Action == sftpclient.SyncActionUpdate && item.Dest == nil {
			return sftpclient.ErrDirectUnsupported
		}
	}
	script := buildSameServerDirectSyncScript(srcRoot, dstRoot, items)
	maxOutput := max(8192, len(items)*32+8192)
	output, err := runInput(ctx, "sh -s 2>&1", []byte(script), maxOutput)
	out := string(output)
	started := strings.Contains(out, "motty-direct-sync-started")
	published := parseDirectPublishedIndices(out, len(items))
	wrapPartial := func(baseErr error) error {
		if len(published) > 0 {
			return &directSyncPartialError{published: published, err: baseErr}
		}
		return baseErr
	}
	if err != nil {
		if !started && len(published) == 0 && (errors.Is(err, sshconn.ErrCommandRefused) || errors.Is(err, sshconn.ErrInteractiveOnly)) {
			return fmt.Errorf("%w: %v", sftpclient.ErrDirectUnsupported, err)
		}
		if strings.Contains(out, "motty-direct-roots-overlap") {
			return fmt.Errorf("%w: %s and %s", sftpclient.ErrSyncRootsOverlap, srcRoot, dstRoot)
		}
		if strings.Contains(out, "motty-direct-source-changed") {
			return wrapPartial(fmt.Errorf("%w: %s", sftpclient.ErrSyncSourceChanged, strings.TrimSpace(out)))
		}
		if strings.Contains(out, "motty-direct-dest-changed") {
			return wrapPartial(fmt.Errorf("%w: %s", sftpclient.ErrSyncDestChanged, strings.TrimSpace(out)))
		}
		// Only fall back to SFTP relay if publication has NOT started yet.
		// Once motty-direct-sync-started is emitted or any item was published,
		// returning ErrDirectUnsupported would replay already-published items.
		if !started && len(published) == 0 && (strings.Contains(out, "motty-direct-no-rename") || strings.Contains(out, "motty-direct-type-conflict")) {
			return sftpclient.ErrDirectUnsupported
		}
		detail := strings.TrimSpace(out)
		if detail == "" {
			return wrapPartial(err)
		}
		return wrapPartial(fmt.Errorf("direct sync: %s (%v)", detail, err))
	}
	return nil
}

// buildDirectSyncScript builds a POSIX sh script run on the source server that
// first probes reachability and rsync availability on the destination; if the
// destination is unreachable or lacks rsync it prints motty-direct-unsupported
// before modifying anything so the caller can fall back to memory relay.
func buildDirectSyncScript(srcRoot, dstRoot, target string, port int, knownHosts, filesList string) string {
	sshArgs := "ssh -p " + strconv.Itoa(port) +
		` -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$motty_known_hosts"`
	probeRemote := "sh -c " + shellQuote("command -v rsync >/dev/null 2>&1 && mkdir -p -- "+shellQuote(dstRoot)+" && echo motty-dest-rsync")

	var s strings.Builder
	s.WriteString("set -u\nexport LC_ALL=C\n")
	s.WriteString("motty_known_hosts=" + shellQuote(knownHosts) + "\n")
	s.WriteString("motty_files=" + shellQuote(filesList) + "\n")
	s.WriteString("motty_status=\"${motty_known_hosts}.rc\"\n")
	s.WriteString("trap 'rm -f \"$motty_known_hosts\" \"$motty_files\" \"$motty_status\"' EXIT\n")
	s.WriteString("trap 'rm -f \"$motty_known_hosts\" \"$motty_files\" \"$motty_status\"; exit 143' INT TERM HUP\n")
	s.WriteString("command -v rsync >/dev/null 2>&1 && command -v tr >/dev/null 2>&1 || { echo motty-direct-unsupported; exit 1; }\n")
	s.WriteString("motty_probe=$(" + sshArgs + " -- " + shellQuote(target) + " " + shellQuote(probeRemote) + " 2>/dev/null) || { echo motty-direct-unsupported; exit 1; }\n")
	s.WriteString("case \"$motty_probe\" in *motty-dest-rsync*) ;; *) echo motty-direct-unsupported; exit 1 ;; esac\n")
	s.WriteString("echo motty-direct-started\n")
	rsyncCmd := fmt.Sprintf(
		`rsync -s -a --no-inplace --no-implied-dirs --files-from="$motty_files" --from0 --info=progress2 --timeout=300 -e "ssh -p %d -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$motty_known_hosts" -- %s %s`,
		port,
		shellQuote(strings.TrimRight(srcRoot, "/")+"/"),
		shellQuote(target+":"+strings.TrimRight(dstRoot, "/")+"/"),
	)
	s.WriteString("{ " + rsyncCmd + ` 2>&1; printf '%s\n' "$?" >"$motty_status"; } | tr '\r' '\n'` + "\n")
	s.WriteString("rc=$(cat \"$motty_status\" 2>/dev/null)\n")
	s.WriteString("exit \"${rc:-1}\"\n")
	return s.String()
}

func runRemoteDirectSync(ctx context.Context, runner directCopyRunner, srcRoot, dstRoot, target string, port int, records string, items []sftpclient.SyncPlanItem, report func(int64, int64)) error {
	// Cross-server rsync cannot revalidate each compared destination's exact
	// (size, mtime) or fail on newly appearing files at the publish boundary.
	// Return ErrDirectUnsupported so runDirectThenRelaySync routes through the
	// relayed SFTP path, which enforces publish-boundary identity checks.
	return sftpclient.ErrDirectUnsupported
}

func formatSyncDiffMeta(item *sftpclient.SyncPlanItem) string {
	if item == nil {
		return ""
	}
	if item.IsDir {
		return "/"
	}
	switch item.Status {
	case sftpclient.DiffNew:
		if item.Source != nil {
			return formatBytes(item.Source.Size)
		}
	case sftpclient.DiffChanged:
		if item.Source != nil && item.Dest != nil {
			if item.TypeMismatch {
				return "≠"
			}
			return formatBytes(item.Dest.Size) + " → " + formatBytes(item.Source.Size)
		}
	case sftpclient.DiffMissing:
		if item.Dest != nil {
			return formatBytes(item.Dest.Size)
		}
	}
	return ""
}

func joinSyncDisplayPath(local bool, root, rel string) string {
	if local {
		return filepath.Join(root, filepath.FromSlash(rel))
	}
	return path.Join(root, rel)
}
