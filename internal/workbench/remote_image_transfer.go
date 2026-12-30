package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
	"motty/internal/systemid"
)

const (
	imageTransferConnectTimeout = 20 * time.Second
	imageTransferProbeTimeout   = 45 * time.Second
	// imageTransferStallTimeout is how long the pipeline may go without a byte
	// reaching the target before the watchdog ends it.
	imageTransferStallTimeout  = 3 * time.Minute
	imageTransferPaintInterval = 200 * time.Millisecond
)

var (
	errImageTransferBadRoute        = errors.New("workbench: target host route is not usable")
	errImageTransferInteractive     = errors.New("workbench: target host needs an interactive login")
	errImageTransferRuntime         = errors.New("workbench: image transfer supports Docker or Podman only")
	errImageTransferHostSystem      = errors.New("workbench: image transfer supports Linux hosts only")
	errImageTransferChanged         = errors.New("workbench: source image changed before transfer")
	errImageTransferMismatch        = errors.New("workbench: target architecture does not match the image")
	errImageTransferUnsupportedConn = errors.New("workbench: connection does not support streamed image transfer")
	errImageTransferNoTarget        = errors.New("workbench: no target host selected")
	errImageTransferReplaceNeeded   = errors.New("workbench: target tag replacements need confirmation")
	errImageTransferReplaceChanged  = errors.New("workbench: target tag changed before loading")
)

func imageTransferRuntimeSupported(runtime remotetools.Runtime) bool {
	switch runtime {
	case remotetools.RuntimeDocker, remotetools.RuntimePodman, remotetools.RuntimeContainerd, remotetools.RuntimeContainerdK8s:
		return true
	}
	return false
}

// imageTransferSourceSystemSupported accepts every Linux distribution, not only
// the generic Linux id: Ubuntu, Debian and the rest report their own system id.
func imageTransferSourceSystemSupported(system systemid.System) bool {
	return system.IsLinux()
}

// imageTransferWorkbench is the state holding the host catalog and dialer. A
// detached tools window declares its dialogs on its own UI copy, which carries
// only presentation; the hosts and options live on the window's owner.
func imageTransferWorkbench(state *State) *State {
	if w := state.remoteWindow; w != nil && w.owner != nil {
		return w.owner
	}
	return state
}

func imageTransferPlatformText(osName, architecture, variant string) string {
	text := osName + "/" + architecture
	if variant != "" {
		text += "/" + variant
	}
	return text
}

func imageTransferEngineText(platform remotetools.EnginePlatform) string {
	return imageTransferPlatformText(platform.OS, platform.Architecture, platform.Variant)
}

func imageTransferImageText(info remotetools.ImageInfo) string {
	return imageTransferPlatformText(info.OS, info.Architecture, info.Variant)
}

func imageTransferSameID(first, second string) bool {
	normalize := func(id string) string {
		return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "sha256:")
	}
	left := normalize(first)
	return left != "" && left == normalize(second)
}

type imageTransferTargetStatus uint8

const (
	imageTransferTargetProbing imageTransferTargetStatus = iota
	imageTransferTargetReady
	imageTransferTargetError
	imageTransferTargetAuth
)

// imageTransferAuthReply carries one answer from the dialog's inline login
// prompt to the target's connection goroutine.
type imageTransferAuthReply uint8

const (
	imageTransferAuthTrust imageTransferAuthReply = iota + 1
	imageTransferAuthReject
	imageTransferAuthAnswers
	imageTransferAuthPassphrase
)

type imageTransferAuthAnswer struct {
	kind       imageTransferAuthReply
	answers    []string
	passphrase string
}

type imageTransferTarget struct {
	host Host
	// probeID invalidates a probe that finishes after the target was asked to
	// probe again. conn is the connected transport the probe and transfer use:
	// borrowed from an open session when there is one, otherwise dialed in the
	// background and owned by this dialog.
	probeID       uint32
	probedSession uint32
	status        imageTransferTargetStatus
	runtime       remotetools.Runtime
	platform      remotetools.EnginePlatform
	err           error
	conn          Connection
	ownedConn     bool
	probeStop     context.CancelFunc
	// What the target already has for each source reference and its repository
	// tags, read during the probe for the version hints, keyed by image ref.
	existing map[string]remotetools.ImageInfo
	repoTags map[string][]string
	repoTag  map[string]string
	repoID   map[string]string
	// confirmedReplace records the target image ID the user confirmed for a
	// tag replacement, keyed by source reference. A replacement whose target
	// ID changed before loading must be confirmed again.
	confirmedReplace map[string]string
	// Inline login prompt state for a background connection.
	authKey         uint64
	authPhase       sshconn.Phase
	authQuestions   []sshconn.Question
	authIdentity    string
	authHostKey     sshconn.HostKeyInfo
	authSecurityKey bool
	authFields      []dialogField
	authEditors     []text.Editor
	authReply       chan imageTransferAuthAnswer
}

type imageTransferStage uint8

const (
	imageTransferStagePreparing imageTransferStage = iota
	imageTransferStageStreaming
	imageTransferStageVerifying
	imageTransferStageDone
	imageTransferStagePresent
	imageTransferStageFailed
	imageTransferStageCanceled
	imageTransferStageQueued
)

// imageTransferSource is one image chosen for the transfer, inspected from the
// source host before targets are selected.
type imageTransferSource struct {
	key       string
	dangling  bool
	info      remotetools.ImageInfo
	infoReady bool
	infoErr   error
}

type imageTransferTask struct {
	imageRef string
	expected remotetools.ImageInfo
	target   *imageTransferTarget
	// confirmedReplaceID is the conflicting target image ID the user confirmed
	// before the batch started, so loading may replace exactly that image.
	confirmedReplaceID string
}

type imageTransferTaskResult struct {
	task     imageTransferTask
	stage    imageTransferStage
	bytes    int64
	total    int64
	elapsed  time.Duration
	err      error
	canceled bool
	failed   bool
}

type imageTransferBatch struct {
	tasks    []imageTransferTask
	results  []imageTransferTaskResult
	current  int
	canceled bool
	done     bool
}

