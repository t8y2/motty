package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// Image is a picture a tool hands back: the screen of a remote desktop.
// MediaType is "image/jpeg" or "image/png".
type Image struct {
	MediaType string
	Data      []byte
}

// DesktopCapture is one screenshot of a remote desktop.
type DesktopCapture struct {
	Image    Image
	Protocol string // "VNC" or "RDP"
	// Width and Height are the remote screen's, ImageWidth and ImageHeight the
	// picture's, which shows Region of the screen scaled to fit.
	Width, Height           int
	ImageWidth, ImageHeight int
	Region                  tools.DesktopRegion
}

// DesktopActResult is how far a desktop_act got.
type DesktopActResult struct {
	Completed int
	// Stopped says why the steps ended before the last, "" when all of them
	// ran: the user took over, the desktop changed size or went out of sight.
	Stopped string
	// Capture is the screen after the steps, nil when none was asked for or
	// none could be taken.
	Capture *DesktopCapture
}

// DesktopBackend is a Backend that shows and works remote desktops. A backend
// without a window (the standalone agent server) does not implement it.
type DesktopBackend interface {
	DesktopScreenshot(ctx context.Context, args tools.DesktopScreenshotArgs) (DesktopCapture, error)
	DesktopAct(ctx context.Context, args tools.DesktopActArgs) (DesktopActResult, error)
}

const (
	maxDesktopPendingRunes    = 8 << 10
	maxDesktopPendingSessions = 64
)

type desktopPending struct {
	text       []rune
	cursor     int
	killRing   []rune
	preserved  risk.Assessment
	overflowed bool
	uncertain  bool
	clicked    bool
}

func (p *desktopPending) empty() bool {
	return len(p.text) == 0 && p.preserved.Level < risk.High && !p.overflowed && !p.uncertain
}

func (p *desktopPending) clone() desktopPending {
	if p.empty() && len(p.killRing) == 0 {
		return desktopPending{}
	}
	preserved := p.preserved
	if len(preserved.Reasons) > 0 {
		preserved.Reasons = append([]string(nil), preserved.Reasons...)
	}
	return desktopPending{
		text:       append([]rune(nil), p.text...),
		cursor:     min(max(0, p.cursor), len(p.text)),
		killRing:   append([]rune(nil), p.killRing...),
		preserved:  preserved,
		overflowed: p.overflowed,
		uncertain:  p.uncertain,
		clicked:    p.clicked,
	}
}

func (p *desktopPending) preserveCurrentRisk() {
	if len(p.text) == 0 {
		return
	}
	command := strings.TrimRight(string(p.text), "\r\n")
	if strings.TrimSpace(command) == "" {
		return
	}
	rated := risk.Classify(command)
	if rated.Level < risk.High {
		return
	}
	if rated.Level > p.preserved.Level {
		p.preserved = rated
	} else if rated.Level == p.preserved.Level && p.preserved.Safer == "" && rated.Safer != "" {
		p.preserved.Safer = rated.Safer
	}
}

func (p *desktopPending) insertRunes(rs ...rune) {
	if len(rs) == 0 {
		return
	}
	if p.clicked {
		// A click while unsubmitted text was present may have moved the caret
		// inside that text or switched to another field; preserve the earlier
		// text on its own line and flag the edit as uncertain.
		p.uncertain = true
		p.clicked = false
		if len(p.text) > 0 && p.text[len(p.text)-1] != '\n' {
			p.text = append(p.text, '\n')
		}
		p.cursor = len(p.text)
	}
	p.cursor = min(max(0, p.cursor), len(p.text))
	p.text = append(p.text, rs...)
	copy(p.text[p.cursor+len(rs):], p.text[p.cursor:])
	copy(p.text[p.cursor:], rs)
	p.cursor += len(rs)
	if len(p.text) > maxDesktopPendingRunes {
		drop := len(p.text) - maxDesktopPendingRunes
		p.overflowed = true
		p.text = append(p.text[:0], p.text[drop:]...)
		p.cursor = max(0, p.cursor-drop)
	}
}

