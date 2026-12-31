package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"motty/internal/adb"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
)

// adbLogcatConnection is the optional Connection capability implemented by
// adbConn (and test doubles) to stream, clear, and resolve processes for
// Android logcat.
type adbLogcatConnection interface {
	StreamLogcat(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error
	ClearLogcat(ctx context.Context, buffer adb.LogcatBuffer) error
	ResolvePackagePIDs(ctx context.Context, pkg string) ([]int, error)
}

// adbLogcatProcessLister is an optional extension of adbLogcatConnection that
// lists running processes on the device for the process filter picker.
type adbLogcatProcessLister interface {
	ListProcesses(ctx context.Context) ([]adb.LogcatProcess, error)
}

const logcatRetrackInterval = 1500 * time.Millisecond

// logcatLevel orders Android logcat severities from Verbose to Fatal.
type logcatLevel uint8

const (
	logcatLevelVerbose logcatLevel = iota
	logcatLevelDebug
	logcatLevelInfo
	logcatLevelWarn
	logcatLevelError
	logcatLevelFatal
)

var (
	logcatLevelChoices = []logcatLevel{
		logcatLevelVerbose,
		logcatLevelDebug,
		logcatLevelInfo,
		logcatLevelWarn,
		logcatLevelError,
		logcatLevelFatal,
	}
	logcatBufferChoices = []adb.LogcatBuffer{
		adb.LogcatBufferDefault,
		adb.LogcatBufferMain,
		adb.LogcatBufferSystem,
		adb.LogcatBufferCrash,
	}
)

func (level logcatLevel) code() byte {
	switch level {
	case logcatLevelVerbose:
		return 'V'
	case logcatLevelDebug:
		return 'D'
	case logcatLevelInfo:
		return 'I'
	case logcatLevelWarn:
		return 'W'
	case logcatLevelError:
		return 'E'
	case logcatLevelFatal:
		return 'F'
	default:
		return 'V'
	}
}

func parseLogcatLevelChar(ch byte) (level logcatLevel, silent, ok bool) {
	switch ch {
	case 'v', 'V':
		return logcatLevelVerbose, false, true
	case 'd', 'D':
		return logcatLevelDebug, false, true
	case 'i', 'I':
		return logcatLevelInfo, false, true
	case 'w', 'W':
		return logcatLevelWarn, false, true
	case 'e', 'E':
		return logcatLevelError, false, true
	case 'f', 'F', 'a', 'A':
		return logcatLevelFatal, false, true
	case 's', 'S':
		return logcatLevelFatal, true, true
	default:
		return logcatLevelVerbose, false, false
	}
}

// logcatLineMeta holds the structured fields parsed from one logcat line.
// Continuation lines emitted without a threadtime prefix inherit the previous
// entry's pid, tid, level, and tag so stack traces stay grouped under filters.
type logcatLineMeta struct {
	pid       int
	tid       int
	targetPID int
	level     logcatLevel
	tag       string
	message   string
	parsed    bool
	banner    bool
	critical  bool
}

// parseLogcatThreadtime parses one `adb logcat -v threadtime` line without
// regular expressions. Standard lines look like:
//
//	12-24 20:45:01.123  1234  5678 E AndroidRuntime: FATAL EXCEPTION: main
//	2026-12-24 20:45:01.123456 1234 5678 F DEBUG   : *** *** ***
func parseLogcatThreadtime(line string) (logcatLineMeta, bool) {
	if strings.HasPrefix(line, "--------- beginning of ") {
		return logcatLineMeta{banner: true}, false
	}
	rest := strings.TrimLeft(line, " ")
	date, rest, ok := cutSpaceField(rest)
	if !ok || !isLogcatDate(date) {
		return logcatLineMeta{}, false
	}
	clock, rest, ok := cutSpaceField(rest)
	if !ok || !isLogcatTime(clock) {
		return logcatLineMeta{}, false
	}
	pidText, rest, ok := cutSpaceField(rest)
	if !ok {
		return logcatLineMeta{}, false
	}
	pid, err := strconv.Atoi(pidText)
	if err != nil || pid < 0 {
		return logcatLineMeta{}, false
	}
	tidText, rest, ok := cutSpaceField(rest)
	if !ok {
		return logcatLineMeta{}, false
	}
	tid, err := strconv.Atoi(tidText)
	if err != nil || tid < 0 {
		return logcatLineMeta{}, false
	}
	levelText, rest, ok := cutSpaceField(rest)
	if !ok || len(levelText) != 1 {
		return logcatLineMeta{}, false
	}
	level, silent, validLevel := parseLogcatLevelChar(levelText[0])
	if !validLevel || silent {
		return logcatLineMeta{}, false
	}
	var tag, message string
	if sep := strings.Index(rest, ": "); sep >= 0 {
		tag = strings.TrimSpace(rest[:sep])
		message = rest[sep+2:]
	} else if strings.HasSuffix(rest, ":") {
		tag = strings.TrimSpace(rest[:len(rest)-1])
	} else if sep := strings.IndexByte(rest, ':'); sep >= 0 {
		tag = strings.TrimSpace(rest[:sep])
		message = rest[sep+1:]
	} else {
		tag = strings.TrimSpace(rest)
	}
	meta := logcatLineMeta{
		pid:       pid,
		tid:       tid,
		targetPID: logcatTombstonePID(tag, message),
		level:     level,
		tag:       tag,
		message:   message,
		parsed:    true,
	}
	meta.critical = isLogcatCriticalLine(line, meta)
	return meta, true
}

// logcatTombstonePID extracts the crashing process PID from a native crash
// tombstone header (`pid: 1234, tid: 1234, name: ... >>> pkg <<<`), whose log
// entry PID belongs to crash_dump/debuggerd instead.
func logcatTombstonePID(tag, message string) int {
	if !strings.EqualFold(tag, "DEBUG") || !strings.Contains(message, ">>>") {
		return 0
	}
	index := strings.Index(message, "pid: ")
	if index < 0 {
		return 0
	}
	rest := message[index+len("pid: "):]
	if end := strings.IndexAny(rest, ", "); end >= 0 {
		rest = rest[:end]
	}
	pid, err := strconv.Atoi(rest)
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func cutSpaceField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " ")
	if s == "" {
		return "", "", false
	}
	i := strings.IndexByte(s, ' ')
	if i < 0 {
		return s, "", true
	}
	return s[:i], strings.TrimLeft(s[i+1:], " "), true
}

