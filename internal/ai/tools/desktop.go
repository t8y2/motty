package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The remote desktop tools let a model look at a VNC or RDP session and work
// it with the pointer and the keyboard. Coordinates are thousandths of the
// whole remote picture, 0 at the left or top edge and 1000 at the right or
// bottom, so they do not depend on the size the screenshot was scaled to.
const (
	NameDesktopScreenshot = "desktop_screenshot"
	NameDesktopAct        = "desktop_act"

	DesktopScale           = 1000
	MaxDesktopActions      = 12
	MaxDesktopText         = 2048
	MaxDesktopWaitMS       = 3000
	MaxDesktopSettleMS     = 3000
	DefaultDesktopSettleMS = 400
	MaxDesktopScroll       = 30
	MaxDesktopClicks       = 3

	DesktopDetailStandard = "standard"
	DesktopDetailHigh     = "high"
)

// DesktopRegion is a part of the remote picture in thousandths of its size.
type DesktopRegion struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// FullDesktop is the whole picture.
func FullDesktop() DesktopRegion {
	return DesktopRegion{Width: DesktopScale, Height: DesktopScale}
}

type DesktopScreenshotArgs struct {
	Session string        `json:"session,omitempty"`
	Region  DesktopRegion `json:"region"`
	Detail  string        `json:"detail,omitempty"`
}

// DesktopActionKind is what one step of desktop_act does.
type DesktopActionKind uint8

const (
	DesktopClick DesktopActionKind = iota
	DesktopMove
	DesktopDrag
	DesktopScroll
	DesktopType
	DesktopKeyPress
	DesktopWait
)

func (kind DesktopActionKind) String() string {
	switch kind {
	case DesktopClick:
		return "click"
	case DesktopMove:
		return "move"
	case DesktopDrag:
		return "drag"
	case DesktopScroll:
		return "scroll"
	case DesktopType:
		return "type"
	case DesktopKeyPress:
		return "key"
	case DesktopWait:
		return "wait"
	}
	return "unknown"
}

// DesktopButton is a pointer button.
type DesktopButton uint8

const (
	DesktopButtonLeft DesktopButton = iota
	DesktopButtonMiddle
	DesktopButtonRight
)

func (button DesktopButton) String() string {
	switch button {
	case DesktopButtonMiddle:
		return "middle"
	case DesktopButtonRight:
		return "right"
	}
	return "left"
}

// DesktopMods is a set of modifier keys held for a click or a key.
type DesktopMods uint8

const (
	DesktopShift DesktopMods = 1 << iota
	DesktopControl
	DesktopAlt
	// DesktopMeta is the Windows key, Super, or Command on a Mac.
	DesktopMeta
)

// DesktopKey is a key with the modifiers pressed around it. Exactly one of
// Name and Rune is set: Name is a key that types no character (see
// desktopKeyNames), Rune a character key, a lower-case letter for a letter key.
type DesktopKey struct {
	Mods DesktopMods
	Name string
	Rune rune
}

// String is the key in the canonical form desktop_act accepts, such as
// "Ctrl+Shift+Escape" or "Meta+r".
func (key DesktopKey) String() string {
	var b strings.Builder
	for _, mod := range desktopModOrder {
		if key.Mods&mod.mod != 0 {
			b.WriteString(mod.name)
			b.WriteByte('+')
		}
	}
	if key.Name != "" {
		b.WriteString(key.Name)
	} else {
		b.WriteRune(key.Rune)
	}
	return b.String()
}

// DesktopAction is one step of desktop_act. Which fields mean anything follows
// Kind: X, Y for click, move and scroll (and the start of a drag), ToX, ToY the
// end of a drag, Button and Count for click, Button for drag, Mods for click,
// DX, DY the notches of a scroll (positive is right and down), Text for type,
// Key for key, WaitMS for wait.
type DesktopAction struct {
	Kind     DesktopActionKind
	X, Y     int
	ToX, ToY int
	Button   DesktopButton
	Count    int
	Mods     DesktopMods
	DX, DY   int
	Text     string
	Key      DesktopKey
	WaitMS   int
}

type DesktopActArgs struct {
	Session    string          `json:"session,omitempty"`
	Actions    []DesktopAction `json:"actions"`
	Screenshot bool            `json:"screenshot"`
	SettleMS   int             `json:"settle_ms"`
	Detail     string          `json:"detail,omitempty"`
}