func (p *desktopPending) setKillRing(rs []rune) {
	if len(rs) > maxDesktopPendingRunes {
		rs = rs[len(rs)-maxDesktopPendingRunes:]
	}
	p.killRing = append(p.killRing[:0], rs...)
}

// Consent is the set of remote desktops whose screen the user agreed to send
// to the model, and remembers bounded unsubmitted desktop typing per session
// across desktop_act calls. The zero value is empty; a nil Consent remembers
// nothing.
type Consent struct {
	mu       sync.Mutex
	sessions map[string]bool
	pending  map[string]desktopPending
}

// NewConsent returns an empty set.
func NewConsent() *Consent { return &Consent{} }

func (c *Consent) has(session string) bool {
	if c == nil || session == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[session]
}

// add remembers session. The default session ("") is not remembered: on the
// window's MCP server it is whatever desktop is active at the time.
func (c *Consent) add(session string) {
	if c == nil || session == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions == nil {
		c.sessions = make(map[string]bool)
	}
	c.sessions[session] = true
}

func (c *Consent) pendingInput(session string) desktopPending {
	if c == nil {
		return desktopPending{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending[session]
	return p.clone()
}

func (c *Consent) setPendingInput(session string, p desktopPending) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p.empty() && len(p.killRing) == 0 {
		delete(c.pending, session)
		return
	}
	if c.pending == nil {
		c.pending = make(map[string]desktopPending)
	}
	if _, exists := c.pending[session]; !exists && len(c.pending) >= maxDesktopPendingSessions {
		for k := range c.pending {
			delete(c.pending, k)
			break
		}
	}
	c.pending[session] = p.clone()
}

const desktopScreenReason = "The remote screen is sent to the model provider, with everything it shows"

func (g Gate) runDesktopTool(ctx context.Context, name string, raw []byte) Result {
	backend, ok := g.Backend.(DesktopBackend)
	if !ok {
		return Result{Text: "remote desktops are not available here", IsError: true}
	}
	switch name {
	case tools.NameDesktopScreenshot:
		args, err := tools.DecodeDesktopScreenshot(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		if !g.Consent.has(args.Session) {
			assessment := risk.Assessment{Level: risk.Medium, Reasons: []string{desktopScreenReason}}
			if denied := g.ask(ctx, name, tools.Read, args.Session, "screenshot", assessment); denied != nil {
				return *denied
			}
			g.Consent.add(args.Session)
		}
		capture, err := backend.DesktopScreenshot(ctx, args)
		if err != nil {
			return failure(err)
		}
		return Result{Text: describeCapture(capture), Images: []Image{capture.Image}}
	case tools.NameDesktopAct:
		args, err := tools.DecodeDesktopAct(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		initial := g.Consent.pendingInput(args.Session)
		assessment, always, nextPending := desktopActRisk(initial, args.Actions)
		if args.Screenshot && !g.Consent.has(args.Session) {
			assessment.Reasons = append(assessment.Reasons, desktopScreenReason)
		}
		if denied := g.askAs(ctx, always, name, tools.Input, args.Session, DesktopActSummary(args.Actions), assessment); denied != nil {
			return *denied
		}
		// Letting the steps run lets the screen after them be seen.
		g.Consent.add(args.Session)
		result, err := backend.DesktopAct(ctx, args)
		if err != nil {
			return failure(err)
		}
		if result.Completed < len(args.Actions) {
			completed := max(0, result.Completed)
			_, _, nextPending = desktopActRisk(initial, args.Actions[:completed])
		}
		g.Consent.setPendingInput(args.Session, nextPending)
		var text strings.Builder
		fmt.Fprintf(&text, "Ran %d of %d steps.", result.Completed, len(args.Actions))
		if result.Stopped != "" {
			text.WriteString(" Stopped: " + result.Stopped + ".")
		}
		out := Result{IsError: result.Stopped != ""}
		if result.Capture != nil {
			text.WriteString("\n" + describeCapture(*result.Capture))
			out.Images = []Image{result.Capture.Image}
		}
		out.Text = text.String()
		return out
	}
	return Result{Text: "unknown tool " + name, IsError: true}
}

// describeCapture tells the model what the picture shows and how a point in it
// maps to the coordinates desktop_act takes.
func describeCapture(c DesktopCapture) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s remote desktop, screen %dx%d. Picture %dx%d of ", c.Protocol, c.Width, c.Height, c.ImageWidth, c.ImageHeight)
	r := c.Region
	if r == tools.FullDesktop() {
		fmt.Fprintf(&b, "the whole screen: picture pixel (px, py) is at x = px*1000/%d, y = py*1000/%d in desktop_act coordinates.", c.ImageWidth, c.ImageHeight)
	} else {
		fmt.Fprintf(&b, "the region x=%d y=%d width=%d height=%d (thousandths of the screen): picture pixel (px, py) is at x = %d + px*%d/%d, y = %d + py*%d/%d in desktop_act coordinates.",
			r.X, r.Y, r.Width, r.Height, r.X, r.Width, c.ImageWidth, r.Y, r.Height, c.ImageHeight)
	}
	return b.String()
}

// DesktopActRisk rates a desktop_act. Working a desktop is a medium action. A
// system chord is high and is asked about even where the scope runs high
// actions unasked: what it does cannot be seen in the steps. Text typed and
// then entered is rated as the command it may be, when that is high or worse;
// where it lands (a terminal, a search box) cannot be known.
func DesktopActRisk(actions []tools.DesktopAction) (risk.Assessment, bool) {
	assessment, always, _ := desktopActRisk(desktopPending{}, actions)
	return assessment, always
}

func desktopActRisk(initial desktopPending, actions []tools.DesktopAction) (risk.Assessment, bool, desktopPending) {
	assessment := risk.Assessment{Level: risk.Medium, Reasons: []string{"Works the remote desktop with the mouse and keyboard"}}
	always := false
	raise := func(level risk.Level, reasons ...string) {
		if level > assessment.Level {
			assessment.Level = level
		}
		assessment.Reasons = append(assessment.Reasons, reasons...)
	}
	rateCommand := func(command string) {
		command = strings.TrimRight(command, "\r\n")
		if strings.TrimSpace(command) == "" {
			return
		}
		if rated := risk.Classify(command); rated.Level >= risk.High {
			raise(rated.Level, rated.Reasons...)
			if rated.Safer != "" && assessment.Safer == "" {
				assessment.Safer = rated.Safer
			}
		}
	}
	pending := initial.clone()
	flushPending := func() {
		if pending.overflowed {
			raise(risk.High, "very long typed command cannot be reviewed reliably")
		}
		if pending.uncertain {
			raise(risk.High, "typed command was edited after an uncertain pointer or key action")
		}
		if pending.preserved.Level >= risk.High {
			raise(pending.preserved.Level, pending.preserved.Reasons...)
			if pending.preserved.Safer != "" && assessment.Safer == "" {
				assessment.Safer = pending.preserved.Safer
			}
		}
		if len(pending.text) > 0 {
			rateCommand(string(pending.text))
		}
		killRing := pending.killRing
		pending = desktopPending{killRing: killRing}
	}
	for _, action := range actions {
		switch action.Kind {
		case tools.DesktopClick, tools.DesktopDrag:
			// A click or drag may leave the existing input intact in the same
			// terminal or move the caret within it; never discard pending text.
			if !pending.empty() {
				pending.clicked = true
			}
		case tools.DesktopKeyPress:
			if reason := tools.DesktopKeyRisk(action.Key); reason != "" {
				raise(risk.High, reason)
				always = true
			}
			key := action.Key
			switch {
			case key.Name == "Enter",
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'm'}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'j'}):
				flushPending()
			case key == (tools.DesktopKey{Name: "Left"}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'b'}):
				if pending.clicked {
					pending.uncertain = true
				} else if pending.cursor > 0 {
					pending.cursor--
				}
			case key == (tools.DesktopKey{Name: "Right"}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'f'}):
				if pending.clicked {
					pending.uncertain = true
				} else if pending.cursor < len(pending.text) {
					pending.cursor++
				}
			case key == (tools.DesktopKey{Name: "Home"}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'a'}):
				if pending.clicked {
					pending.uncertain = true
				} else {
					pending.cursor = 0
				}
			case key == (tools.DesktopKey{Name: "End"}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'e'}):
				if pending.clicked {
					pending.uncertain = true
				} else {
					pending.cursor = len(pending.text)
				}
			case key == (tools.DesktopKey{Name: "Backspace"}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'h'}):
				if pending.clicked {
					pending.uncertain = true
				} else if pending.cursor > 0 {
					pending.text = append(pending.text[:pending.cursor-1], pending.text[pending.cursor:]...)
					pending.cursor--
				}
			case key == (tools.DesktopKey{Name: "Delete"}),
				key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'd'}):
				if pending.clicked {
					pending.uncertain = true
				} else if pending.cursor < len(pending.text) {
					pending.text = append(pending.text[:pending.cursor], pending.text[pending.cursor+1:]...)
				}
			case key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'k'}):
				if pending.clicked {
					pending.uncertain = true
				} else {
					// Shell-specific kill chords may be no-ops in Windows/GUI
					// apps, so preserve any high/critical risk before mutating.
					pending.preserveCurrentRisk()
					pending.setKillRing(pending.text[pending.cursor:])
					pending.text = pending.text[:pending.cursor]
				}
			case key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'u'}):
				if pending.clicked {
					pending.uncertain = true
				} else {
					pending.preserveCurrentRisk()
					pending.setKillRing(pending.text[:pending.cursor])
					pending.text = append(pending.text[:0], pending.text[pending.cursor:]...)
					pending.cursor = 0
				}
			case key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'w'}):
				if pending.clicked {
					pending.uncertain = true
				} else {
					pending.preserveCurrentRisk()
					s := pending.cursor
					for s > 0 && (pending.text[s-1] == ' ' || pending.text[s-1] == '\t') {
						s--
					}
					for s > 0 && pending.text[s-1] != ' ' && pending.text[s-1] != '\t' {
						s--
					}
					pending.setKillRing(pending.text[s:pending.cursor])
					pending.text = append(pending.text[:s], pending.text[pending.cursor:]...)
					pending.cursor = s
				}
			case key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 't'}):
				if pending.clicked {
					pending.uncertain = true
				} else if len(pending.text) >= 2 && pending.cursor > 0 {
					if pending.cursor == len(pending.text) {
						pending.text[pending.cursor-2], pending.text[pending.cursor-1] = pending.text[pending.cursor-1], pending.text[pending.cursor-2]
					} else {
						pending.text[pending.cursor-1], pending.text[pending.cursor] = pending.text[pending.cursor], pending.text[pending.cursor-1]
						pending.cursor++
					}
				}
			case key == (tools.DesktopKey{Mods: tools.DesktopControl, Rune: 'y'}):
				if len(pending.killRing) > 0 {
					pending.insertRunes(pending.killRing...)
				} else if !pending.empty() {
					pending.uncertain = true
				}
			case key == (tools.DesktopKey{Name: "Tab"}):
				pending.insertRunes('\t')
			case key.Name == "" && (key.Mods == 0 || key.Mods == tools.DesktopShift):
				pending.insertRunes(key.Rune)
			case key.Name == "Shift" || key.Name == "Ctrl" || key.Name == "Alt" || key.Name == "Meta" || key.Name == "CapsLock":
				// Lone modifier presses do not alter pending input.
			default:
				// Unmodelled navigation or editing chords may leave or modify
				// existing input in the application; preserve pending text and
				// treat subsequent submission conservatively.
				if !pending.empty() {
					pending.uncertain = true
				}
			}
		case tools.DesktopType:
			normalized := strings.ReplaceAll(strings.ReplaceAll(action.Text, "\r\n", "\n"), "\r", "\n")
			parts := strings.Split(normalized, "\n")
			for idx, part := range parts {
				if part != "" {
					pending.insertRunes([]rune(part)...)
				}
				if idx < len(parts)-1 {
					flushPending()
				}
			}
		}
	}
	return assessment, always, pending
}