func isLogcatDate(s string) bool {
	switch len(s) {
	case 5: // MM-DD
		return isASCIIUint(s[0:2]) && s[2] == '-' && isASCIIUint(s[3:5])
	case 10: // YYYY-MM-DD
		return isASCIIUint(s[0:4]) && s[4] == '-' && isASCIIUint(s[5:7]) && s[7] == '-' && isASCIIUint(s[8:10])
	default:
		return false
	}
}

func isLogcatTime(s string) bool {
	// HH:MM:SS.mmm or HH:MM:SS.mmmmmm (or HH:MM:SS without fractional part)
	if len(s) < 8 {
		return false
	}
	if !isASCIIUint(s[0:2]) || s[2] != ':' || !isASCIIUint(s[3:5]) || s[5] != ':' || !isASCIIUint(s[6:8]) {
		return false
	}
	if len(s) == 8 {
		return true
	}
	return s[8] == '.' && len(s) > 9 && isASCIIUint(s[9:])
}

func isASCIIUint(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// isLogcatCriticalLine identifies crash, ANR, and native-crash markers so they
// stand out visually while scanning a live Android log.
func isLogcatCriticalLine(line string, meta logcatLineMeta) bool {
	if meta.parsed && meta.level == logcatLevelFatal {
		return true
	}
	if strings.Contains(line, "FATAL EXCEPTION") ||
		strings.Contains(line, "ANR in ") ||
		strings.Contains(line, "Application Not Responding") ||
		strings.Contains(line, "NOT RESPONDING") ||
		strings.Contains(line, "*** *** *** *** ***") ||
		strings.Contains(line, "Fatal signal ") ||
		strings.Contains(line, "Abort message:") ||
		strings.Contains(line, "JNI DETECTED ERROR IN APPLICATION") ||
		strings.Contains(line, "FORTIFY: ") ||
		strings.Contains(line, "#00 pc ") {
		return true
	}
	if meta.parsed && strings.EqualFold(meta.tag, "DEBUG") &&
		(strings.Contains(meta.message, "backtrace:") ||
			strings.Contains(meta.message, "Build fingerprint:") ||
			strings.Contains(meta.message, "signal ")) {
		return true
	}
	if meta.parsed && meta.level >= logcatLevelError && strings.Contains(meta.message, "Check failed:") {
		return true
	}
	return false
}

type logcatTagRule struct {
	pattern  string
	level    logcatLevel
	hasLevel bool
	silent   bool
}

type logcatTagFilter struct {
	raw      string
	positive []logcatTagRule
	silent   []logcatTagRule
	wildcard logcatTagRule
}

// parseLogcatTagFilter parses whitespace- or comma-separated tag specs such as
// "ActivityManager:W OkHttp:D", "MyApp*, Retrofit", "Chatty:S", or "*:E Foo:D".
func parseLogcatTagFilter(raw string) logcatTagFilter {
	filter := logcatTagFilter{raw: raw}
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';'
	})
	for _, token := range tokens {
		rule := logcatTagRule{pattern: token}
		if colon := strings.LastIndexByte(token, ':'); colon >= 0 && colon == len(token)-2 {
			if level, silent, ok := parseLogcatLevelChar(token[colon+1]); ok {
				rule.pattern = token[:colon]
				rule.level = level
				rule.hasLevel = true
				rule.silent = silent
			}
		}
		if rule.pattern == "" {
			if !rule.hasLevel {
				continue
			}
			rule.pattern = "*"
		}
		if rule.pattern == "*" {
			if rule.hasLevel {
				filter.wildcard = rule
			}
			continue
		}
		if rule.silent {
			filter.silent = append(filter.silent, rule)
		} else {
			filter.positive = append(filter.positive, rule)
		}
	}
	return filter
}

func (f logcatTagFilter) active() bool {
	return len(f.positive) > 0 || len(f.silent) > 0 || f.wildcard.hasLevel
}

func (f logcatTagFilter) matches(meta logcatLineMeta, minLevel logcatLevel) bool {
	if !meta.parsed {
		if meta.banner {
			return minLevel == logcatLevelVerbose && !f.active()
		}
		if meta.critical && len(f.positive) == 0 && !f.wildcard.silent {
			return true
		}
		return minLevel == logcatLevelVerbose && !f.active()
	}
	for _, rule := range f.silent {
		if matchTagPattern(rule.pattern, meta.tag) {
			return false
		}
	}
	if len(f.positive) > 0 {
		matchedAny := false
		for _, rule := range f.positive {
			if !matchTagPattern(rule.pattern, meta.tag) {
				continue
			}
			matchedAny = true
			threshold := minLevel
			if rule.hasLevel {
				threshold = rule.level
			}
			if meta.level >= threshold {
				return true
			}
		}
		if matchedAny || !f.wildcard.hasLevel {
			return false
		}
	}
	if f.wildcard.hasLevel {
		return !f.wildcard.silent && meta.level >= f.wildcard.level
	}
	return meta.level >= minLevel
}