var desktopSpecs = []Spec{
	{
		Name:        NameDesktopScreenshot,
		Description: "See the screen of a VNC or RDP remote desktop, which has no terminal. Returns a picture and the screen size. All coordinates are thousandths of the whole screen: x and y from 0 (left, top) to 1000 (right, bottom), whatever size the picture is. For small text, capture a region with detail \"high\".",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"region":{"type":"object","description":"Part of the screen to capture, in thousandths of the whole screen. Defaults to all of it.","properties":{` +
			`"x":{"type":"integer","minimum":0,"maximum":999},"y":{"type":"integer","minimum":0,"maximum":999},` +
			`"width":{"type":"integer","minimum":1,"maximum":1000},"height":{"type":"integer","minimum":1,"maximum":1000}},` +
			`"required":["x","y","width","height"],"additionalProperties":false},` +
			`"detail":{"type":"string","enum":["standard","high"],"default":"standard","description":"standard: at most 1280 pixels across; high: at most 1920, for dense text."}` +
			`},"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameDesktopAct,
		Description: "Work a VNC or RDP remote desktop with mouse and keyboard: 1-12 steps in order, such as click a field, type, press Enter. Aim from the latest desktop_screenshot; coordinates are thousandths of the screen. A screenshot comes back after the steps: check it before acting again. If the result says the user took over, stop and ask them. System chords are always asked about.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"actions":{"type":"array","minItems":1,"maxItems":12,"items":{"type":"object","properties":{` +
			`"type":{"type":"string","enum":["click","move","drag","scroll","type","key","wait"]},` +
			`"x":{"type":"integer","minimum":0,"maximum":1000,"description":"click, move, scroll: where; drag: where it starts."},` +
			`"y":{"type":"integer","minimum":0,"maximum":1000},` +
			`"to_x":{"type":"integer","minimum":0,"maximum":1000,"description":"drag: where it ends."},` +
			`"to_y":{"type":"integer","minimum":0,"maximum":1000},` +
			`"button":{"type":"string","enum":["left","middle","right"],"default":"left","description":"click, drag."},` +
			`"count":{"type":"integer","minimum":1,"maximum":3,"default":1,"description":"click: 2 for a double click."},` +
			`"modifiers":{"type":"array","items":{"type":"string","enum":["shift","ctrl","alt","meta"]},"uniqueItems":true,"description":"click: keys held during it. meta is Windows, Super or Command."},` +
			`"dx":{"type":"integer","minimum":-30,"maximum":30,"description":"scroll: notches right (negative: left)."},` +
			`"dy":{"type":"integer","minimum":-30,"maximum":30,"description":"scroll: notches down (negative: up)."},` +
			`"text":{"type":"string","minLength":1,"maxLength":2048,"description":"type: text typed as it is; line breaks press Enter."},` +
			`"key":{"type":"string","minLength":1,"maxLength":64,"description":"key: a key or chord such as Enter, Escape, Tab, F5, Ctrl+C, Alt+Tab, Ctrl+Shift+Escape, Meta+R."},` +
			`"ms":{"type":"integer","minimum":1,"maximum":3000,"description":"wait: milliseconds."}` +
			`},"required":["type"],"additionalProperties":false}},` +
			`"screenshot":{"type":"boolean","default":true,"description":"Return a screenshot after the steps."},` +
			`"settle_ms":{"type":"integer","minimum":0,"maximum":3000,"default":400,"description":"How long to wait after the steps before that screenshot."},` +
			`"detail":{"type":"string","enum":["standard","high"],"default":"standard"}` +
			`},"required":["actions"],"additionalProperties":false}`),
		Kind: Input,
	},
}

// IsDesktopTool reports whether name is one of the remote desktop tools. They
// need a window with the desktop on show, so a headless server leaves them out.
func IsDesktopTool(name string) bool {
	return name == NameDesktopScreenshot || name == NameDesktopAct
}

func DecodeDesktopScreenshot(raw []byte) (DesktopScreenshotArgs, error) {
	var w struct {
		Session *string        `json:"session"`
		Region  *DesktopRegion `json:"region"`
		Detail  *string        `json:"detail"`
	}
	if err := decode(raw, &w); err != nil {
		return DesktopScreenshotArgs{}, err
	}
	a := DesktopScreenshotArgs{Region: FullDesktop(), Detail: DesktopDetailStandard}
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	if w.Region != nil {
		if err := checkRegion(*w.Region); err != nil {
			return a, err
		}
		a.Region = *w.Region
	}
	if a.Detail, err = detail(w.Detail); err != nil {
		return a, err
	}
	return a, nil
}

func checkRegion(r DesktopRegion) error {
	if r.X < 0 || r.Y < 0 || r.Width < 1 || r.Height < 1 || r.X+r.Width > DesktopScale || r.Y+r.Height > DesktopScale {
		return fmt.Errorf("region must lie within the screen: x and y from 0, width and height from 1, x+width and y+height at most %d", DesktopScale)
	}
	return nil
}