// DesktopActSummary is the steps as the user approves them, one per line, with
// places as percentages of the screen.
func DesktopActSummary(actions []tools.DesktopAction) string {
	at := func(x, y int) string { return percent(x) + ", " + percent(y) }
	var b strings.Builder
	for index, action := range actions {
		if index > 0 {
			b.WriteByte('\n')
		}
		switch action.Kind {
		case tools.DesktopClick:
			verb := "click"
			switch action.Count {
			case 2:
				verb = "double-click"
			case 3:
				verb = "triple-click"
			}
			if action.Button != tools.DesktopButtonLeft {
				verb = action.Button.String() + " " + verb
			}
			if action.Mods != 0 {
				verb = strings.TrimSuffix(tools.DesktopKey{Mods: action.Mods}.String(), "+") + "+" + verb
			}
			b.WriteString(verb + " at " + at(action.X, action.Y))
		case tools.DesktopMove:
			b.WriteString("move to " + at(action.X, action.Y))
		case tools.DesktopDrag:
			verb := "drag"
			if action.Button != tools.DesktopButtonLeft {
				verb = action.Button.String() + " " + verb
			}
			b.WriteString(verb + " from " + at(action.X, action.Y) + " to " + at(action.ToX, action.ToY))
		case tools.DesktopScroll:
			b.WriteString("scroll at " + at(action.X, action.Y))
			if action.DY != 0 {
				b.WriteString(notches(action.DY, "down", "up"))
			}
			if action.DX != 0 {
				b.WriteString(notches(action.DX, "right", "left"))
			}
		case tools.DesktopType:
			quoted, _ := json.Marshal(action.Text)
			b.WriteString("type " + string(quoted))
		case tools.DesktopKeyPress:
			b.WriteString("key " + action.Key.String())
		case tools.DesktopWait:
			b.WriteString("wait " + strconv.Itoa(action.WaitMS) + " ms")
		}
	}
	return b.String()
}