// matchTagPattern performs case-insensitive '*' wildcard matching in O(N*M)
// worst-case time without recursion or backtracking DoS.
func matchTagPattern(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	p := []rune(strings.ToLower(pattern))
	v := []rune(strings.ToLower(value))
	pi, vi := 0, 0
	starP, starV := -1, 0
	for vi < len(v) {
		if pi < len(p) && p[pi] == v[vi] {
			pi++
			vi++
		} else if pi < len(p) && p[pi] == '*' {
			starP = pi
			starV = vi
			pi++
		} else if starP >= 0 {
			pi = starP + 1
			starV++
			vi = starV
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// findCaseInsensitiveRanges returns non-overlapping [start, end) byte ranges in
// line matching query case-insensitively. Byte indices are always valid UTF-8
// rune boundaries of line, even when Unicode case folding changes byte lengths.
func findCaseInsensitiveRanges(line, query string) [][2]int {
	if line == "" || query == "" {
		return nil
	}
	if isASCII(line) && isASCII(query) {
		return findCaseInsensitiveASCII(line, query)
	}
	qRunes := make([]rune, 0, len(query))
	for _, r := range query {
		qRunes = append(qRunes, unicode.ToLower(r))
	}
	if len(qRunes) == 0 {
		return nil
	}
	type runeSpan struct {
		start, end int
		lower      rune
	}
	spans := make([]runeSpan, 0, utf8.RuneCountInString(line))
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		spans = append(spans, runeSpan{start: i, end: i + size, lower: unicode.ToLower(r)})
		i += size
	}
	if len(spans) < len(qRunes) {
		return nil
	}
	var ranges [][2]int
	for i := 0; i <= len(spans)-len(qRunes); {
		matched := true
		for j := 0; j < len(qRunes); j++ {
			if spans[i+j].lower != qRunes[j] {
				matched = false
				break
			}
		}
		if matched {
			ranges = append(ranges, [2]int{spans[i].start, spans[i+len(qRunes)-1].end})
			i += len(qRunes)
		} else {
			i++
		}
	}
	return ranges
}

func findCaseInsensitiveASCII(line, query string) [][2]int {
	qLen := len(query)
	if len(line) < qLen {
		return nil
	}
	qLower := make([]byte, qLen)
	for i := 0; i < qLen; i++ {
		qLower[i] = lowerASCII(query[i])
	}
	var ranges [][2]int
	for i := 0; i <= len(line)-qLen; {
		matched := true
		for j := 0; j < qLen; j++ {
			if lowerASCII(line[i+j]) != qLower[j] {
				matched = false
				break
			}
		}
		if matched {
			ranges = append(ranges, [2]int{i, i + qLen})
			i += qLen
		} else {
			i++
		}
	}
	return ranges
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// logcatNotifier coalesces high-frequency logcat line arrivals into at most
// ~30fps window invalidations while delivering the first line immediately. It
// uses one-shot timers only while traffic is flowing, so an idle stream holds
// zero active timers.
const logcatNotifyInterval = 33 * time.Millisecond

type logcatNotifier struct {
	mu      sync.Mutex
	notify  func()
	timer   *time.Timer
	pending bool
	last    time.Time
	stopped bool
}

func newLogcatNotifier(notify func()) *logcatNotifier {
	return &logcatNotifier{notify: notify}
}

func (n *logcatNotifier) trigger() {
	n.mu.Lock()
	if n.stopped || n.notify == nil {
		n.mu.Unlock()
		return
	}
	now := time.Now()
	if n.last.IsZero() || now.Sub(n.last) >= logcatNotifyInterval {
		n.last = now
		n.pending = false
		if n.timer != nil {
			n.timer.Stop()
			n.timer = nil
		}
		fn := n.notify
		n.mu.Unlock()
		fn()
		return
	}
	if !n.pending {
		n.pending = true
		delay := logcatNotifyInterval - now.Sub(n.last)
		n.timer = time.AfterFunc(delay, n.fire)
	}
	n.mu.Unlock()
}

func (n *logcatNotifier) fire() {
	n.mu.Lock()
	if n.stopped || !n.pending {
		n.mu.Unlock()
		return
	}
	n.pending = false
	n.last = time.Now()
	n.timer = nil
	fn := n.notify
	n.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (n *logcatNotifier) stop(flush bool) {
	n.mu.Lock()
	n.stopped = true
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
	n.pending = false
	fn := n.notify
	n.mu.Unlock()
	if flush && fn != nil {
		fn()
	}
}

type logcatSource struct {
	buffer         adb.LogcatBuffer
	appliedProcess string
	appliedPackage string
	resolvedPIDs   []int
}

// adbLogcatState holds the Android logcat mode state attached to a session's
// remoteLogView.
type adbLogcatState struct {
	logcatSource
	previous       *remoteLogBuffer
	previousSource logcatSource
	retrySource    logcatSource
	clearFailed    bool
	minLevel       logcatLevel
	tagField       ui.Field
	processField   ui.Field

	processMenu  bool
	loadingProcs bool
	procCancel   context.CancelFunc
	procGen      uint64
	procs        []adb.LogcatProcess
	procErr      string

	resolvingPID    bool
	lookupCancel    context.CancelFunc
	lookupPackage   string
	lookupGen       uint64
	retracking      bool
	retrackPackage  string
	retrackBuffer   adb.LogcatBuffer
	retrackCancel   context.CancelFunc
	retrackGen      uint64
	retrackInterval time.Duration
	rowsFirst       int64
	clearing        bool
	processMissing  string
	actionErr       string

	paused             atomic.Bool
	droppedWhilePaused atomic.Int64
	generation         uint64

	// PID queries wait on the pause transition so there are no timer wakeups
	// while paused. The atomic flag also serves the log ingestion hot path.
	pauseMu      sync.Mutex
	pauseChanged chan struct{}

	// streamPost delivers a stream-end callback to the window that currently
	// owns the tab; moving the tab to another window replaces it.
	streamPostMu sync.Mutex
	streamPost   func(func(*State))

	// Absolute line numbers in [parsedFirst, parsedEnd) index the metadata ring.
	parsedFirst, parsedEnd int64
	parsedMeta             [remoteLogBufferLines]logcatLineMeta
	// tombstoneTarget maps a crash_dump/debuggerd PID to the crashing process
	// PID from its latest tombstone header, so interleaved logs in the default
	// buffer do not break targetPID inheritance.
	tombstoneTarget map[int]int
	// Cached parsed tag filter.
	tagFilterRaw string
	tagFilter    logcatTagFilter
}

func (lc *adbLogcatState) setPaused(paused bool) {
	lc.pauseMu.Lock()
	defer lc.pauseMu.Unlock()
	if lc.paused.Swap(paused) != paused && lc.pauseChanged != nil {
		close(lc.pauseChanged)
		lc.pauseChanged = nil
	}
}

func (lc *adbLogcatState) pauseState() (bool, <-chan struct{}) {
	lc.pauseMu.Lock()
	defer lc.pauseMu.Unlock()
	if lc.pauseChanged == nil {
		lc.pauseChanged = make(chan struct{})
	}
	return lc.paused.Load(), lc.pauseChanged
}

// waitForPIDProbe schedules one query after the previous work finishes. A
// pause cancels the pending timer and a resume starts a fresh interval.
func (lc *adbLogcatState) waitForPIDProbe(ctx context.Context, interval time.Duration) bool {
	for ctx.Err() == nil {
		paused, changed := lc.pauseState()
		if paused {
			select {
			case <-ctx.Done():
				return false
			case <-changed:
				continue
			}
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-changed:
			timer.Stop()
		case <-timer.C:
			if lc.paused.Load() {
				continue
			}
			select {
			case <-changed:
			default:
				return ctx.Err() == nil
			}
		}
	}
	return false
}

func (lc *adbLogcatState) setStreamPost(post func(func(*State))) {
	lc.streamPostMu.Lock()
	lc.streamPost = post
	lc.streamPostMu.Unlock()
}

func (lc *adbLogcatState) postStreamEnd(fn func(*State)) {
	lc.streamPostMu.Lock()
	post := lc.streamPost
	lc.streamPostMu.Unlock()
	if post != nil {
		post(fn)
	}
}

func (lc *adbLogcatState) stopProcessList() {
	if lc.procCancel != nil {
		lc.procCancel()
		lc.procCancel = nil
	}
	lc.loadingProcs = false
	lc.procGen++
}

func (lc *adbLogcatState) stopRetrack() {
	if lc.retrackCancel != nil {
		lc.retrackCancel()
		lc.retrackCancel = nil
	}
	lc.retracking = false
	lc.retrackPackage = ""
	lc.retrackGen++
}

func newADBLogcatState() *adbLogcatState {
	return &adbLogcatState{minLevel: logcatLevelVerbose}
}

func (lc *adbLogcatState) parsedTagFilter() logcatTagFilter {
	raw := strings.TrimSpace(lc.tagField.Text())
	if raw != lc.tagFilterRaw {
		lc.tagFilterRaw = raw
		lc.tagFilter = parseLogcatTagFilter(raw)
	}
	return lc.tagFilter
}

// Reuse the overlap with the previous snapshot. A gap means the buffer
// overran the reader, so a continuation cannot inherit the old tail.
func (view *remoteLogView) updateLogcatMatches(query string, changed bool) {
	lc, snapshot := view.logcat, &view.snapshot
	first := snapshot.first
	end := first + int64(len(snapshot.lines))
	var prev logcatLineMeta
	if lc.parsedEnd > 0 && first <= lc.parsedEnd {
		prev = lc.parsedMeta[(lc.parsedEnd-1)%remoteLogBufferLines]
	} else if len(lc.tombstoneTarget) > 0 {
		clear(lc.tombstoneTarget)
	}
	// Release strings even when the byte limit evicts more lines than arrive.
	for n := lc.parsedFirst; n < min(first, lc.parsedEnd); n++ {
		lc.parsedMeta[n%remoteLogBufferLines] = logcatLineMeta{}
	}
	for n := max(first, lc.parsedEnd); n < end; n++ {
		line := snapshot.lines[n-first]
		meta, ok := parseLogcatThreadtime(line)
		if !ok && !meta.banner {
			if prev.parsed {
				meta = logcatLineMeta{
					pid:       prev.pid,
					tid:       prev.tid,
					targetPID: prev.targetPID,
					level:     prev.level,
					tag:       prev.tag,
					message:   line,
					parsed:    true,
				}
			}
			meta.critical = isLogcatCriticalLine(line, meta)
		} else if ok && strings.EqualFold(meta.tag, "DEBUG") {
			if strings.Contains(meta.message, "*** *** *** *** ***") {
				delete(lc.tombstoneTarget, meta.pid)
			} else if meta.targetPID != 0 {
				if lc.tombstoneTarget == nil {
					lc.tombstoneTarget = make(map[int]int, 4)
				} else if len(lc.tombstoneTarget) >= 64 {
					clear(lc.tombstoneTarget)
				}
				lc.tombstoneTarget[meta.pid] = meta.targetPID
			} else if target := lc.tombstoneTarget[meta.pid]; target != 0 {
				// Follow-up tombstone lines (backtrace, registers, memory map)
				// come from the same crash_dump/debuggerd entry as the header,
				// even when other processes interleave lines in the default buffer.
				meta.targetPID = target
			}
		}
		lc.parsedMeta[n%remoteLogBufferLines] = meta
		prev = meta
	}

	dropped := first - lc.parsedFirst
	start := max(first, lc.parsedEnd)
	lc.parsedFirst, lc.parsedEnd = first, end
	if !lc.filterActive(query) {
		view.matches = view.matches[:0]
		return
	}
	if changed || start == first {
		view.matches = view.matches[:0]
		start = first
	} else if dropped > 0 {
		kept := view.matches[:0]
		for _, idx := range view.matches {
			if int64(idx) >= dropped {
				kept = append(kept, idx-int(dropped))
			}
		}
		view.matches = kept
	}
	for n := start; n < end; n++ {
		idx := int(n - first)
		if lc.matchesLine(lc.parsedMeta[n%remoteLogBufferLines], snapshot.lines[idx], query) {
			view.matches = append(view.matches, idx)
		}
	}
}

// pidFilterNeedsClient reports whether lines must be filtered by PID in the
// panel. adb filters a single PID on main/system when supported, but older
// Android versions reject --pid and buffers with native crash tombstones are
// never filtered safely on the device.
func (lc *adbLogcatState) pidFilterNeedsClient() bool {
	return len(lc.resolvedPIDs) > 0
}

func (lc *adbLogcatState) filterActive(query string) bool {
	return query != "" ||
		lc.minLevel > logcatLevelVerbose ||
		lc.parsedTagFilter().active() ||
		lc.pidFilterNeedsClient()
}

func (lc *adbLogcatState) filterKey(query string) string {
	var b strings.Builder
	b.WriteByte(lc.minLevel.code())
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(lc.tagField.Text()))
	b.WriteByte(0)
	b.WriteString(query)
	b.WriteByte(0)
	b.WriteString(string(lc.buffer))
	if lc.pidFilterNeedsClient() {
		b.WriteByte(0)
		for i, pid := range lc.resolvedPIDs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(pid))
		}
	}
	return b.String()
}

func (lc *adbLogcatState) matchesLine(meta logcatLineMeta, line, query string) bool {
	if lc.pidFilterNeedsClient() {
		if meta.parsed {
			if !slices.Contains(lc.resolvedPIDs, meta.pid) &&
				(meta.targetPID == 0 || !slices.Contains(lc.resolvedPIDs, meta.targetPID)) {
				return false
			}
		} else if len(lc.resolvedPIDs) > 1 {
			return false
		}
	}
	if !lc.parsedTagFilter().matches(meta, lc.minLevel) {
		return false
	}
	if query != "" && len(findCaseInsensitiveRanges(line, query)) == 0 {
		return false
	}
	return true
}

func (lc *adbLogcatState) pidBadge() string {
	if len(lc.resolvedPIDs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("PID ")
	for i, pid := range lc.resolvedPIDs {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Itoa(pid))
	}
	return b.String()
}

func (lc *adbLogcatState) processDirty() bool {
	return strings.TrimSpace(lc.processField.Text()) != lc.appliedProcess
}

func (session *Session) isADBLogcatHost() bool {
	return session.host.Protocol == protocolADB
}

func adbLogcatConnFor(session *Session) (adbLogcatConnection, bool) {
	if session == nil || session.conn == nil {
		return nil, false
	}
	conn, ok := session.conn.(adbLogcatConnection)
	return conn, ok
}

// ADB can start successfully and still fail before delivering its first line.
// Keep one previous capture until the replacement produces output.
func (view *remoteLogView) snapshotADBLogcat() {
	if view.buffer == nil {
		return
	}
	view.buffer.snapshot(&view.snapshot)
	lc := view.logcat
	if lc.previous == nil {
		return
	}
	if len(view.snapshot.lines) > 0 {
		lc.previous = nil
	} else if view.snapshot.done && !lc.clearing && !lc.clearFailed {
		if view.snapshot.err != nil {
			lc.actionErr = view.snapshot.err.Error()
		}
		// The failed replacement must not arm retrack or override the restored
		// capture when its process starts again.
		lc.generation++
		lc.stopRetrack()
		lc.retrySource = lc.logcatSource
		lc.logcatSource = lc.previousSource
		view.buffer, lc.previous = lc.previous, nil
		view.cancel = nil
		view.resetOutput()
		view.buffer.snapshot(&view.snapshot)
	}
}

// logcatIngestPIDFilter drops lines from unrelated PIDs before they enter the
// bounded remoteLogBuffer when device-side --pid filtering is not active
// (default/crash buffers, multi-PID packages, or legacy Android fallback), so
// heavy background device log volume cannot evict the target app's history.
type logcatIngestPIDFilter struct {
	pids            []int
	prevParsed      bool
	prevMatched     bool
	tombstoneTarget map[int]int
}

func (f *logcatIngestPIDFilter) accept(raw []byte) bool {
	if len(f.pids) == 0 {
		return true
	}
	line := trimLogLineEnding(raw)
	meta, ok := parseLogcatThreadtime(line)
	if !ok {
		if meta.banner {
			f.prevParsed = false
			f.prevMatched = false
			return len(f.pids) == 1
		}
		if f.prevParsed {
			return f.prevMatched
		}
		return len(f.pids) == 1
	}
	if strings.EqualFold(meta.tag, "DEBUG") {
		if strings.Contains(meta.message, "*** *** *** *** ***") {
			delete(f.tombstoneTarget, meta.pid)
		} else if meta.targetPID != 0 {
			if f.tombstoneTarget == nil {
				f.tombstoneTarget = make(map[int]int, 4)
			} else if len(f.tombstoneTarget) >= 64 {
				clear(f.tombstoneTarget)
			}
			f.tombstoneTarget[meta.pid] = meta.targetPID
		} else if target := f.tombstoneTarget[meta.pid]; target != 0 {
			meta.targetPID = target
		}
	}
	matched := slices.Contains(f.pids, meta.pid) ||
		(meta.targetPID != 0 && slices.Contains(f.pids, meta.targetPID))
	f.prevParsed = true
	f.prevMatched = matched
	return matched
}

// startADBLogcat starts (or restarts) the adb logcat stream using the current
// buffer and resolved PID filter.
func (state *State) startADBLogcat(session *Session, view *remoteLogView, source logcatSource) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	lc := view.logcat
	conn, ok := adbLogcatConnFor(session)
	if !ok {
		lc.actionErr = state.messages.RemoteLogs.LogcatUnsupported
		return
	}
	session.stopRemoteLogs()
	if view.buffer != nil {
		view.buffer.snapshot(&view.snapshot)
		if len(view.snapshot.lines) > 0 {
			lc.previous, lc.previousSource = view.buffer, lc.logcatSource
		}
	}
	lc.logcatSource = source
	lc.clearFailed = false
	lc.processMissing = ""
	lc.lookupPackage = ""
	lc.actionErr = ""
	lc.droppedWhilePaused.Store(0)

	ctx, cancel := context.WithCancel(context.Background())
	buffer := new(remoteLogBuffer)
	view.cancel, view.buffer = cancel, buffer
	view.resetOutput()
	view.matchQuery, view.matchRevision, view.matches = "", 0, view.matches[:0]
	view.lastFollow, view.lastOffset, view.resetScroll = view.follow, 0, true

	options := adb.LogcatOptions{Buffer: lc.buffer}
	if len(lc.resolvedPIDs) == 1 {
		options.PID = lc.resolvedPIDs[0]
	}

	notifier := newLogcatNotifier(state.notifyFor(session))
	gen := lc.generation
	lc.setStreamPost(func(fn func(*State)) { state.aiPost(fn) })
	trackedPkg, trackedBuf := source.appliedPackage, source.buffer
	ingestFilter := logcatIngestPIDFilter{pids: slices.Clone(lc.resolvedPIDs)}
	go func() {
		err := conn.StreamLogcat(ctx, options, remoteLogLineLimit, func() {
			buffer.markReady()
			notifier.trigger()
		}, func(line []byte) bool {
			if ctx.Err() != nil {
				return false
			}
			if !ingestFilter.accept(line) {
				return true
			}
			if lc.paused.Load() {
				lc.droppedWhilePaused.Add(1)
				notifier.trigger()
				return true
			}
			if buffer.append(line) {
				notifier.trigger()
			}
			return true
		})
		canceled := ctx.Err() != nil
		buffer.mu.Lock()
		buffer.done = true
		if !canceled {
			buffer.err = err
		}
		buffer.revision++
		buffer.mu.Unlock()
		notifier.stop(!canceled)
		cancel()
		if !canceled && trackedPkg != "" {
			lc.postStreamEnd(func(state *State) {
				for index := range state.sessions {
					session := &state.sessions[index]
					if session.remoteLogs != view || view.logcat != lc || lc.generation != gen || lc.paused.Load() || !session.canViewRemoteLogs() {
						continue
					}
					if lc.previous != nil {
						view.snapshotADBLogcat()
						if lc.generation != gen {
							return
						}
					}
					state.startADBLogcatRetrack(session, view, trackedBuf, trackedPkg)
					return
				}
			})
		}
	}()
	if trackedPkg != "" {
		interval := lc.retrackInterval
		if interval <= 0 {
			interval = logcatRetrackInterval
		}
		go watchADBLogcatPackage(conn, view, lc, source, gen, interval, ctx)
	}
}