func detail(p *string) (string, error) {
	if p == nil {
		return DesktopDetailStandard, nil
	}
	if *p != DesktopDetailStandard && *p != DesktopDetailHigh {
		return "", errors.New(`detail must be "standard" or "high"`)
	}
	return *p, nil
}

func DecodeDesktopAct(raw []byte) (DesktopActArgs, error) {
	var w struct {
		Session    *string           `json:"session"`
		Actions    []json.RawMessage `json:"actions"`
		Screenshot *bool             `json:"screenshot"`
		SettleMS   *int              `json:"settle_ms"`
		Detail     *string           `json:"detail"`
	}
	if err := decode(raw, &w); err != nil {
		return DesktopActArgs{}, err
	}
	a := DesktopActArgs{Screenshot: true, SettleMS: DefaultDesktopSettleMS}
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	if len(w.Actions) < 1 || len(w.Actions) > MaxDesktopActions {
		return a, fmt.Errorf("actions must hold between 1 and %d steps", MaxDesktopActions)
	}
	a.Actions = make([]DesktopAction, 0, len(w.Actions))
	for index, raw := range w.Actions {
		action, err := decodeDesktopAction(raw)
		if err != nil {
			return a, fmt.Errorf("actions[%d]: %w", index, err)
		}
		a.Actions = append(a.Actions, action)
	}
	if w.Screenshot != nil {
		a.Screenshot = *w.Screenshot
	}
	if w.SettleMS != nil {
		if *w.SettleMS < 0 || *w.SettleMS > MaxDesktopSettleMS {
			return a, fmt.Errorf("settle_ms must be between 0 and %d; to wait longer, add a wait step", MaxDesktopSettleMS)
		}
		a.SettleMS = *w.SettleMS
	}
	if a.Detail, err = detail(w.Detail); err != nil {
		return a, err
	}
	return a, nil
}

