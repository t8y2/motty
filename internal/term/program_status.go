package term

import (
	"bytes"
	"encoding/base64"
	"strings"
	"unicode/utf8"
)

// OSC 7501 is the Program Status Protocol: programs report what they are doing
// (idle, working, done, blocked or error) as records addressed by a path-like
// id. The terminal keeps the records and leaves presentation to its owner.

const (
	// maxProgramStatusSequence is the whole escape sequence, ESC ] through ST.
	maxProgramStatusSequence = 4096
	maxProgramStatusReport   = maxProgramStatusSequence - len("\x1b]7501;") - len("\x1b\\")
	maxProgramStatusKey      = 16
	maxProgramStatusApp      = 32
	maxProgramStatusTitleEnc = 256
	maxProgramStatusTitle    = 192
	maxProgramStatusMsgEnc   = 2732
	maxProgramStatusMsg      = 2048
	maxProgramStatusID       = 128
	maxProgramStatusIDSeg    = 32
	maxProgramStatusIDDepth  = 8
	maxProgramStatusRecords  = 256
)

const programStatusQueryReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

// ProgramState is the state a program reported for one record.
type ProgramState uint8

const (
	ProgramStateNone ProgramState = iota
	ProgramIdle
	ProgramWorking
	ProgramDone
	ProgramBlocked
	ProgramError
)

func (state ProgramState) String() string {
	switch state {
	case ProgramIdle:
		return "idle"
	case ProgramWorking:
		return "working"
	case ProgramDone:
		return "done"
	case ProgramBlocked:
		return "blocked"
	case ProgramError:
		return "error"
	}
	return ""
}

// ProgramKind says what a blocked program is waiting for.
type ProgramKind uint8

const (
	ProgramKindNone ProgramKind = iota
	ProgramKindPermission
	ProgramKindQuestion
	ProgramKindAuth
)

func (kind ProgramKind) String() string {
	switch kind {
	case ProgramKindPermission:
		return "permission"
	case ProgramKindQuestion:
		return "question"
	case ProgramKindAuth:
		return "auth"
	}
	return ""
}

// ProgramStatus is the most urgent current record of a terminal, with its app
// inherited from the nearest ancestor record that has one.
type ProgramStatus struct {
	ID          string
	State       ProgramState
	Kind        ProgramKind
	Progress    int
	HasProgress bool
	App         string
	Title       string
	Message     string
}

// SetProgramStatus installs the receiver of the terminal's most urgent program
// status. The callback runs during Write, or from the user-action methods
// below, and must not block. present is false once no record is left.
func (t *Terminal) SetProgramStatus(fn func(ProgramStatus, bool)) {
	t.programStatusFn = fn
	t.programStatusShown = ProgramStatus{}
	t.programStatusShownOK = false
	t.programStatusObserved = false
}

// ProgramStatus returns the terminal's most urgent program status record.
func (t *Terminal) ProgramStatus() (ProgramStatus, bool) {
	return t.programStatus.mostUrgent()
}

// DropTransientProgramStatus drops working, blocked and idle records, as a
// process exit or a new shell prompt does. Done and error records remain until
// the user sees them or a report clears them.
func (t *Terminal) DropTransientProgramStatus() {
	if t.programStatus.dropTransient() {
		t.programStatusChanged()
	}
}

// MarkProgramStatusSeen drops done and error records, as when the user
// returns to the terminal and presses a key.
func (t *Terminal) MarkProgramStatusSeen() {
	if t.programStatus.dropUnseen() {
		t.programStatusChanged()
	}
}

// programStatusChanged reports the most urgent record when it differs from the
// last one reported to the owner, so repeated reports of the same visible
// status cost nothing.
func (t *Terminal) programStatusChanged() {
	status, ok := t.programStatus.mostUrgent()
	if t.programStatusObserved && ok == t.programStatusShownOK && (!ok || status == t.programStatusShown) {
		return
	}
	t.programStatusShown, t.programStatusShownOK, t.programStatusObserved = status, ok, true
	if t.programStatusFn != nil {
		t.programStatusFn(status, ok)
	}
}

func (t *Terminal) osc7501(text []byte) {
	// The whole sequence limit covers ESC ], the command and ST. The parser's
	// own limit leaves room for the framing, so check it again here.
	if len(text) > maxProgramStatusReport {
		return
	}
	if len(text) == 1 && text[0] == '?' {
		t.send(append(t.scratch[:0], programStatusQueryReply...))
		return
	}
	report, ok := parseProgramReport(text)
	if !ok {
		return
	}
	if report.clear {
		if t.programStatus.clear(report.id) {
			t.programStatusChanged()
		}
		return
	}
	t.programStatus.apply(report.id, report.record)
	t.programStatusChanged()
}

type programReport struct {
	clear  bool
	id     string
	record programRecord
}

type programRecord struct {
	state       ProgramState
	kind        ProgramKind
	progress    int
	hasProgress bool
	app         string
	title       string
	message     string
}

type programEntry struct {
	record    programRecord
	reportSeq uint64
	updateSeq uint64
}