// watchADBLogcatPackage polls a package-filtered stream's resolved PIDs while
// the adb process is still running. A live `adb logcat --pid=<old>` does not
// exit when the target process is replaced, so without this poll an app
// restart would leave the panel on a stale PID with no new output.
func watchADBLogcatPackage(conn adbLogcatConnection, view *remoteLogView, lc *adbLogcatState, source logcatSource, gen uint64, interval time.Duration, ctx context.Context) {
	if conn == nil || source.appliedPackage == "" {
		return
	}
	if interval <= 0 {
		interval = logcatRetrackInterval
	}
	for lc.waitForPIDProbe(ctx, interval) {
		pids, err := conn.ResolvePackagePIDs(ctx, source.appliedPackage)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !errors.Is(err, adb.ErrProcessNotFound) {
			continue
		}
		if err != nil {
			pids = nil
		}
		if len(pids) == 0 {
			if postADBLogcatWatchEvent(lc, view, gen, ctx, interval, func(state *State, session *Session) {
				if view.cancel != nil {
					view.cancel()
					view.cancel = nil
				}
				// Preserve the previous capture while waiting if the canceled
				// stream produced no lines, instead of letting snapshotADBLogcat
				// roll back and kill retrack on the next frame.
				if lc.previous != nil {
					view.buffer.snapshot(&view.snapshot)
					if len(view.snapshot.lines) == 0 {
						view.buffer, lc.previous = lc.previous, nil
						view.resetOutput()
						view.buffer.snapshot(&view.snapshot)
					} else {
						lc.previous = nil
					}
				}
				state.startADBLogcatRetrack(session, view, source.buffer, source.appliedPackage)
			}) {
				return
			}
			continue
		}
		if sameLogcatPIDSet(pids, source.resolvedPIDs) {
			continue
		}
		updated := source
		updated.resolvedPIDs = pids
		if postADBLogcatWatchEvent(lc, view, gen, ctx, interval, func(state *State, session *Session) {
			state.startADBLogcat(session, view, updated)
		}) {
			return
		}
	}
}