func decodeDesktopAction(raw json.RawMessage) (DesktopAction, error) {
	var w struct {
		Type      *string  `json:"type"`
		X         *int     `json:"x"`
		Y         *int     `json:"y"`
		ToX       *int     `json:"to_x"`
		ToY       *int     `json:"to_y"`
		Button    *string  `json:"button"`
		Count     *int     `json:"count"`
		Modifiers []string `json:"modifiers"`
		DX        *int     `json:"dx"`
		DY        *int     `json:"dy"`
		Text      *string  `json:"text"`
		Key       *string  `json:"key"`
		MS        *int     `json:"ms"`
	}
	if err := decode(raw, &w); err != nil {
		return DesktopAction{}, err
	}
	if w.Type == nil {
		return DesktopAction{}, errors.New("type is required")
	}
	var action DesktopAction
	// fields names what this type takes; any other field set is a mistake the
	// model should hear about rather than have ignored.
	var fields string
	switch *w.Type {
	case "click":
		action.Kind, fields = DesktopClick, "x y button count modifiers"
	case "move":
		action.Kind, fields = DesktopMove, "x y"
	case "drag":
		action.Kind, fields = DesktopDrag, "x y to_x to_y button"
	case "scroll":
		action.Kind, fields = DesktopScroll, "x y dx dy"
	case "type":
		action.Kind, fields = DesktopType, "text"
	case "key":
		action.Kind, fields = DesktopKeyPress, "key"
	case "wait":
		action.Kind, fields = DesktopWait, "ms"
	default:
		return action, fmt.Errorf("unknown type %q", *w.Type)
	}
	set := map[string]bool{
		"x": w.X != nil, "y": w.Y != nil, "to_x": w.ToX != nil, "to_y": w.ToY != nil,
		"button": w.Button != nil, "count": w.Count != nil, "modifiers": w.Modifiers != nil,
		"dx": w.DX != nil, "dy": w.DY != nil, "text": w.Text != nil, "key": w.Key != nil, "ms": w.MS != nil,
	}
	allowed := strings.Fields(fields)
	for _, name := range []string{"x", "y", "to_x", "to_y", "button", "count", "modifiers", "dx", "dy", "text", "key", "ms"} {
		if set[name] && !containsString(allowed, name) {
			return action, fmt.Errorf("%s does not take %s", *w.Type, name)
		}
	}
	point := func(name string, p *int) (int, error) {
		if p == nil {
			return 0, fmt.Errorf("%s needs %s", *w.Type, name)
		}
		if *p < 0 || *p > DesktopScale {
			return 0, fmt.Errorf("%s must be between 0 and %d", name, DesktopScale)
		}
		return *p, nil
	}
	var err error
	switch action.Kind {
	case DesktopClick, DesktopMove, DesktopDrag, DesktopScroll:
		if action.X, err = point("x", w.X); err != nil {
			return action, err
		}
		if action.Y, err = point("y", w.Y); err != nil {
			return action, err
		}
	}
	switch action.Kind {
	case DesktopClick:
		action.Count = 1
		if w.Count != nil {
			if *w.Count < 1 || *w.Count > MaxDesktopClicks {
				return action, fmt.Errorf("count must be between 1 and %d", MaxDesktopClicks)
			}
			action.Count = *w.Count
		}
		if action.Button, err = desktopButton(w.Button); err != nil {
			return action, err
		}
		for _, name := range w.Modifiers {
			mod, ok := desktopModifier(name)
			if !ok {
				return action, fmt.Errorf("unknown modifier %q (use shift, ctrl, alt or meta)", name)
			}
			action.Mods |= mod
		}
	case DesktopDrag:
		if action.ToX, err = point("to_x", w.ToX); err != nil {
			return action, err
		}
		if action.ToY, err = point("to_y", w.ToY); err != nil {
			return action, err
		}
		if action.Button, err = desktopButton(w.Button); err != nil {
			return action, err
		}
	case DesktopScroll:
		if w.DX != nil {
			action.DX = *w.DX
		}
		if w.DY != nil {
			action.DY = *w.DY
		}
		if action.DX == 0 && action.DY == 0 {
			return action, errors.New("scroll needs dx or dy")
		}
		if action.DX < -MaxDesktopScroll || action.DX > MaxDesktopScroll || action.DY < -MaxDesktopScroll || action.DY > MaxDesktopScroll {
			return action, fmt.Errorf("dx and dy must be between %d and %d", -MaxDesktopScroll, MaxDesktopScroll)
		}
	case DesktopType:
		if w.Text == nil || *w.Text == "" {
			return action, errors.New("type needs text")
		}
		if len(*w.Text) > MaxDesktopText {
			return action, fmt.Errorf("text is longer than %d bytes", MaxDesktopText)
		}
		if err := text("text", *w.Text, true); err != nil {
			return action, err
		}
		action.Text = *w.Text
	case DesktopKeyPress:
		if w.Key == nil {
			return action, errors.New("key needs key")
		}
		if action.Key, err = ParseDesktopKey(*w.Key); err != nil {
			return action, err
		}
	case DesktopWait:
		if w.MS == nil || *w.MS < 1 || *w.MS > MaxDesktopWaitMS {
			return action, fmt.Errorf("wait needs ms between 1 and %d", MaxDesktopWaitMS)
		}
		action.WaitMS = *w.MS
	}
	return action, nil
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func desktopButton(p *string) (DesktopButton, error) {
	if p == nil {
		return DesktopButtonLeft, nil
	}
	switch *p {
	case "left":
		return DesktopButtonLeft, nil
	case "middle":
		return DesktopButtonMiddle, nil
	case "right":
		return DesktopButtonRight, nil
	}
	return DesktopButtonLeft, fmt.Errorf("unknown button %q (use left, middle or right)", *p)
}

var desktopModOrder = []struct {
	mod  DesktopMods
	name string
}{{DesktopControl, "Ctrl"}, {DesktopAlt, "Alt"}, {DesktopShift, "Shift"}, {DesktopMeta, "Meta"}}

// desktopModifier reads a modifier's name as people write it in a chord.
func desktopModifier(name string) (DesktopMods, bool) {
	switch strings.ToLower(name) {
	case "shift":
		return DesktopShift, true
	case "ctrl", "control":
		return DesktopControl, true
	case "alt", "option", "opt":
		return DesktopAlt, true
	case "meta", "win", "windows", "super", "cmd", "command":
		return DesktopMeta, true
	}
	return 0, false
}

// desktopKeyNames are the keys that type no character, by the names a chord
// uses for them, in their canonical spelling.
var desktopKeyNames = map[string]string{
	"enter": "Enter", "return": "Enter", "tab": "Tab", "backspace": "Backspace",
	"escape": "Escape", "esc": "Escape", "delete": "Delete", "del": "Delete",
	"insert": "Insert", "ins": "Insert", "home": "Home", "end": "End",
	"pageup": "PageUp", "pgup": "PageUp", "pagedown": "PageDown", "pgdn": "PageDown",
	"left": "Left", "right": "Right", "up": "Up", "down": "Down",
	"capslock": "CapsLock", "menu": "Menu", "apps": "Menu",
	"space": " ", "spacebar": " ",
}

// Modifier keys pressed alone, such as Meta to open the Start menu.
var desktopModifierKeys = map[DesktopMods]string{
	DesktopShift: "Shift", DesktopControl: "Ctrl", DesktopAlt: "Alt", DesktopMeta: "Meta",
}

// ParseDesktopKey reads a key or chord: modifiers and a key joined by "+",
// such as "Enter", "Ctrl+C", "Ctrl+Shift+Escape" or "Meta". A lone modifier is
// that key pressed by itself.
func ParseDesktopKey(spec string) (DesktopKey, error) {
	if err := text("key", spec, false); err != nil {
		return DesktopKey{}, err
	}
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" || len(trimmed) > 64 {
		return DesktopKey{}, errors.New("key must name a key, such as Enter or Ctrl+C")
	}
	// A chord that ends in "+" (Ctrl++) names the plus key.
	body, plus := trimmed, strings.HasSuffix(trimmed, "+")
	if plus {
		body = strings.TrimSuffix(strings.TrimSuffix(body, "+"), "+")
	}
	var parts []string
	if body != "" {
		parts = strings.Split(body, "+")
	}
	if plus {
		parts = append(parts, "+")
	}
	var key DesktopKey
	last := strings.TrimSpace(parts[len(parts)-1])
	for _, part := range parts[:len(parts)-1] {
		mod, ok := desktopModifier(strings.TrimSpace(part))
		if !ok {
			return DesktopKey{}, fmt.Errorf("unknown modifier %q in key %q", part, spec)
		}
		key.Mods |= mod
	}
	if mod, ok := desktopModifier(last); ok {
		if key.Mods&mod != 0 {
			return DesktopKey{}, fmt.Errorf("key %q names %s twice", spec, last)
		}
		key.Name = desktopModifierKeys[mod]
		return key, nil
	}
	lower := strings.ToLower(last)
	if name, ok := desktopKeyNames[lower]; ok {
		if name == " " {
			key.Rune = ' '
		} else {
			key.Name = name
		}
		return key, nil
	}
	if len(lower) >= 2 && lower[0] == 'f' {
		if n, err := strconv.Atoi(lower[1:]); err == nil && n >= 1 && n <= 12 {
			key.Name = "F" + strconv.Itoa(n)
			return key, nil
		}
	}
	if r, size := utf8.DecodeRuneInString(last); size == len(last) && r != utf8.RuneError && unicode.IsPrint(r) {
		key.Rune = unicode.ToLower(r)
		return key, nil
	}
	return DesktopKey{}, fmt.Errorf("unknown key %q: use a character or one of Enter, Tab, Backspace, Escape, Delete, Insert, Home, End, PageUp, PageDown, Left, Right, Up, Down, F1-F12, Space, CapsLock, Menu", last)
}