// savedImageTransferRecord is one persisted image transfer outcome, kept in
// the local state file so recent transfers remain visible after restart.
type savedImageTransferRecord struct {
	Time       time.Time `json:"time"`
	Source     string    `json:"source,omitempty"`
	Target     string    `json:"target,omitempty"`
	Image      string    `json:"image"`
	Status     string    `json:"status"`
	Bytes      int64     `json:"bytes,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	Error      string    `json:"error,omitempty"`
}

const maxImageTransferHistory = 100

// imageTransferState is the transfer dialog's model and the background job it
// shows. It lives on the workbench state, not the tools view, so reopening the
// Docker dialogs can still show the job that is running.
type imageTransferState struct {
	open            bool
	sourceHost      Host
	sourceSessionID uint32
	sourceLabel     string
	images          []*imageTransferSource
	runtime         remotetools.Runtime
	targets         []*imageTransferTarget
	search          ui.Field
	selected        map[*imageTransferTarget]bool
	addChoice       string
	probeGen        uint32
	probeCtx        context.Context
	probeCancel     context.CancelFunc
	probeSem        chan struct{}
	job             *imageTransferJob
	batch           *imageTransferBatch
}

type imageTransferJobParams struct {
	sourceConn    Connection
	sourceSystem  string
	sourceTool    string
	sourceContext string
	targetHost    Host
	// targetConn is the target host's connected transport: borrowed from an open
	// session or dialed in the background by the transfer dialog.
	targetConn Connection
	imageRef   string
	expected   remotetools.ImageInfo
	// confirmedReplaceID is the target image ID confirmed for replacement.
	confirmedReplaceID string
}

type imageTransferJob struct {
	mu         sync.Mutex
	cancel     context.CancelFunc
	stage      imageTransferStage
	bytes      int64
	total      int64
	speed      int64
	started    time.Time
	elapsed    time.Duration
	err        error
	finished   bool
	failed     bool
	canceled   bool
	imageRef   string
	target     string
	targetHost Host
}

type imageTransferProgress struct {
	stage      imageTransferStage
	bytes      int64
	total      int64
	speed      int64
	elapsed    time.Duration
	err        error
	finished   bool
	failed     bool
	canceled   bool
	imageRef   string
	target     string
	targetHost Host
}

func (job *imageTransferJob) snapshot() imageTransferProgress {
	job.mu.Lock()
	defer job.mu.Unlock()
	elapsed := job.elapsed
	if !job.finished && !job.started.IsZero() {
		elapsed = time.Since(job.started)
	}
	return imageTransferProgress{
		stage: job.stage, bytes: job.bytes, total: job.total, speed: job.speed,
		elapsed: elapsed, err: job.err, finished: job.finished, failed: job.failed,
		canceled: job.canceled, imageRef: job.imageRef, target: job.target, targetHost: job.targetHost,
	}
}

func (job *imageTransferJob) running() bool {
	job.mu.Lock()
	defer job.mu.Unlock()
	return !job.finished
}

func (state *State) imageTransferState() *imageTransferState {
	if state.imageTransfer == nil {
		state.imageTransfer = &imageTransferState{}
	}
	return state.imageTransfer
}

func imageTransferRunning(it *imageTransferState) bool {
	return it != nil && ((it.batch != nil && !it.batch.done) || (it.job != nil && it.job.running()))
}

func imageTransferHostLabel(host Host) string {
	if label := strings.TrimSpace(host.Label); label != "" {
		return label
	}
	return host.Address
}

// imageTransferHostTitle is the target's visible name: the host label, or its
// address when it has no label, following the host privacy switch.
func (state *State) imageTransferHostTitle(host Host) string {
	owner := imageTransferWorkbench(state)
	if strings.TrimSpace(host.Label) != "" {
		return owner.hostPrivacySemanticLabel(host)
	}
	if owner.hostPrivacy.addressHidden() || owner.hostPrivacy.nameHidden() {
		return hostsPanelHiddenValue
	}
	return host.Address
}

// imageTransferMaskedHostText masks a saved host text when the privacy switch
// hides host names or addresses.
func (state *State) imageTransferMaskedHostText(value string) string {
	if value == "" {
		return ""
	}
	owner := imageTransferWorkbench(state)
	if owner.hostPrivacy.nameHidden() || owner.hostPrivacy.addressHidden() {
		return hostsPanelHiddenValue
	}
	return value
}

// imageTransferProgressTarget renders the current job's target host following
// the host privacy switch.
func (state *State) imageTransferProgressTarget(snapshot imageTransferProgress) string {
	if strings.TrimSpace(snapshot.targetHost.Label) != "" || snapshot.targetHost.Address != "" || snapshot.targetHost.CatalogID != "" {
		return state.imageTransferHostTitle(snapshot.targetHost)
	}
	return state.imageTransferMaskedHostText(snapshot.target)
}

func imageTransferRecordStage(status string) imageTransferStage {
	switch status {
	case "done":
		return imageTransferStageDone
	case "present":
		return imageTransferStagePresent
	case "canceled":
		return imageTransferStageCanceled
	}
	return imageTransferStageFailed
}

func cleanImageTransferHistory(saved []savedImageTransferRecord) []savedImageTransferRecord {
	if len(saved) == 0 {
		return nil
	}
	records := make([]savedImageTransferRecord, 0, min(len(saved), maxImageTransferHistory))
	for _, record := range saved {
		record.Image = strings.TrimSpace(record.Image)
		if record.Image == "" {
			continue
		}
		switch record.Status {
		case "done", "present", "failed", "canceled":
		default:
			continue
		}
		record.Source = strings.TrimSpace(record.Source)
		record.Target = strings.TrimSpace(record.Target)
		record.Error = strings.TrimSpace(record.Error)
		if len(record.Error) > 512 {
			record.Error = record.Error[:512]
		}
		if record.Bytes < 0 {
			record.Bytes = 0
		}
		if record.DurationMS < 0 {
			record.DurationMS = 0
		}
		records = append(records, record)
		if len(records) >= maxImageTransferHistory {
			break
		}
	}
	if len(records) == 0 {
		return nil
	}
	return records
}

func appendImageTransferRecord(history []savedImageTransferRecord, record savedImageTransferRecord) []savedImageTransferRecord {
	next := make([]savedImageTransferRecord, 0, min(len(history)+1, maxImageTransferHistory))
	next = append(next, record)
	next = append(next, history...)
	if len(next) > maxImageTransferHistory {
		next = next[:maxImageTransferHistory]
	}
	return next
}

func (state *State) clearImageTransferHistory() {
	owner := imageTransferWorkbench(state)
	owner.imageTransferHistory = nil
	owner.save()
	state.invalidateImageTransfer()
}

func (state *State) imageTransferErrorText(err error) string {
	if err == nil {
		return ""
	}
	m := state.messages.Tools
	switch {
	case errors.Is(err, errImageTransferStalled):
		return m.RemoteImageTransferStalled
	case errors.Is(err, errImageTransferInteractive):
		return m.RemoteImageTransferInteractive
	case errors.Is(err, errImageTransferRuntime):
		return m.RemoteImageTransferNeedDocker
	case errors.Is(err, errImageTransferHostSystem):
		return m.RemoteImageTransferNeedLinux
	case errors.Is(err, errImageTransferChanged):
		return m.RemoteImageTransferChanged
	case errors.Is(err, errImageTransferMismatch):
		return m.RemoteImageTransferMismatch
	case errors.Is(err, errImageTransferUnsupportedConn):
		return m.RemoteImageTransferUnsupportedConn
	case errors.Is(err, errImageTransferNoTarget):
		return m.RemoteImageTransferNoTargetSelected
	case errors.Is(err, errImageTransferReplaceNeeded):
		return m.RemoteImageTransferReplacementUnconfirmed
	case errors.Is(err, errImageTransferReplaceChanged):
		return m.RemoteImageTransferReplacementChanged
	case errors.Is(err, errImageTransferBadRoute):
		return m.RemoteImageTransferBadRoute
	case errors.Is(err, context.Canceled):
		return m.RemoteImageTransferStageCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf(m.RemoteErrFailedFmt, "timeout")
	}
	var side *imageTransferSideError
	if errors.As(err, &side) {
		detail := side.stderr
		if detail == "" && side.err != nil {
			detail = state.remoteErrorText(side.err)
		}
		if side.side == "source" {
			return fmt.Sprintf(m.RemoteImageTransferSourceFailedFmt, detail)
		}
		return fmt.Sprintf(m.RemoteImageTransferTargetFailedFmt, detail)
	}
	return state.remoteErrorText(err)
}

func imageTransferFirstReadySource(it *imageTransferState) *imageTransferSource {
	if it == nil {
		return nil
	}
	for _, source := range it.images {
		if source.infoReady {
			return source
		}
	}
	return nil
}

func imageTransferFirstCompatibleSource(it *imageTransferState, target *imageTransferTarget) *imageTransferSource {
	if it == nil || target == nil {
		return nil
	}
	for _, source := range it.images {
		if source.infoReady && !source.dangling && remotetools.PlatformMatches(source.info, target.platform) {
			return source
		}
	}
	return nil
}

func (state *State) imageTransferTargetDetail(target *imageTransferTarget) string {
	m := state.messages.Tools
	it := state.imageTransferState()
	detail := target.host.Group
	if detail != "" {
		detail += " · "
	}
	detail += imageTransferWorkbench(state).hostsPanelPrivacyAddress(target.host)
	switch target.status {
	case imageTransferTargetProbing:
		return detail + " · " + m.RemoteImageTransferProbing
	case imageTransferTargetAuth:
		return detail + " · " + m.RemoteImageTransferAuthTitle
	case imageTransferTargetError:
		text := fmt.Sprintf(m.RemoteImageTransferTargetErrorFmt, "")
		if target.err != nil {
			text = fmt.Sprintf(m.RemoteImageTransferTargetErrorFmt, state.imageTransferErrorText(target.err))
		}
		return detail + " · " + text + " · " + m.RemoteImageTransferReprobeHint
	}
	platform := imageTransferEngineText(target.platform)
	detail += " · " + target.runtime.DisplayName() + " · " + platform
	primary := imageTransferFirstReadySource(it)
	if primary != nil && imageTransferFirstCompatibleSource(it, target) == nil {
		return detail + " · " + fmt.Sprintf(m.RemoteImageTransferIncompatibleFmt, imageTransferImageText(primary.info), platform)
	}
	return detail
}

func (state *State) imageTransferTargetEligible(target *imageTransferTarget) bool {
	it := state.imageTransferState()
	return target.status == imageTransferTargetReady &&
		imageTransferFirstCompatibleSource(it, target) != nil
}

// imageTransferTargetConnected reports whether the target's transport is
// currently connected, whether borrowed from an open session or dialed here.
func (state *State) imageTransferTargetConnected(target *imageTransferTarget) bool {
	return target != nil && target.conn != nil && target.conn.Status().Phase == sshconn.PhaseConnected
}

// imageTransferBlockedHint explains why the transfer action cannot open for
// the chosen image, or returns "" when it can. The source session must be a
// Linux host (any Linux distribution, not one exact system id), without sudo,
// over a stream-capable connection; the image must be selected, current and
// tagged, and the engine supported.
func (state *State) imageTransferBlockedHint(selected, dangling bool) string {
	m := state.messages.Tools
	session, ok := state.remoteSession()
	if !ok {
		return state.messages.History.StatusNotConnected
	}
	if !selected {
		return m.RemoteNeedSelection
	}
	if state.remote.stale || state.remote.collectedAt.IsZero() {
		return m.RemoteRefreshRequired
	}
	if dangling {
		return m.RemoteImageTransferDangling
	}
	if state.remoteCRI() {
		return m.RemoteImageTransferNeedDocker
	}
	if !imageTransferSourceSystemSupported(commandSystem(session)) {
		return m.RemoteImageTransferNeedLinux
	}
	if session.sudoCommands {
		return m.RemoteImageTransferNoSudo
	}
	if _, ok := session.conn.(imageStreamConnection); !ok {
		return m.RemoteImageTransferUnsupportedConn
	}
	return ""
}

// imageTransferImages returns the images to transfer: all checked image rows
// when the user checked a batch, otherwise the focused image.
func (state *State) imageTransferImages() []remotetools.Resource {
	if checked := state.checkedResources(); len(checked) > 0 {
		return checked
	}
	return state.imageTransferActionImages(false)
}

// imageTransferActionImages picks the images an action targets: the checked
// batch for footer actions (allowBatch) and only the focused row for
// row-scoped actions such as the row context menu.
func (state *State) imageTransferActionImages(allowBatch bool) []remotetools.Resource {
	if allowBatch {
		if checked := state.checkedResources(); len(checked) > 0 {
			return checked
		}
	}
	if image, ok := state.selectedResource(); ok {
		return []remotetools.Resource{image}
	}
	return nil
}

func (state *State) imageTransferImagesBlockedHint(images []remotetools.Resource) string {
	if len(images) == 0 {
		return state.imageTransferBlockedHint(false, false)
	}
	dangling := false
	for _, image := range images {
		if image.Dangling {
			dangling = true
			break
		}
	}
	return state.imageTransferBlockedHint(true, dangling)
}

// imageTransferActionHint is the hint for the footer action and context menu:
// it checks the selected or checked images as well as the source session.
func (state *State) imageTransferActionHint() string {
	return state.imageTransferImagesBlockedHint(state.imageTransferImages())
}

// imageTransferRowActionHint is the hint for a row-scoped transfer action: it
// only evaluates the selected row, never the checked batch.
func (state *State) imageTransferRowActionHint() string {
	return state.imageTransferImagesBlockedHint(state.imageTransferActionImages(false))
}

// imageTransferHostUsable reports whether a saved host can be a transfer target:
// it is a saved SSH shell host other than the source and is not a known
// non-Linux system.
func imageTransferHostUsable(host Host, sourceCatalogID string) bool {
	return host.Protocol == protocolSSH && host.CatalogID != "" && host.savedShellTarget() &&
		host.CatalogID != sourceCatalogID &&
		(host.System == systemid.Unknown || imageTransferSourceSystemSupported(host.System))
}

// openImageTransferPickerImages validates the source side and starts probing the
// source images and every saved host that already has an open session. Hosts
// without one are added through the dialog's searchable picker instead.
func (state *State) openImageTransferPickerImages(images []remotetools.Resource) {
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		view.status, view.failed = state.messages.History.StatusNotConnected, true
		return
	}
	if current := state.imageTransfer; current != nil && current.open && imageTransferRunning(current) {
		current.open = true
		return
	}
	if hint := state.imageTransferImagesBlockedHint(images); hint != "" {
		view.status, view.failed = hint, true
		return
	}
	if previous := state.imageTransfer; previous != nil {
		if previous.probeCancel != nil {
			previous.probeCancel()
		}
		for _, target := range previous.targets {
			state.releaseImageTransferTarget(target)
		}
	}
	it := &imageTransferState{
		open: true, sourceHost: session.host, sourceSessionID: session.ID, sourceLabel: session.Title,
		selected: make(map[*imageTransferTarget]bool),
	}
	seenImages := make(map[string]bool, len(images))
	for _, image := range images {
		if seenImages[image.Key] {
			continue
		}
		seenImages[image.Key] = true
		it.images = append(it.images, &imageTransferSource{key: image.Key, dangling: image.Dangling})
	}
	owner := imageTransferWorkbench(state)
	_ = owner.loadVaultIdentities()
	seen := make(map[string]bool)
	for _, host := range owner.hosts {
		if !imageTransferHostUsable(host, session.host.CatalogID) || seen[host.CatalogID] {
			continue
		}
		if owner.connectedSessionForHost(host, nil) == nil {
			continue
		}
		seen[host.CatalogID] = true
		it.targets = append(it.targets, &imageTransferTarget{host: host})
	}
	state.imageTransfer = it
	state.startImageTransferProbes(it)
}

// startImageTransferProbes (re)probes the source image and every target. A
// target with an open session borrows it; any other target is dialed in the
// background without opening a terminal session.
func (state *State) startImageTransferProbes(it *imageTransferState) {
	if it == nil || !it.open {
		return
	}
	owner := imageTransferWorkbench(state)
	if it.probeCancel != nil {
		it.probeCancel()
		it.probeCancel = nil
	}
	it.probeGen++
	gen := it.probeGen
	for _, source := range it.images {
		source.infoReady = false
		source.infoErr = nil
	}
	it.runtime = 0
	ctx, cancel := context.WithCancel(context.Background())
	it.probeCtx, it.probeCancel = ctx, cancel
	it.probeSem = make(chan struct{}, 4)
	references := it.imageTransferReferences()
	for _, target := range it.targets {
		state.launchImageTransferTargetProbe(owner, it, target, ctx, gen)
	}
	if session, ok := state.remoteSession(); ok && session.conn != nil {
		runner := state.remoteCommandRunner(session)
		go state.probeImageTransferSource(it, gen, ctx, runner, references)
		return
	}
	state.postRemoteToolsUpdate(func(s *State) {
		current := s.imageTransfer
		if current != it || current == nil || current.probeGen != gen || !current.open {
			return
		}
		for _, source := range current.images {
			source.infoErr = sshconn.ErrDisconnected
		}
	})
}

func (it *imageTransferState) imageTransferReferences() []string {
	if it == nil {
		return nil
	}
	references := make([]string, 0, len(it.images))
	for _, source := range it.images {
		references = append(references, source.key)
	}
	return references
}

// releaseImageTransferTarget stops a target's probe and closes the connection
// the dialog dialed for it. A connection borrowed from an open session is left
// alone: the session owns it.
func (state *State) releaseImageTransferTarget(target *imageTransferTarget) {
	if target == nil {
		return
	}
	target.probeID++
	if target.probeStop != nil {
		target.probeStop()
		target.probeStop = nil
	}
	if target.ownedConn && target.conn != nil {
		target.conn.Cancel()
	}
	target.conn = nil
	target.ownedConn = false
	target.probedSession = 0
	target.authReply = nil
	clearImageTransferAuth(target)
}

func clearImageTransferAuth(target *imageTransferTarget) {
	if target == nil {
		return
	}
	target.authKey = 0
	target.authPhase = 0
	target.authQuestions = nil
	target.authIdentity = ""
	target.authHostKey = sshconn.HostKeyInfo{}
	target.authSecurityKey = false
	target.authFields = nil
	target.authEditors = nil
}

// launchImageTransferTargetProbe starts one target's probe on the window
// thread. The target borrows an open session's connection when there is one,
// and otherwise dials in the background with login answered inline in the
// dialog.
func (state *State) launchImageTransferTargetProbe(owner *State, it *imageTransferState, target *imageTransferTarget, ctx context.Context, gen uint32) {
	state.releaseImageTransferTarget(target)
	target.probeID++
	probeID := target.probeID
	target.err = nil
	target.runtime, target.platform = 0, remotetools.EnginePlatform{}
	target.existing, target.repoTags, target.repoTag, target.repoID = nil, nil, nil, nil
	target.confirmedReplace = nil
	target.status = imageTransferTargetProbing
	sem := it.probeSem
	if sem == nil {
		sem = make(chan struct{}, 4)
		it.probeSem = sem
	}
	references := it.imageTransferReferences()
	if session := owner.connectedSessionForHost(target.host, nil); session != nil && session.conn != nil {
		target.probedSession = session.ID
		target.conn = session.conn
		target.ownedConn = false
		go state.probeImageTransferTarget(it, gen, target, probeID, target.host, session.conn, references, ctx, sem)
		return
	}
	_ = owner.tryLoadVaultIdentities()
	config, _, valid := owner.hostCatalog.sshConfigFor(target.host, target.host, owner.connectionEnv(nil))
	if !valid || config.Host == "" || (config.Proxy != nil && config.Proxy.Err != nil) || owner.options.Dial == nil {
		target.status = imageTransferTargetError
		target.err = errImageTransferBadRoute
		return
	}
	config.SecurityKeyAgent = newSecurityKeyAgent(owner).Agent
	conn := owner.options.Dial(config)
	if conn == nil {
		target.status = imageTransferTargetError
		target.err = sshconn.ErrDisconnected
		return
	}
	probeCtx, probeStop := context.WithCancel(ctx)
	reply := make(chan imageTransferAuthAnswer, 1)
	target.conn = conn
	target.ownedConn = true
	target.probeStop = probeStop
	target.authReply = reply
	go state.connectImageTransferTarget(it, gen, target, probeID, target.host, conn, references, reply, probeCtx, sem)
}

// reprobeImageTransfer restarts the source and target probes.
func (state *State) reprobeImageTransfer() {
	it := state.imageTransfer
	if it == nil || !it.open || imageTransferRunning(it) {
		return
	}
	_ = imageTransferWorkbench(state).loadVaultIdentities()
	state.startImageTransferProbes(it)
}

// reprobeImageTransferTarget retries one target from its card.
func (state *State) reprobeImageTransferTarget(target *imageTransferTarget) {
	it := state.imageTransfer
	if it == nil || !it.open || target == nil || imageTransferRunning(it) {
		return
	}
	owner := imageTransferWorkbench(state)
	_ = owner.loadVaultIdentities()
	if it.probeCtx == nil || it.probeCtx.Err() != nil {
		state.startImageTransferProbes(it)
		return
	}
	state.launchImageTransferTargetProbe(owner, it, target, it.probeCtx, it.probeGen)
	state.invalidateImageTransfer()
}

// addImageTransferTarget adds a host chosen in the dialog's picker to the target
// list and probes it in the background.
func (state *State) addImageTransferTarget(host Host) {
	it := state.imageTransfer
	if it == nil || !it.open || imageTransferRunning(it) {
		return
	}
	for _, target := range it.targets {
		if target.host.CatalogID == host.CatalogID {
			return
		}
	}
	owner := imageTransferWorkbench(state)
	_ = owner.loadVaultIdentities()
	it.targets = append(it.targets, &imageTransferTarget{host: host})
	target := it.targets[len(it.targets)-1]
	if it.probeCtx == nil || it.probeCtx.Err() != nil {
		state.startImageTransferProbes(it)
		state.invalidateImageTransfer()
		return
	}
	state.launchImageTransferTargetProbe(owner, it, target, it.probeCtx, it.probeGen)
	state.invalidateImageTransfer()
}

// imageTransferAddHostChoices lists the saved hosts the picker may still add:
// usable targets that are not already in the list.
func (state *State) imageTransferAddHostChoices(it *imageTransferState) []string {
	if it == nil {
		return nil
	}
	owner := imageTransferWorkbench(state)
	used := make(map[string]bool, len(it.targets))
	for _, target := range it.targets {
		used[target.host.CatalogID] = true
	}
	choices := make([]string, 0)
	for _, host := range owner.hosts {
		if !imageTransferHostUsable(host, it.sourceHost.CatalogID) || used[host.CatalogID] {
			continue
		}
		used[host.CatalogID] = true
		choices = append(choices, host.CatalogID)
	}
	return choices
}

func (state *State) imageTransferAddHostName(id string) string {
	owner := imageTransferWorkbench(state)
	host, ok := owner.hostByCatalogID(id)
	if !ok {
		return ""
	}
	return owner.imageTransferHostTitle(host)
}

func (state *State) imageTransferAddHostOption(id string) ui.ComboboxOption {
	owner := imageTransferWorkbench(state)
	host, ok := owner.hostByCatalogID(id)
	if !ok {
		return ui.ComboboxOption{}
	}
	option := ui.ComboboxOption{Label: state.imageTransferAddHostName(id)}
	if owner.hostPrivacy.enabled {
		return option
	}
	detail := owner.hostsPanelPrivacyAddress(host)
	if group := strings.TrimSpace(host.Group); group != "" {
		detail = group + " · " + detail
	}
	option.Detail = detail
	return option
}

// answerImageTransferAuth carries one inline login answer to the target's
// connection goroutine and puts the target back in its probing state.
func (state *State) answerImageTransferAuth(target *imageTransferTarget, answer imageTransferAuthAnswer) {
	if target == nil || target.authReply == nil {
		return
	}
	select {
	case target.authReply <- answer:
	default:
	}
	clearImageTransferAuth(target)
	target.status = imageTransferTargetProbing
	state.invalidateImageTransfer()
}

func (state *State) submitImageTransferAuthAnswers(target *imageTransferTarget) {
	if target == nil || target.status != imageTransferTargetAuth {
		return
	}
	answers := make([]string, len(target.authEditors))
	for index := range target.authEditors {
		answers[index] = target.authEditors[index].String()
	}
	state.answerImageTransferAuth(target, imageTransferAuthAnswer{kind: imageTransferAuthAnswers, answers: answers})
}

func (state *State) submitImageTransferAuthPassphrase(target *imageTransferTarget) {
	if target == nil || target.status != imageTransferTargetAuth || len(target.authEditors) == 0 {
		return
	}
	state.answerImageTransferAuth(target, imageTransferAuthAnswer{
		kind: imageTransferAuthPassphrase, passphrase: target.authEditors[0].String(),
	})
}

func (state *State) cancelImageTransferTargetAuth(target *imageTransferTarget) {
	it := state.imageTransfer
	if it == nil || target == nil || imageTransferRunning(it) {
		return
	}
	state.releaseImageTransferTarget(target)
	target.status = imageTransferTargetError
	target.err = context.Canceled
	target.runtime, target.platform = 0, remotetools.EnginePlatform{}
	target.existing, target.repoTags, target.repoTag, target.repoID = nil, nil, nil, nil
	target.confirmedReplace = nil
	delete(it.selected, target)
	state.invalidateImageTransfer()
}

func (state *State) invalidateImageTransfer() {
	if state.remoteWindow != nil && state.remoteWindow.invalidate != nil {
		state.remoteWindow.invalidate()
		return
	}
	state.invalidateWindow()
}

// refreshImageTransferTargets keeps borrowed targets in step with their open
// sessions and notices a dialog-dialed target whose connection ended. Probes
// that were started in the background report through the window's post.
func (state *State) refreshImageTransferTargets(it *imageTransferState) {
	if it == nil || !it.open || imageTransferRunning(it) {
		return
	}
	if it.probeCtx == nil || it.probeCtx.Err() != nil {
		return
	}
	owner := imageTransferWorkbench(state)
	for _, target := range it.targets {
		if target.probedSession != 0 {
			live := owner.connectedSessionForHost(target.host, nil)
			if live == nil || live.conn == nil {
				state.releaseImageTransferTarget(target)
				target.status = imageTransferTargetError
				target.err = sshconn.ErrDisconnected
				target.runtime, target.platform = 0, remotetools.EnginePlatform{}
				target.existing, target.repoTags, target.repoTag, target.repoID = nil, nil, nil, nil
				target.confirmedReplace = nil
				continue
			}
			if live.ID != target.probedSession {
				state.launchImageTransferTargetProbe(owner, it, target, it.probeCtx, it.probeGen)
			}
			continue
		}
		if target.ownedConn && target.status == imageTransferTargetReady && target.conn != nil {
			phase := target.conn.Status().Phase
			if phase == sshconn.PhaseFailed || phase == sshconn.PhaseClosed {
				state.releaseImageTransferTarget(target)
				target.status = imageTransferTargetError
				target.err = sshconn.ErrDisconnected
			}
			continue
		}
		if target.status == imageTransferTargetError && !target.ownedConn && target.conn == nil {
			if live := owner.connectedSessionForHost(target.host, nil); live != nil && live.conn != nil {
				state.launchImageTransferTargetProbe(owner, it, target, it.probeCtx, it.probeGen)
			}
		}
	}
	for target := range it.selected {
		if target.status != imageTransferTargetReady || !state.imageTransferTargetConnected(target) ||
			!state.imageTransferTargetEligible(target) {
			delete(it.selected, target)
		}
	}
}

// imageTransferTargetIndexes lists the targets matching query, by their index
// in it.targets so the chosen target and the probe state keep pointing at the
// same host while the list is filtered.
func imageTransferTargetIndexes(it *imageTransferState, query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	indexes := make([]int, 0, len(it.targets))
	for index, target := range it.targets {
		if q == "" ||
			strings.Contains(strings.ToLower(target.host.Label), q) ||
			strings.Contains(strings.ToLower(target.host.Group), q) ||
			strings.Contains(strings.ToLower(target.host.Address), q) {
			indexes = append(indexes, index)
		}
	}
	return indexes
}

// imageTransferTargetVersionHint reports how another tag of the same repository
// on the target compares with the image being sent, when the exact reference is
// not already present.
func (state *State) imageTransferTargetVersionHint(target *imageTransferTarget, source *imageTransferSource) (string, gfx.Color, bool) {
	if target == nil || source == nil {
		return "", gfx.Color{}, false
	}
	m := state.messages.Tools
	rp := state.remoteColors()
	sourceTag := remotetools.ImageTag(source.key)
	sourceVersion, sourceOK := remotetools.ParseImageVersion(sourceTag)
	repoTag, repoID := target.repoTag[source.key], target.repoID[source.key]
	targetVersion, targetOK := remotetools.ParseImageVersion(repoTag)
	if !sourceOK || !targetOK || repoTag == "" {
		return "", gfx.Color{}, false
	}
	switch cmp := remotetools.CompareImageVersions(targetVersion, sourceVersion); {
	case cmp < 0:
		return fmt.Sprintf(m.RemoteImageTransferVersionLowerFmt, repoTag, sourceTag), rp.blue, true
	case cmp > 0:
		return fmt.Sprintf(m.RemoteImageTransferVersionHigherFmt, repoTag, sourceTag), rp.amber, true
	default:
		if repoID == "" {
			return "", gfx.Color{}, false
		}
		if imageTransferSameID(repoID, source.info.ID) {
			return fmt.Sprintf(m.RemoteImageTransferVersionSameIDTagFmt, repoTag, sourceTag), rp.green, true
		}
		return fmt.Sprintf(m.RemoteImageTransferVersionSameNumberFmt, repoTag, sourceTag), rp.amber, true
	}
}

// imageTransferTargetImageCheck is one source image's result on a target: its
// card line, whether it will be skipped, loaded or replace a conflicting tag,
// and whether that replacement has been confirmed for the exact target ID.
type imageTransferTargetImageCheck struct {
	ref        string
	compatible bool
	present    bool
	replace    bool
	existingID string
	confirmed  bool
	note       string
	color      gfx.Color
}

// imageTransferTargetImageChecks reports every ready source image's result on
// target. A batch target card shows all of them, so an early skip never hides
// a later tag conflict that still needs the user's replacement confirmation.
func (state *State) imageTransferTargetImageChecks(target *imageTransferTarget) []imageTransferTargetImageCheck {
	it := state.imageTransferState()
	m := state.messages.Tools
	if target == nil || target.status != imageTransferTargetReady || it == nil {
		return nil
	}
	rp := state.remoteColors()
	platform := imageTransferEngineText(target.platform)
	checks := make([]imageTransferTargetImageCheck, 0, len(it.images))
	for _, source := range it.images {
		if !source.infoReady || source.dangling {
			continue
		}
		check := imageTransferTargetImageCheck{ref: source.key}
		if !remotetools.PlatformMatches(source.info, target.platform) {
			check.note = fmt.Sprintf(m.RemoteImageTransferTargetImageIncompatibleFmt, source.key, imageTransferImageText(source.info), platform)
			check.color = rp.muted
			checks = append(checks, check)
			continue
		}
		check.compatible = true
		if existing, ok := target.existing[source.key]; ok && strings.TrimSpace(existing.ID) != "" {
			check.existingID = existing.ID
			if imageTransferSameID(existing.ID, source.info.ID) {
				check.present = true
				check.note = fmt.Sprintf(m.RemoteImageTransferTargetImagePresentFmt, source.key)
				check.color = rp.green
			} else {
				check.replace = true
				check.confirmed = target.confirmedReplace != nil &&
					imageTransferSameID(target.confirmedReplace[source.key], existing.ID)
				check.note = fmt.Sprintf(m.RemoteImageTransferTargetImageReplaceFmt, source.key)
				check.color = rp.amber
			}
		} else if hint, color, ok := state.imageTransferTargetVersionHint(target, source); ok {
			check.note = source.key + " · " + hint
			check.color = color
		} else {
			check.note = fmt.Sprintf(m.RemoteImageTransferTargetImageNewFmt, source.key)
			check.color = rp.muted
		}
		checks = append(checks, check)
	}
	return checks
}

// imageTransferUnconfirmedReplacements lists the source references that would
// overwrite a conflicting target tag without a matching replacement
// confirmation. Starting waits until every one is confirmed for its current ID.
func (state *State) imageTransferUnconfirmedReplacements(it *imageTransferState) []string {
	if it == nil {
		return nil
	}
	var refs []string
	seen := make(map[string]bool)
	for _, target := range it.targets {
		if !it.selected[target] || !state.imageTransferTargetEligible(target) ||
			!state.imageTransferTargetConnected(target) {
			continue
		}
		for _, source := range it.images {
			if source == nil || !source.infoReady || source.dangling ||
				!remotetools.PlatformMatches(source.info, target.platform) {
				continue
			}
			existing, ok := target.existing[source.key]
			if !ok || strings.TrimSpace(existing.ID) == "" || imageTransferSameID(existing.ID, source.info.ID) {
				continue
			}
			if target.confirmedReplace != nil && imageTransferSameID(target.confirmedReplace[source.key], existing.ID) {
				continue
			}
			if !seen[source.key] {
				seen[source.key] = true
				refs = append(refs, source.key)
			}
		}
	}
	return refs
}

// toggleImageTransferReplacement confirms or withdraws one replacement for the
// target image ID the card showed.
func (state *State) toggleImageTransferReplacement(target *imageTransferTarget, it *imageTransferState, ref, existingID string) {
	if target == nil || it == nil || state.imageTransfer != it || target.status != imageTransferTargetReady ||
		!state.imageTransferTargetConnected(target) {
		return
	}
	existing, ok := target.existing[ref]
	if !ok || !imageTransferSameID(existing.ID, existingID) {
		return
	}
	compatible := false
	for _, source := range it.images {
		if source != nil && source.key == ref && source.infoReady && !source.dangling &&
			remotetools.PlatformMatches(source.info, target.platform) {
			compatible = true
			break
		}
	}
	if !compatible {
		return
	}
	if target.confirmedReplace == nil {
		target.confirmedReplace = make(map[string]string)
	}
	if imageTransferSameID(target.confirmedReplace[ref], existingID) {
		delete(target.confirmedReplace, ref)
	} else {
		target.confirmedReplace[ref] = existingID
	}
	state.invalidateImageTransfer()
}

func (state *State) closeImageTransfer() {
	it := state.imageTransfer
	if it == nil {
		return
	}
	if imageTransferRunning(it) {
		return
	}
	it.open = false
	if it.probeCancel != nil {
		it.probeCancel()
		it.probeCancel = nil
	}
	for _, target := range it.targets {
		state.releaseImageTransferTarget(target)
	}
}

// shutdownImageTransfer ends any probes or stream when the surface owning this
// state goes away, so no transfer keeps running with no way to see or cancel it.
func (state *State) shutdownImageTransfer() {
	it := state.imageTransfer
	if it == nil {
		return
	}
	it.open = false
	if it.probeCancel != nil {
		it.probeCancel()
		it.probeCancel = nil
	}
	if it.job != nil && it.job.running() && it.job.cancel != nil {
		it.job.cancel()
	}
	if it.batch != nil && !it.batch.done {
		it.batch.canceled = true
		it.batch.done = true
	}
	for _, target := range it.targets {
		state.releaseImageTransferTarget(target)
	}
}

func (state *State) probeImageTransferSource(it *imageTransferState, gen uint32, ctx context.Context, runner remotetools.Runner, references []string) {
	probeCtx, cancel := context.WithTimeout(ctx, imageTransferProbeTimeout)
	resolved, runtime, resolveErr := remotetools.ResolveEngine(probeCtx, runner)
	cancel()
	if resolveErr == nil && !imageTransferRuntimeSupported(runtime) {
		resolveErr = errImageTransferRuntime
	}
	if resolveErr != nil {
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if current != it || current == nil || current.probeGen != gen || !current.open {
				return
			}
			for _, source := range current.images {
				source.infoReady = false
				source.infoErr = resolveErr
			}
			current.runtime = runtime
		})
		return
	}
	for _, reference := range references {
		if ctx.Err() != nil {
			return
		}
		infoCtx, infoCancel := context.WithTimeout(ctx, imageTransferProbeTimeout)
		info, err := remotetools.ReadImageInfo(infoCtx, resolved, runtime, reference)
		infoCancel()
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if current != it || current == nil || current.probeGen != gen || !current.open {
				return
			}
			current.runtime = runtime
			for _, source := range current.images {
				if source.key != reference {
					continue
				}
				source.infoReady = err == nil
				source.info = info
				source.infoErr = err
			}
		})
	}
}

type imageTransferTargetProbeResult struct {
	runtime  remotetools.Runtime
	platform remotetools.EnginePlatform
	existing map[string]remotetools.ImageInfo
	repoTags map[string][]string
	repoTag  map[string]string
	repoID   map[string]string
	err      error
}

func probeImageTransferTargetEngine(ctx context.Context, host Host, conn Connection, references []string) imageTransferTargetProbeResult {
	runner := remotetools.ForContainerTool(conn, host.System.String(), host.ContainerTool)
	resolved, runtime, err := remotetools.ResolveEngine(ctx, runner)
	if err != nil {
		return imageTransferTargetProbeResult{err: err}
	}
	if !imageTransferRuntimeSupported(runtime) {
		return imageTransferTargetProbeResult{runtime: runtime, err: errImageTransferRuntime}
	}
	platform, err := remotetools.ReadEnginePlatform(ctx, resolved, runtime)
	if err != nil {
		return imageTransferTargetProbeResult{runtime: runtime, err: err}
	}
	result := imageTransferTargetProbeResult{
		runtime: runtime, platform: platform,
		existing: make(map[string]remotetools.ImageInfo),
		repoTags: make(map[string][]string),
		repoTag:  make(map[string]string),
		repoID:   make(map[string]string),
	}
	type repoBest struct {
		tag string
		id  string
	}
	bestByRepo := make(map[string]repoBest)
	for _, reference := range references {
		if existing, inspectErr := remotetools.ReadImageInfo(ctx, resolved, runtime, reference); inspectErr == nil {
			result.existing[reference] = existing
		}
		tags, tagsErr := remotetools.ReadRepositoryTags(ctx, resolved, runtime, reference)
		if tagsErr != nil {
			continue
		}
		result.repoTags[reference] = tags
		repository := remotetools.ImageRepository(reference)
		if repository == "" {
			continue
		}
		best, cached := bestByRepo[repository]
		if !cached {
			var bestTag string
			var bestVersion [4]int
			found := false
			for _, tag := range tags {
				version, ok := remotetools.ParseImageVersion(tag)
				if !ok {
					continue
				}
				if !found || remotetools.CompareImageVersions(version, bestVersion) > 0 {
					bestTag, bestVersion, found = tag, version, true
				}
			}
			if found {
				best.tag = bestTag
				if info, candidateErr := remotetools.ReadImageInfo(ctx, resolved, runtime, repository+":"+bestTag); candidateErr == nil {
					best.id = info.ID
				}
			}
			bestByRepo[repository] = best
		}
		result.repoTag[reference] = best.tag
		result.repoID[reference] = best.id
	}
	return result
}

func (state *State) queryImageTransferTarget(ctx context.Context, sem chan struct{}, host Host, conn Connection, references []string) (imageTransferTargetProbeResult, bool) {
	if sem != nil {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return imageTransferTargetProbeResult{}, false
		}
		defer func() { <-sem }()
	}
	probeCtx, cancel := context.WithTimeout(ctx, imageTransferProbeTimeout)
	defer cancel()
	return probeImageTransferTargetEngine(probeCtx, host, conn, references), true
}

func imageTransferTargetUpdateCurrent(current *imageTransferState, it *imageTransferState, gen uint32, target *imageTransferTarget, probeID uint32) bool {
	return current != nil && current == it && current.open && current.probeGen == gen &&
		target != nil && target.probeID == probeID
}

func (state *State) probeImageTransferTarget(it *imageTransferState, gen uint32, target *imageTransferTarget, probeID uint32, host Host, conn Connection, references []string, ctx context.Context, sem chan struct{}) {
	go func() {
		result, ok := state.queryImageTransferTarget(ctx, sem, host, conn, references)
		if !ok {
			return
		}
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if !imageTransferTargetUpdateCurrent(current, it, gen, target, probeID) {
				return
			}
			target.runtime, target.platform, target.err = result.runtime, result.platform, result.err
			target.existing, target.repoTags = result.existing, result.repoTags
			target.repoTag, target.repoID = result.repoTag, result.repoID
			target.confirmedReplace = nil
			if result.err != nil {
				target.status = imageTransferTargetError
			} else {
				target.status = imageTransferTargetReady
			}
		})
	}()
}

func waitImageTransferAuthReply(ctx context.Context, reply <-chan imageTransferAuthAnswer) (imageTransferAuthAnswer, bool) {
	select {
	case answer := <-reply:
		return answer, true
	case <-ctx.Done():
		return imageTransferAuthAnswer{}, false
	}
}

// imageTransferCredential is one saved answer resolved on the window thread.
// reusable is true only for a static saved password that carries no one-time
// factor, so a later auxiliary transport may replay it.
type imageTransferCredential struct {
	value    string
	reusable bool
}

// imageTransferResolveOnWindowThread runs credential resolution on the window
// thread that owns the target's vault and host catalog, exactly as the session
// login's autofill does. The dial goroutine never reads that mutable state.
func (state *State) imageTransferResolveOnWindowThread(ctx context.Context, resolve func(*State) (imageTransferCredential, bool)) (imageTransferCredential, bool) {
	type outcome struct {
		credential imageTransferCredential
		ok         bool
	}
	done := make(chan outcome, 1)
	if !state.postRemoteToolsUpdate(func(s *State) {
		credential, ok := resolve(imageTransferWorkbench(s))
		done <- outcome{credential: credential, ok: ok}
	}) {
		return imageTransferCredential{}, false
	}
	select {
	case result := <-done:
		return result.credential, result.ok
	case <-ctx.Done():
		return imageTransferCredential{}, false
	}
}

// imageTransferSavedPassword resolves the first plain password question from
// the host's saved password or shared credential, including a saved TOTP when
// the host appends one. It runs on the window thread. A refused or multi-factor
// prompt is left to the user, and a password-plus-TOTP answer is never reusable.
func (state *State) imageTransferSavedPassword(host Host, status sshconn.Status) (imageTransferCredential, bool) {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() || !vaultFile.KeyLoaded() ||
		status.Attempt > 1 || status.Round > 1 {
		return imageTransferCredential{}, false
	}
	totpName := state.hostCatalog.passwordTOTPSecret(host, status.Endpoint, status.EndpointRole)
	if !isPasswordQuestion(status.Questions, totpName != "") {
		return imageTransferCredential{}, false
	}
	name := state.hostCatalog.passwordSecret(host, status.Endpoint, status.EndpointRole)
	if name == "" {
		return imageTransferCredential{}, false
	}
	saved, found, err := vaultFile.GetIfKeyLoaded(name)
	if err != nil || !found || saved == "" {
		return imageTransferCredential{}, false
	}
	value, ok := state.passwordWithTOTP(saved, totpName)
	if !ok {
		return imageTransferCredential{}, false
	}
	// Share the session login's reusability rule: only a plain saved password
	// with no appended or combined one-time code may be replayed.
	reusable := reusablePasswordAnswer(status.Questions, totpName)
	return imageTransferCredential{value: value, reusable: reusable}, true
}

// imageTransferSavedPassphrase resolves the first passphrase question from a
// saved key passphrase on the window thread.
func (state *State) imageTransferSavedPassphrase(status sshconn.Status) (imageTransferCredential, bool) {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() || !vaultFile.KeyLoaded() ||
		status.Attempt > 1 || status.IdentityPath == "" {
		return imageTransferCredential{}, false
	}
	saved, found, err := vaultFile.GetIfKeyLoaded(passphraseSecretName(status.IdentityPath))
	if err != nil || !found || saved == "" {
		return imageTransferCredential{}, false
	}
	return imageTransferCredential{value: saved}, true
}

// connectImageTransferTarget drives a background target connection through its
// login prompts: host-key, password/multi-factor and key-passphrase prompts are
// shown inline in the transfer dialog and answered through reply. A successful
// connection is kept for probing and the transfer; on any failure it is closed.
func (state *State) connectImageTransferTarget(it *imageTransferState, gen uint32, target *imageTransferTarget, probeID uint32, host Host, conn Connection, references []string, reply chan imageTransferAuthAnswer, ctx context.Context, sem chan struct{}) {
	keep := false
	defer func() {
		if !keep {
			conn.Cancel()
		}
	}()
	var answeredPrompt uint64
	securityShown := false
	ticker := time.NewTicker(40 * time.Millisecond) //appaudit:allow polls the SSH connection state of a background target dial until this dialog's probe ends
	defer ticker.Stop()
	postAuth := func(status sshconn.Status, security bool) {
		questions := append([]sshconn.Question(nil), status.Questions...)
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if !imageTransferTargetUpdateCurrent(current, it, gen, target, probeID) {
				return
			}
			target.status = imageTransferTargetAuth
			target.authKey = status.Prompt
			target.authPhase = status.Phase
			target.authQuestions = questions
			target.authIdentity = status.IdentityPath
			target.authHostKey = status.HostKey
			target.authSecurityKey = security
			target.authFields = nil
			target.authEditors = nil
		})
	}
	postProbing := func() {
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if !imageTransferTargetUpdateCurrent(current, it, gen, target, probeID) {
				return
			}
			if target.status == imageTransferTargetAuth {
				target.status = imageTransferTargetProbing
				clearImageTransferAuth(target)
			}
		})
	}
	postError := func(err error) {
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if !imageTransferTargetUpdateCurrent(current, it, gen, target, probeID) {
				return
			}
			target.status = imageTransferTargetError
			target.err = err
			target.conn = nil
			target.ownedConn = false
			target.probeStop = nil
			target.authReply = nil
			target.existing, target.repoTags, target.repoTag, target.repoID = nil, nil, nil, nil
			target.confirmedReplace = nil
			clearImageTransferAuth(target)
		})
	}
	for {
		if ctx.Err() != nil {
			return
		}
		status := conn.Status()
		if status.SecurityKey {
			if !securityShown {
				securityShown = true
				postAuth(status, true)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			continue
		}
		if securityShown {
			securityShown = false
			postProbing()
		}
		switch status.Phase {
		case sshconn.PhaseConnected:
			result, ok := state.queryImageTransferTarget(ctx, sem, host, conn, references)
			if !ok {
				return
			}
			if result.err != nil {
				postError(result.err)
				return
			}
			keep = true
			state.postRemoteToolsUpdate(func(s *State) {
				current := s.imageTransfer
				if !imageTransferTargetUpdateCurrent(current, it, gen, target, probeID) {
					conn.Cancel()
					return
				}
				target.runtime, target.platform, target.err = result.runtime, result.platform, nil
				target.existing, target.repoTags = result.existing, result.repoTags
				target.repoTag, target.repoID = result.repoTag, result.repoID
				target.confirmedReplace = nil
				target.status = imageTransferTargetReady
				target.conn = conn
				target.ownedConn = true
				target.probeStop = nil
				target.authReply = nil
				clearImageTransferAuth(target)
			})
			return
		case sshconn.PhaseFailed, sshconn.PhaseClosed:
			if ctx.Err() != nil {
				return
			}
			err := status.Err
			if err == nil {
				err = sshconn.ErrDisconnected
			}
			postError(err)
			return
		case sshconn.PhaseHostKeyPrompt:
			if status.Prompt != answeredPrompt {
				postAuth(status, false)
				answer, ok := waitImageTransferAuthReply(ctx, reply)
				if !ok {
					return
				}
				answeredPrompt = status.Prompt
				switch answer.kind {
				case imageTransferAuthTrust:
					conn.TrustHostKey(true)
				case imageTransferAuthReject:
					conn.RejectHostKey()
				default:
					return
				}
				postProbing()
			}
		case sshconn.PhasePasswordPrompt:
			if status.Prompt != answeredPrompt {
				answeredPrompt = status.Prompt
				snapshot := status
				snapshot.Questions = append([]sshconn.Question(nil), status.Questions...)
				if credential, ok := state.imageTransferResolveOnWindowThread(ctx, func(owner *State) (imageTransferCredential, bool) {
					return owner.imageTransferSavedPassword(host, snapshot)
				}); ok {
					if credential.reusable {
						submitReusablePassword(conn, credential.value)
					} else {
						conn.SubmitPassword(credential.value)
					}
					break
				} else if ctx.Err() != nil {
					return
				}
				postAuth(status, false)
				answer, ok := waitImageTransferAuthReply(ctx, reply)
				if !ok {
					return
				}
				if answer.kind != imageTransferAuthAnswers {
					return
				}
				conn.SubmitAnswers(answer.answers)
				postProbing()
			}
		case sshconn.PhaseKeyPassphrasePrompt:
			if status.Prompt != answeredPrompt {
				answeredPrompt = status.Prompt
				snapshot := status
				if credential, ok := state.imageTransferResolveOnWindowThread(ctx, func(owner *State) (imageTransferCredential, bool) {
					return owner.imageTransferSavedPassphrase(snapshot)
				}); ok {
					conn.SubmitKeyPassphrase(credential.value)
					break
				} else if ctx.Err() != nil {
					return
				}
				postAuth(status, false)
				answer, ok := waitImageTransferAuthReply(ctx, reply)
				if !ok {
					return
				}
				if answer.kind != imageTransferAuthPassphrase {
					return
				}
				conn.SubmitKeyPassphrase(answer.passphrase)
				postProbing()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func waitImageTransferConnection(ctx context.Context, conn Connection, timeout time.Duration) error {
	if conn == nil {
		return errImageTransferUnsupportedConn
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond) //appaudit:allow bounded wait for an established transport to become usable before a transfer starts
	defer ticker.Stop()
	for {
		status := conn.Status()
		switch status.Phase {
		case sshconn.PhaseConnected:
			return nil
		case sshconn.PhaseFailed, sshconn.PhaseClosed:
			if status.Err != nil {
				return status.Err
			}
			return sshconn.ErrDisconnected
		case sshconn.PhaseHostKeyPrompt, sshconn.PhaseKeyPassphrasePrompt, sshconn.PhasePasswordPrompt:
			return errImageTransferInteractive
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return context.DeadlineExceeded
		case <-ticker.C:
		}
	}
}

func (state *State) imageTransferPlannedTasks(it *imageTransferState) []imageTransferTask {
	if it == nil {
		return nil
	}
	tasks := make([]imageTransferTask, 0)
	for _, target := range it.targets {
		if !it.selected[target] || !state.imageTransferTargetConnected(target) ||
			!state.imageTransferTargetEligible(target) {
			continue
		}
		for _, source := range it.images {
			if !source.infoReady || source.dangling || !remotetools.PlatformMatches(source.info, target.platform) {
				continue
			}
			task := imageTransferTask{imageRef: source.key, expected: source.info, target: target}
			if existing, ok := target.existing[source.key]; ok && strings.TrimSpace(existing.ID) != "" &&
				!imageTransferSameID(existing.ID, source.info.ID) &&
				target.confirmedReplace != nil && imageTransferSameID(target.confirmedReplace[source.key], existing.ID) {
				task.confirmedReplaceID = existing.ID
			}
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func (state *State) imageTransferCanStart(it *imageTransferState) bool {
	if it == nil || it.batch != nil {
		return false
	}
	session, ok := state.remoteSession()
	if !ok || session.conn == nil || session.ID != it.sourceSessionID || session.sudoCommands {
		return false
	}
	if len(state.imageTransferUnconfirmedReplacements(it)) > 0 {
		return false
	}
	return len(state.imageTransferPlannedTasks(it)) > 0
}

func (state *State) failImageTransferBeforeStart(it *imageTransferState, err error) {
	it.batch = nil
	it.job = &imageTransferJob{
		stage: imageTransferStageFailed, failed: true, finished: true, err: err,
		imageRef: it.images[0].key, started: time.Now(), elapsed: 0,
	}
	state.invalidateImageTransfer()
}

func (state *State) startImageTransfer() {
	it := state.imageTransfer
	if it == nil || !it.open || imageTransferRunning(it) {
		return
	}
	if len(it.images) == 0 {
		return
	}
	var firstErr error
	ready := false
	for _, source := range it.images {
		if source.infoReady {
			ready = true
			break
		}
		if firstErr == nil && source.infoErr != nil {
			firstErr = source.infoErr
		}
	}
	if !ready {
		if firstErr != nil {
			state.failImageTransferBeforeStart(it, firstErr)
		}
		return
	}
	selectedTargets, connectedTargets := 0, 0
	for _, target := range it.targets {
		if it.selected[target] && state.imageTransferTargetEligible(target) {
			selectedTargets++
			if state.imageTransferTargetConnected(target) {
				connectedTargets++
			}
		}
	}
	if selectedTargets == 0 {
		state.failImageTransferBeforeStart(it, errImageTransferNoTarget)
		return
	}
	if connectedTargets == 0 {
		state.failImageTransferBeforeStart(it, sshconn.ErrDisconnected)
		return
	}
	session, ok := state.remoteSession()
	if !ok || session.conn == nil || session.ID != it.sourceSessionID {
		state.failImageTransferBeforeStart(it, sshconn.ErrDisconnected)
		return
	}
	if session.sudoCommands {
		state.failImageTransferBeforeStart(it, errImageTransferUnsupportedConn)
		return
	}
	if len(state.imageTransferUnconfirmedReplacements(it)) > 0 {
		state.failImageTransferBeforeStart(it, errImageTransferReplaceNeeded)
		return
	}
	tasks := state.imageTransferPlannedTasks(it)
	if len(tasks) == 0 {
		state.failImageTransferBeforeStart(it, errImageTransferMismatch)
		return
	}
	if it.probeCancel != nil {
		it.probeCancel()
		it.probeCancel = nil
	}
	batch := &imageTransferBatch{tasks: tasks, current: -1}
	it.batch = batch
	it.job = nil
	state.startImageTransferTask(it, batch)
}

func (state *State) startImageTransferTask(it *imageTransferState, batch *imageTransferBatch) {
	if it == nil || batch == nil || it.batch != batch || batch.done {
		return
	}
	index := len(batch.results)
	if index >= len(batch.tasks) {
		batch.current = -1
		batch.done = true
		state.invalidateImageTransfer()
		return
	}
	task := batch.tasks[index]
	batch.current = index
	ctx, cancel := context.WithCancel(context.Background())
	job := &imageTransferJob{
		cancel: cancel, stage: imageTransferStagePreparing, total: task.expected.Size,
		started: time.Now(), imageRef: task.imageRef, target: imageTransferHostLabel(task.target.host),
		targetHost: task.target.host,
	}
	it.job = job
	finishFailed := func(err error) {
		cancel()
		job.mu.Lock()
		job.stage, job.err, job.failed, job.finished = imageTransferStageFailed, err, true, true
		job.elapsed = time.Since(job.started)
		job.mu.Unlock()
		state.completeImageTransferTask(it, batch, job)
	}
	session, ok := state.remoteSession()
	if !ok || session.conn == nil || session.ID != it.sourceSessionID {
		finishFailed(sshconn.ErrDisconnected)
		return
	}
	if session.sudoCommands {
		finishFailed(errImageTransferUnsupportedConn)
		return
	}
	if task.target == nil || !state.imageTransferTargetConnected(task.target) {
		finishFailed(sshconn.ErrDisconnected)
		return
	}
	params := imageTransferJobParams{
		sourceConn: session.conn, sourceSystem: commandSystem(session).String(),
		sourceTool: session.host.ContainerTool, targetHost: task.target.host,
		targetConn: task.target.conn, imageRef: task.imageRef, expected: task.expected,
		confirmedReplaceID: task.confirmedReplaceID,
	}
	if state.remote.mode == remoteModeContainers {
		params.sourceContext = state.remote.dockerContext
	}
	go func() {
		defer cancel()
		state.runImageTransferJob(ctx, job, params)
	}()
}

func (state *State) completeImageTransferTask(it *imageTransferState, batch *imageTransferBatch, job *imageTransferJob) {
	if it == nil || batch == nil || it.batch != batch || batch.done || len(batch.results) >= len(batch.tasks) {
		return
	}
	task := batch.tasks[len(batch.results)]
	snapshot := job.snapshot()
	result := imageTransferTaskResult{
		task: task, stage: snapshot.stage, bytes: snapshot.bytes, total: snapshot.total,
		elapsed: snapshot.elapsed, err: snapshot.err, canceled: snapshot.canceled, failed: snapshot.failed,
	}
	batch.results = append(batch.results, result)
	batch.current = -1
	state.recordImageTransferTask(it, result)
	if snapshot.canceled {
		batch.canceled = true
	}
	if batch.canceled {
		for len(batch.results) < len(batch.tasks) {
			remaining := batch.tasks[len(batch.results)]
			batch.results = append(batch.results, imageTransferTaskResult{
				task: remaining, stage: imageTransferStageCanceled, canceled: true,
			})
		}
		batch.done = true
		state.invalidateImageTransfer()
		return
	}
	if len(batch.results) < len(batch.tasks) {
		state.startImageTransferTask(it, batch)
		state.invalidateImageTransfer()
		return
	}
	batch.done = true
	state.invalidateImageTransfer()
}

func (state *State) recordImageTransferTask(it *imageTransferState, result imageTransferTaskResult) {
	status := "done"
	switch {
	case result.canceled || result.stage == imageTransferStageCanceled:
		status = "canceled"
	case result.failed || result.stage == imageTransferStageFailed:
		status = "failed"
	case result.stage == imageTransferStagePresent:
		status = "present"
	}
	record := savedImageTransferRecord{
		Time: time.Now(), Source: it.sourceLabel, Target: imageTransferHostLabel(result.task.target.host),
		Image: result.task.imageRef, Status: status, Bytes: result.bytes,
		DurationMS: result.elapsed.Milliseconds(),
	}
	if result.err != nil {
		record.Error = state.imageTransferErrorText(result.err)
	}
	owner := imageTransferWorkbench(state)
	owner.imageTransferHistory = appendImageTransferRecord(owner.imageTransferHistory, record)
	owner.save()
}

func (state *State) cancelImageTransfer() {
	it := state.imageTransfer
	if it == nil {
		return
	}
	if it.batch != nil && !it.batch.done {
		it.batch.canceled = true
		if it.job != nil && it.job.cancel != nil {
			it.job.cancel()
		}
		return
	}
	if it.job != nil && it.job.cancel != nil {
		it.job.cancel()
	}
}

func (state *State) retryImageTransfer() {
	it := state.imageTransfer
	if it == nil || it.batch == nil || !it.batch.done {
		return
	}
	// A replacement refused because the target tag changed needs a fresh probe
	// and confirmation; retrying the stored task would reuse the stale ID and
	// fail again. Returning to target selection lets the user confirm the new tag.
	for _, result := range it.batch.results {
		if errors.Is(result.err, errImageTransferReplaceChanged) {
			it.batch = nil
			it.job = nil
			_ = imageTransferWorkbench(state).loadVaultIdentities()
			state.startImageTransferProbes(it)
			state.invalidateImageTransfer()
			return
		}
	}
	tasks := make([]imageTransferTask, 0)
	for _, result := range it.batch.results {
		if result.failed || result.canceled ||
			result.stage == imageTransferStageFailed || result.stage == imageTransferStageCanceled {
			tasks = append(tasks, result.task)
		}
	}
	if len(tasks) == 0 {
		return
	}
	batch := &imageTransferBatch{tasks: tasks, current: -1}
	it.batch = batch
	it.job = nil
	state.startImageTransferTask(it, batch)
	state.invalidateImageTransfer()
}

func (state *State) runImageTransferJob(ctx context.Context, job *imageTransferJob, params imageTransferJobParams) {
	finish := func(stage imageTransferStage, err error, canceled, failed bool) {
		job.mu.Lock()
		job.stage, job.err, job.canceled, job.failed, job.finished = stage, err, canceled, failed, true
		job.elapsed = time.Since(job.started)
		job.mu.Unlock()
		state.postRemoteToolsUpdate(func(s *State) {
			current := s.imageTransfer
			if current == nil || !current.open || current.batch == nil || current.batch.done || current.job != job {
				return
			}
			s.completeImageTransferTask(current, current.batch, job)
		})
	}
	setStage := func(stage imageTransferStage) {
		job.mu.Lock()
		job.stage = stage
		job.mu.Unlock()
		state.postRemoteToolsUpdate(func(*State) {})
	}
	finishWithError := func(err error) {
		switch {
		case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
			finish(imageTransferStageCanceled, nil, true, false)
		default:
			finish(imageTransferStageFailed, err, false, true)
		}
	}
	canceledByUser := func() bool { return errors.Is(ctx.Err(), context.Canceled) }

	sourceRunner := remotetools.ForContainerTool(params.sourceConn, params.sourceSystem, params.sourceTool)
	if params.sourceContext != "" {
		sourceRunner = remotetools.ForContext(sourceRunner, params.sourceContext)
	}
	resolvedSource, sourceRuntime, err := remotetools.ResolveEngine(ctx, sourceRunner)
	if err != nil {
		finishWithError(err)
		return
	}
	if !imageTransferRuntimeSupported(sourceRuntime) {
		finishWithError(errImageTransferRuntime)
		return
	}
	info, err := remotetools.ReadImageInfo(ctx, resolvedSource, sourceRuntime, params.imageRef)
	if err != nil {
		finishWithError(err)
		return
	}
	if params.expected.ID != "" && !imageTransferSameID(params.expected.ID, info.ID) {
		finishWithError(errImageTransferChanged)
		return
	}
	job.mu.Lock()
	job.total = info.Size
	job.mu.Unlock()

	conn := params.targetConn
	if conn == nil {
		finishWithError(sshconn.ErrDisconnected)
		return
	}
	if err := waitImageTransferConnection(ctx, conn, imageTransferConnectTimeout); err != nil {
		finishWithError(err)
		return
	}
	targetRunner := remotetools.ForContainerTool(conn, params.targetHost.System.String(), params.targetHost.ContainerTool)
	resolvedTarget, targetRuntime, err := remotetools.ResolveEngine(ctx, targetRunner)
	if err != nil {
		finishWithError(err)
		return
	}
	if !imageTransferRuntimeSupported(targetRuntime) {
		finishWithError(errImageTransferRuntime)
		return
	}
	targetPlatform, err := remotetools.ReadEnginePlatform(ctx, resolvedTarget, targetRuntime)
	if err != nil {
		finishWithError(err)
		return
	}
	if !remotetools.PlatformMatches(info, targetPlatform) {
		finishWithError(errImageTransferMismatch)
		return
	}
	// Recheck the target immediately before loading. A target that already
	// resolves this reference to the same image needs no stream; skip it. A
	// different image under the reference may be overwritten only when its exact
	// ID is the replacement the user confirmed; a tag that appeared or changed
	// since the probe must be confirmed again rather than silently overwritten.
	// Only an explicit "image not found" answer may be treated as an absent tag;
	// any other inspect failure aborts rather than risking an unchecked overwrite.
	existing, inspectErr := remotetools.ReadImageInfo(ctx, resolvedTarget, targetRuntime, params.imageRef)
	if inspectErr != nil && !remotetools.IsImageNotFound(inspectErr) {
		finishWithError(inspectErr)
		return
	}
	if inspectErr == nil {
		if imageTransferSameID(existing.ID, info.ID) {
			job.mu.Lock()
			job.bytes = info.Size
			job.speed = 0
			job.mu.Unlock()
			finish(imageTransferStagePresent, nil, false, false)
			return
		}
		if params.confirmedReplaceID == "" || !imageTransferSameID(params.confirmedReplaceID, existing.ID) {
			finishWithError(errImageTransferReplaceChanged)
			return
		}
	}

	saveCmd, ok := remotetools.SaveStreamCommand(sourceRuntime, params.imageRef)
	if !ok {
		finishWithError(errImageTransferUnsupportedConn)
		return
	}
	saveCmd = remotetools.CommandWithContext(sourceRuntime, saveCmd, params.sourceContext)
	loadCmd, ok := remotetools.LoadCommand(targetRuntime)
	if !ok {
		finishWithError(errImageTransferRuntime)
		return
	}
	sourcePipe, ok := params.sourceConn.(imageStreamConnection)
	if !ok {
		finishWithError(errImageTransferUnsupportedConn)
		return
	}
	targetPipe, ok := conn.(imageStreamConnection)
	if !ok {
		finishWithError(errImageTransferUnsupportedConn)
		return
	}

	setStage(imageTransferStageStreaming)
	var progressMu sync.Mutex
	lastPaint := time.Time{}
	var lastBytes int64
	var lastSample time.Time
	onProgress := func(delivered int64) {
		now := time.Now()
		progressMu.Lock()
		defer progressMu.Unlock()
		job.mu.Lock()
		job.bytes = delivered
		if !lastSample.IsZero() {
			deltaT := now.Sub(lastSample).Seconds()
			if deltaT > 0 {
				speed := int64(float64(delivered-lastBytes) / deltaT)
				if speed < 0 {
					speed = 0
				}
				job.speed = speed
			}
		}
		job.elapsed = now.Sub(job.started)
		job.mu.Unlock()
		lastBytes, lastSample = delivered, now
		if lastPaint.IsZero() || now.Sub(lastPaint) >= imageTransferPaintInterval {
			lastPaint = now
			state.postRemoteToolsUpdate(func(*State) {})
		}
	}
	_, err = streamImage(ctx, sourcePipe, saveCmd, targetPipe, loadCmd, imageStreamOptions{
		stall: imageTransferStallTimeout, onProgress: onProgress,
	})
	if err != nil {
		if canceledByUser() {
			finish(imageTransferStageCanceled, nil, true, false)
			return
		}
		finishWithError(err)
		return
	}
	setStage(imageTransferStageVerifying)
	if _, err := remotetools.VerifyLoadedImage(ctx, resolvedTarget, targetRuntime, params.imageRef, info); err != nil {
		if canceledByUser() {
			finish(imageTransferStageCanceled, nil, true, false)
			return
		}
		finishWithError(err)
		return
	}
	job.mu.Lock()
	job.bytes = info.Size
	job.speed = 0
	job.mu.Unlock()
	finish(imageTransferStageDone, nil, false, false)
}