// postADBLogcatWatchEvent delivers a watcher action to the window that owns
// the tab. It returns false when the tab moved to another window before the
// callback ran, so the caller can retry on its next poll.
func postADBLogcatWatchEvent(lc *adbLogcatState, view *remoteLogView, gen uint64, ctx context.Context, interval time.Duration, action func(*State, *Session)) bool {
	ack := make(chan bool, 1)
	lc.postStreamEnd(func(state *State) {
		for index := range state.sessions {
			session := &state.sessions[index]
			if session.remoteLogs != view || view.logcat != lc {
				continue
			}
			switch {
			case lc.generation != gen, !session.canViewRemoteLogs(), lc.retracking:
				ack <- true
				return
			case lc.clearing || lc.resolvingPID || lc.paused.Load():
				ack <- false
				return
			}
			action(state, session)
			ack <- true
			return
		}
		ack <- false
	})
	wait := 2 * interval
	if wait <= 0 {
		wait = 2 * logcatRetrackInterval
	}
	select {
	case handled := <-ack:
		return handled
	case <-ctx.Done():
		return true
	case <-time.After(wait):
		return false
	}
}

func sameLogcatPIDSet(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	aSorted, bSorted := slices.Clone(a), slices.Clone(b)
	slices.Sort(aSorted)
	slices.Sort(bSorted)
	return slices.Equal(aSorted, bSorted)
}