type programStatusStore struct {
	records   map[string]programEntry
	reportSeq uint64
	updateSeq uint64
}

func (s *programStatusStore) apply(id string, record programRecord) {
	if s.records == nil {
		s.records = make(map[string]programEntry, 4)
	}
	s.reportSeq++
	entry, exists := s.records[id]
	if exists && entry.record == record {
		// An identical report keeps the record's update order for display ties
		// but refreshes its recency for eviction.
		entry.reportSeq = s.reportSeq
		s.records[id] = entry
		return
	}
	s.updateSeq++
	s.records[id] = programEntry{record: record, reportSeq: s.reportSeq, updateSeq: s.updateSeq}
	for len(s.records) > maxProgramStatusRecords {
		var oldestID string
		var oldest uint64
		first := true
		for id, entry := range s.records {
			if first || entry.reportSeq < oldest {
				oldestID, oldest, first = id, entry.reportSeq, false
			}
		}
		delete(s.records, oldestID)
	}
}

func (s *programStatusStore) clear(id string) bool {
	if len(s.records) == 0 {
		return false
	}
	removed := false
	for recordID := range s.records {
		if id == "" || recordID == id || id != "" && strings.HasPrefix(recordID, id+"/") {
			delete(s.records, recordID)
			removed = true
		}
	}
	return removed
}

func (s *programStatusStore) dropTransient() bool {
	removed := false
	for id, entry := range s.records {
		switch entry.record.state {
		case ProgramIdle, ProgramWorking, ProgramBlocked:
			delete(s.records, id)
			removed = true
		}
	}
	return removed
}

func (s *programStatusStore) dropUnseen() bool {
	removed := false
	for id, entry := range s.records {
		switch entry.record.state {
		case ProgramDone, ProgramError:
			delete(s.records, id)
			removed = true
		}
	}
	return removed
}

func (s *programStatusStore) reset() bool {
	if len(s.records) == 0 {
		return false
	}
	clear(s.records)
	return true
}

func (s *programStatusStore) clone() programStatusStore {
	clone := programStatusStore{reportSeq: s.reportSeq, updateSeq: s.updateSeq}
	if len(s.records) > 0 {
		clone.records = make(map[string]programEntry, len(s.records))
		for id, entry := range s.records {
			clone.records[id] = entry
		}
	}
	return clone
}

func programUrgency(state ProgramState) int {
	switch state {
	case ProgramBlocked:
		return 4
	case ProgramError:
		return 3
	case ProgramDone:
		return 2
	case ProgramWorking:
		return 1
	case ProgramIdle:
		return 0
	}
	return -1
}

func (s *programStatusStore) appFor(id string, own string) string {
	if own != "" {
		return own
	}
	for id != "" {
		if slash := strings.LastIndexByte(id, '/'); slash >= 0 {
			id = id[:slash]
		} else {
			id = ""
		}
		if ancestor, ok := s.records[id]; ok && ancestor.record.app != "" {
			return ancestor.record.app
		}
	}
	return ""
}

func (s *programStatusStore) mostUrgent() (ProgramStatus, bool) {
	bestID := ""
	var best programEntry
	bestOK := false
	bestRank := -1
	for id, entry := range s.records {
		rank := programUrgency(entry.record.state)
		if rank < 0 {
			continue
		}
		if !bestOK || rank > bestRank || rank == bestRank && entry.updateSeq > best.updateSeq {
			bestID, best, bestRank, bestOK = id, entry, rank, true
		}
	}
	if !bestOK {
		return ProgramStatus{}, false
	}
	r := best.record
	return ProgramStatus{
		ID:          bestID,
		State:       r.state,
		Kind:        r.kind,
		Progress:    r.progress,
		HasProgress: r.hasProgress,
		App:         s.appFor(bestID, r.app),
		Title:       r.title,
		Message:     r.message,
	}, true
}

func isProgramSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

func trimProgramSpace(value []byte) []byte {
	for len(value) > 0 && isProgramSpace(value[0]) {
		value = value[1:]
	}
	for len(value) > 0 && isProgramSpace(value[len(value)-1]) {
		value = value[:len(value)-1]
	}
	return value
}

func validProgramKey(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	for _, b := range value {
		if b < 'a' || b > 'z' {
			return false
		}
	}
	return true
}

func validProgramValueByte(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	case b == '_', b == '.', b == ',', b == '+', b == '/', b == '=', b == '-':
		return true
	}
	return false
}

func validProgramValue(value []byte) bool {
	for _, b := range value {
		if !validProgramValueByte(b) {
			return false
		}
	}
	return true
}

func validProgramNameByte(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	case b == '_', b == '.', b == '+', b == '-':
		return true
	}
	return false
}

func validProgramName(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	for _, b := range value {
		if !validProgramNameByte(b) {
			return false
		}
	}
	return true
}