// DesktopKeyRisk names why a chord is a system command rather than ordinary
// input: it reaches the remote system's security screen, closes or quits what
// is in front, locks the session, or opens a place to run programs. It returns
// "" for any other key.
func DesktopKeyRisk(key DesktopKey) string {
	has := func(mods DesktopMods) bool { return key.Mods&mods == mods }
	switch {
	case has(DesktopControl|DesktopAlt) && key.Name == "Delete":
		return "Ctrl+Alt+Delete opens the remote system's security screen"
	case has(DesktopControl|DesktopAlt) && key.Name == "End":
		return "Ctrl+Alt+End opens the security screen of a nested remote session"
	case has(DesktopControl|DesktopAlt) && key.Name == "Backspace":
		return "Ctrl+Alt+Backspace can end the remote graphical session"
	case has(DesktopControl|DesktopAlt) && strings.HasPrefix(key.Name, "F"):
		return "Ctrl+Alt+" + key.Name + " switches the remote system to a text console"
	case has(DesktopAlt) && key.Name == "F4":
		return "Alt+F4 closes the window in front, or opens the shutdown dialog"
	case has(DesktopControl|DesktopShift) && key.Name == "Escape":
		return "Ctrl+Shift+Escape opens the Task Manager"
	case has(DesktopMeta|DesktopAlt) && key.Name == "Escape":
		return "Cmd+Option+Escape opens Force Quit"
	case has(DesktopMeta) && key.Rune == 'r':
		return "Win+R opens the Run dialog"
	case has(DesktopMeta) && key.Rune == 'l':
		return "Win+L locks the remote session"
	case has(DesktopMeta) && key.Rune == 'x':
		return "Win+X opens the power user menu"
	case has(DesktopMeta) && key.Rune == 'q':
		return "Cmd+Q quits the application in front"
	}
	return ""
}