// restartADBLogcat retries logcat capture using the currently applied PID or
// package filter without clobbering any unsaved edit in processField.
func (state *State) restartADBLogcat(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	lc := view.logcat
	state.requestADBLogcat(session, view, lc.buffer, lc.appliedProcess)
}

func (state *State) retryADBLogcat(session *Session, view *remoteLogView) {
	lc := view.logcat
	if lc.clearFailed {
		state.askClearADBLogcat(session, view)
	} else if lc.retracking {
		state.requestADBLogcat(session, view, lc.retrackBuffer, lc.retrackPackage)
	} else if lc.lookupPackage != "" || lc.actionErr != "" {
		state.requestADBLogcat(session, view, lc.retrySource.buffer, lc.retrySource.appliedProcess)
	} else {
		state.restartADBLogcat(session, view)
	}
}

// applyADBLogcatProcess validates and applies the PID or Android package name
// entered in the process filter field. Numeric PIDs apply immediately; package
// names are resolved asynchronously via `pidof`.
func (state *State) applyADBLogcatProcess(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	state.applyADBLogcatProcessValue(session, view, strings.TrimSpace(view.logcat.processField.Text()))
}

func (state *State) applyADBLogcatProcessValue(session *Session, view *remoteLogView, raw string) {
	state.requestADBLogcat(session, view, view.logcat.buffer, raw)
}