func percent(thousandths int) string {
	return strconv.FormatFloat(float64(thousandths)/10, 'f', -1, 64) + "%"
}

func notches(n int, positive, negative string) string {
	direction := positive
	if n < 0 {
		direction, n = negative, -n
	}
	return " " + direction + " " + strconv.Itoa(n)
}

// DesktopSessionError is the answer to a terminal or file tool aimed at a
// remote desktop.
func DesktopSessionError(id, protocol string) error {
	return fmt.Errorf("session %s is a %s remote desktop: it has no terminal or files; use desktop_screenshot and desktop_act", id, protocol)
}

// refuseDesktop turns away a terminal or file tool aimed at a remote desktop
// of this request, which knows what each of its sessions is. The window's MCP
// server has no such list; its backend gives the same answer.
func (g Gate) refuseDesktop(name string, raw []byte) error {
	if g.Target == nil {
		return nil
	}
	switch name {
	case tools.NameListSessions, tools.NameListHosts, tools.NameToolOutputRead:
		return nil
	}
	var args struct {
		Session  string   `json:"session"`
		Sessions []string `json:"sessions"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return nil // the tool's own decoder reports it
	}
	ids := args.Sessions
	if len(ids) == 0 {
		ids = []string{args.Session}
	}
	for _, selector := range ids {
		// The model names a session as tab:<number> or session:<id> as well as
		// by its ID, so the selector is resolved the way the tool will resolve
		// it. One that does not resolve is the tool's own error to report.
		id, err := g.ResolveSession(selector)
		if err != nil {
			continue
		}
		info := *g.Target
		if id != "" && id != g.Target.ID {
			info = SessionInfo{}
			for _, reference := range g.References {
				if reference.ID == id {
					info = reference
				}
			}
		}
		if info.Desktop != "" {
			return DesktopSessionError(info.ID, info.Desktop)
		}
	}
	return nil
}