func validProgramID(value []byte) bool {
	if len(value) == 0 || len(value) > maxProgramStatusID {
		return false
	}
	segments := 0
	for {
		segments++
		if segments > maxProgramStatusIDDepth {
			return false
		}
		end := bytes.IndexByte(value, '/')
		segment := value
		if end >= 0 {
			segment, value = value[:end], value[end+1:]
		} else {
			value = nil
		}
		if len(segment) == 0 || len(segment) > maxProgramStatusIDSeg || !validProgramName(segment) {
			return false
		}
		if end < 0 {
			break
		}
	}
	return true
}

func parseProgramProgress(value []byte) (int, bool) {
	if len(value) == 0 {
		return 0, false
	}
	progress := 0
	for _, b := range value {
		if b < '0' || b > '9' {
			return 0, false
		}
		progress = progress*10 + int(b-'0')
		if progress > 100 {
			return 0, false
		}
	}
	return progress, true
}

func decodeProgramText(encoded string, maxDecoded int) (string, bool) {
	if encoded == "" {
		return "", true
	}
	if len(encoded)%4 == 1 {
		return "", false
	}
	padded := encoded
	if padding := len(encoded) % 4; padding != 0 {
		padded += strings.Repeat("=", 4-padding)
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(padded)
	if err != nil || len(raw) > maxDecoded || !utf8.Valid(raw) {
		return "", false
	}
	for rest := raw; len(rest) > 0; {
		r, size := utf8.DecodeRune(rest)
		if r <= 0x1f || r >= 0x7f && r <= 0x9f {
			return "", false
		}
		rest = rest[size:]
	}
	return string(raw), true
}

// parseProgramReport validates the body of one OSC 7501 report before applying
// anything. A pair that is malformed or carries a value outside the value set
// is skipped (except a malformed id, which discards the report); a report that
// exceeds a limit, has an undecodable text value or an unknown state is
// discarded whole.
func parseProgramReport(body []byte) (programReport, bool) {
	if len(body) > maxProgramStatusReport {
		return programReport{}, false
	}
	var (
		idValue, stateValue, kindValue, progressValue, appValue, titleValue, msgValue []byte
		hasTitle, hasMsg                                                              bool
	)
	for len(body) > 0 {
		pair := body
		if colon := bytes.IndexByte(body, ':'); colon >= 0 {
			pair, body = body[:colon], body[colon+1:]
		} else {
			body = nil
		}
		equal := bytes.IndexByte(pair, '=')
		if equal < 0 {
			continue
		}
		key := trimProgramSpace(pair[:equal])
		value := trimProgramSpace(pair[equal+1:])
		if len(key) > maxProgramStatusKey {
			return programReport{}, false
		}
		if len(key) == 0 || !validProgramKey(key) {
			continue
		}
		if !validProgramValue(value) {
			if bytes.Equal(key, []byte("id")) {
				return programReport{}, false
			}
			continue
		}
		switch string(key) {
		case "id":
			if len(value) > maxProgramStatusID || !validProgramID(value) {
				return programReport{}, false
			}
			idValue = value
		case "state":
			stateValue = value
		case "kind":
			kindValue = value
		case "progress":
			progressValue = value
		case "app":
			if len(value) > maxProgramStatusApp {
				return programReport{}, false
			}
			appValue = value
		case "title":
			if len(value) > maxProgramStatusTitleEnc {
				return programReport{}, false
			}
			titleValue, hasTitle = value, true
		case "msg":
			if len(value) > maxProgramStatusMsgEnc {
				return programReport{}, false
			}
			msgValue, hasMsg = value, true
		}
	}
	title := ""
	if hasTitle && len(titleValue) > 0 {
		var ok bool
		title, ok = decodeProgramText(string(titleValue), maxProgramStatusTitle)
		if !ok {
			return programReport{}, false
		}
	}
	message := ""
	if hasMsg && len(msgValue) > 0 {
		var ok bool
		message, ok = decodeProgramText(string(msgValue), maxProgramStatusMsg)
		if !ok {
			return programReport{}, false
		}
	}
	id := ""
	if idValue != nil {
		id = string(idValue)
	}
	stateName := string(stateValue)
	if stateName == "clear" {
		return programReport{clear: true, id: id}, true
	}
	state := ProgramStateNone
	switch stateName {
	case "idle":
		state = ProgramIdle
	case "working":
		state = ProgramWorking
	case "done":
		state = ProgramDone
	case "blocked":
		state = ProgramBlocked
	case "error":
		state = ProgramError
	default:
		return programReport{}, false
	}
	kind := ProgramKindNone
	if state == ProgramBlocked {
		switch string(kindValue) {
		case "permission":
			kind = ProgramKindPermission
		case "question":
			kind = ProgramKindQuestion
		case "auth":
			kind = ProgramKindAuth
		}
	}
	progress := 0
	hasProgress := false
	if state == ProgramWorking || state == ProgramBlocked {
		progress, hasProgress = parseProgramProgress(progressValue)
	}
	app := ""
	if len(appValue) > 0 && validProgramName(appValue) {
		app = string(appValue)
	}
	return programReport{
		id: id,
		record: programRecord{
			state:       state,
			kind:        kind,
			progress:    progress,
			hasProgress: hasProgress,
			app:         app,
			title:       title,
			message:     message,
		},
	}, true
}