func (state *State) requestADBLogcat(session *Session, view *remoteLogView, target adb.LogcatBuffer, raw string) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	lc := view.logcat
	if lc.clearing || lc.resolvingPID {
		return
	}
	lc.stopRetrack()
	lc.processMissing = ""
	lc.lookupPackage = ""
	lc.clearFailed = false
	lc.retrySource = lc.logcatSource
	var pid int
	var pkg string
	if isASCIIUint(raw) {
		value, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || value == 0 {
			lc.actionErr = state.messages.RemoteLogs.LogcatInvalidProcess
			return
		}
		pid = int(value)
	} else if raw != "" {
		var ok bool
		pkg, ok = adb.NormalizePackageName(raw)
		if !ok {
			lc.actionErr = state.messages.RemoteLogs.LogcatInvalidProcess
			return
		}
	}

	lc.actionErr = ""
	source := logcatSource{buffer: target, appliedProcess: raw, appliedPackage: pkg}
	lc.retrySource = source
	if pkg == "" {
		if pid > 0 {
			source.resolvedPIDs = []int{pid}
		}
		state.startADBLogcat(session, view, source)
		return
	}

	conn, ok := adbLogcatConnFor(session)
	if !ok {
		lc.actionErr = state.messages.RemoteLogs.LogcatUnsupported
		return
	}

	// Keep the current stream and its filters until pidof succeeds. Use a
	// separate generation so a failed lookup or a window detach does not
	// invalidate the stream that was deliberately left running.
	lc.lookupGen++
	gen := lc.lookupGen
	lc.setStreamPost(func(fn func(*State)) { state.aiPost(fn) })
	lc.resolvingPID = true
	lc.lookupPackage = pkg
	ctx, cancel := context.WithCancel(context.Background())
	lc.lookupCancel = cancel

	go func() {
		pids, err := conn.ResolvePackagePIDs(ctx, pkg)
		canceled := ctx.Err() != nil
		cancel()
		lc.postStreamEnd(func(state *State) {
			for index := range state.sessions {
				session := &state.sessions[index]
				if session.remoteLogs != view || view.logcat != lc || lc.lookupGen != gen {
					continue
				}
				lc.resolvingPID = false
				lc.lookupCancel = nil
				if canceled || !session.canViewRemoteLogs() {
					return
				}
				if errors.Is(err, adb.ErrProcessNotFound) {
					lc.processMissing = pkg
					state.startADBLogcatRetrack(session, view, target, pkg)
					return
				}
				if err != nil {
					lc.actionErr = err.Error()
					return
				}
				source.resolvedPIDs = pids
				state.startADBLogcat(session, view, source)
				return
			}
		})
	}()
}

// toggleADBLogcatPause freezes or resumes log ingestion without discarding the
// retained lines or restarting the device stream. If the stream already ended,
// resuming restarts it.
func (state *State) toggleADBLogcatPause(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil {
		return
	}
	lc := view.logcat
	wasPaused := lc.paused.Load()
	if wasPaused {
		lc.setPaused(false)
		lc.droppedWhilePaused.Store(0)
	}
	if !session.canViewRemoteLogs() {
		return
	}
	switch {
	case lc.retracking:
		state.requestADBLogcat(session, view, lc.retrackBuffer, lc.retrackPackage)
	case view.cancel == nil || view.buffer != nil && view.buffer.isDone():
		state.restartADBLogcat(session, view)
	case !wasPaused:
		lc.droppedWhilePaused.Store(0)
		lc.setPaused(true)
	}
}

// clearADBLogcat stops the active stream, runs `adb logcat [-b <buf>] -c` on
// the device, clears the local buffer, and restarts capture cleanly.
func (state *State) clearADBLogcat(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	lc := view.logcat
	if lc.clearing || lc.resolvingPID {
		return
	}
	conn, ok := adbLogcatConnFor(session)
	if !ok {
		lc.actionErr = state.messages.RemoteLogs.LogcatUnsupported
		return
	}
	session.stopRemoteLogs()
	gen := lc.generation
	lc.setStreamPost(func(fn func(*State)) { state.aiPost(fn) })
	lc.clearFailed = false
	lc.clearing = true
	lc.resolvingPID = false
	lc.actionErr = ""
	lc.processMissing = ""
	lc.lookupPackage = ""
	lc.droppedWhilePaused.Store(0)

	ctx, cancel := context.WithCancel(context.Background())
	view.cancel = cancel
	buffer := lc.buffer
	go func() {
		err := conn.ClearLogcat(ctx, buffer)
		canceled := ctx.Err() != nil
		cancel()
		lc.postStreamEnd(func(state *State) {
			for index := range state.sessions {
				session := &state.sessions[index]
				if session.remoteLogs != view || view.logcat != lc || lc.generation != gen {
					continue
				}
				lc.clearing = false
				view.cancel = nil
				if canceled || !session.canViewRemoteLogs() {
					return
				}
				if err != nil {
					lc.clearFailed = true
					lc.actionErr = fmt.Sprintf(state.messages.RemoteLogs.LogcatClearFailedFmt, err)
					return
				}
				lc.previous = nil
				view.buffer = nil
				view.resetOutput()
				if !lc.paused.Load() {
					state.restartADBLogcat(session, view)
				}
				return
			}
		})
	}()
}

// adbLogcatExportText returns the currently visible (filtered) log lines joined
// with newlines for export.
func (view *remoteLogView) adbLogcatExportText() string {
	if view == nil {
		return ""
	}
	// Export the displayed snapshot. Advancing it here would leave the
	// selection offsets and wrapped rows pointing at an older frame.
	view.updateMatches()
	lines := view.snapshot.lines
	if len(lines) == 0 {
		return ""
	}
	var out strings.Builder
	if view.filterActive() {
		if len(view.matches) == 0 {
			return ""
		}
		for _, idx := range view.matches {
			if idx >= 0 && idx < len(lines) {
				out.WriteString(lines[idx])
				out.WriteByte('\n')
			}
		}
		return out.String()
	}
	for _, line := range lines {
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

// exportADBLogcat saves the currently visible logcat lines to a local file.
func (state *State) exportADBLogcat(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil {
		return
	}
	text := view.adbLogcatExportText()
	if text == "" {
		return
	}
	m := state.messages.RemoteLogs
	state.saveFileContent(app.SaveFileOptions{
		Title:            m.LogcatExport,
		SuggestedName:    exportFileName(session.Title, "logcat", "log", time.Now()),
		DefaultExtension: "log",
		Filters: []app.FileFilter{
			{Name: "Log", Pattern: "*.log"},
			{Name: "Text", Pattern: "*.txt"},
		},
	}, []byte(text), func(name string, err error) {
		if err != nil {
			state.showActionFailure(m.LogcatExport, err, fmt.Sprintf(m.LogcatExportFailedFmt, err))
			return
		}
		if name == "" {
			return
		}
		state.status = fmt.Sprintf(m.LogcatExportedFmt, name)
	})
}

// loadADBLogcatProcesses refreshes the running process list shown in the
// process filter picker.
func (state *State) loadADBLogcatProcesses(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	lc := view.logcat
	conn, ok := adbLogcatConnFor(session)
	if !ok {
		return
	}
	lister, ok := conn.(adbLogcatProcessLister)
	if !ok {
		return
	}
	lc.stopProcessList()
	lc.loadingProcs = true
	lc.procErr = ""
	gen := lc.procGen
	lc.setStreamPost(func(fn func(*State)) { state.aiPost(fn) })
	ctx, cancel := context.WithCancel(context.Background())
	lc.procCancel = cancel

	go func() {
		procs, err := lister.ListProcesses(ctx)
		canceled := ctx.Err() != nil
		cancel()
		lc.postStreamEnd(func(state *State) {
			for index := range state.sessions {
				session := &state.sessions[index]
				if session.remoteLogs != view || view.logcat != lc || lc.procGen != gen {
					continue
				}
				lc.loadingProcs = false
				lc.procCancel = nil
				if canceled || !session.canViewRemoteLogs() {
					return
				}
				if err != nil {
					lc.procErr = err.Error()
					return
				}
				lc.procs = procs
				return
			}
		})
	}()
}

// resumeADBLogcatAfterAttach restores logcat callbacks that were bound to the
// window the tab left, and re-arms package retrack if the stream ended or the
// wait was interrupted during the transfer.
func (state *State) resumeADBLogcatAfterAttach(session *Session) {
	view := session.remoteLogs
	if view == nil || view.logcat == nil {
		return
	}
	lc := view.logcat
	if !session.canViewRemoteLogs() || lc.paused.Load() || lc.clearing || lc.resolvingPID {
		return
	}
	if lc.retracking {
		state.startADBLogcatRetrack(session, view, lc.retrackBuffer, lc.retrackPackage)
		return
	}
	if lc.appliedPackage == "" || lc.clearFailed || lc.actionErr != "" {
		return
	}
	if view.buffer == nil || view.buffer.isDone() {
		state.startADBLogcatRetrack(session, view, lc.buffer, lc.appliedPackage)
	}
}

// startADBLogcatRetrack polls ResolvePackagePIDs until pkg is running again,
// then automatically resumes logcat capture with the new PID(s).
func (state *State) startADBLogcatRetrack(session *Session, view *remoteLogView, target adb.LogcatBuffer, pkg string) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() || pkg == "" {
		return
	}
	lc := view.logcat
	if lc.clearing || lc.resolvingPID {
		return
	}
	conn, ok := adbLogcatConnFor(session)
	if !ok {
		return
	}
	lc.stopRetrack()
	lc.retracking = true
	lc.retrackPackage = pkg
	lc.retrackBuffer = target
	gen := lc.retrackGen
	lc.setStreamPost(func(fn func(*State)) { state.aiPost(fn) })
	interval := lc.retrackInterval
	if interval <= 0 {
		interval = logcatRetrackInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	lc.retrackCancel = cancel

	go func() {
		defer cancel()
		for lc.waitForPIDProbe(ctx, interval) {
			pids, err := conn.ResolvePackagePIDs(ctx, pkg)
			if ctx.Err() != nil {
				return
			}
			if err != nil || len(pids) == 0 {
				continue
			}
			lc.postStreamEnd(func(state *State) {
				for index := range state.sessions {
					session := &state.sessions[index]
					if session.remoteLogs != view || view.logcat != lc || lc.retrackGen != gen {
						continue
					}
					lc.stopRetrack()
					if !session.canViewRemoteLogs() || lc.clearing || lc.resolvingPID {
						return
					}
					source := logcatSource{
						buffer:         target,
						appliedProcess: pkg,
						appliedPackage: pkg,
						resolvedPIDs:   pids,
					}
					lc.retrySource = source
					state.startADBLogcat(session, view, source)
					return
				}
			})
			return
		}
	}()
}
