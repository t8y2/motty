package workbench

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

// chooseTabMenuCopyRow chooses one of the tab menu's copy actions, which the
// menu holds in its copy-info submenu. The menu is already open; the action
// runs as the submenu row would defer it, and the menu closes with the choice.
func chooseTabMenuCopyRow(t *testing.T, state *State, id gfx.ID) {
	t.Helper()
	if !state.tabMenu.open {
		t.Fatal("the tab menu is not open")
	}
	state.chooseTabMenu(id)
	state.tabMenu.open = false
}

func TestSessionIDUIUsesTheDesktopMCPIdentityAcrossWindows(t *testing.T) {
	first, _, _, _ := liveSession(t)
	second := threeVisiblePaneState(t)
	if first.sessions[0].ID != second.sessions[0].ID {
		t.Fatal("the two windows must have an overlapping local session ID")
	}
	hub := NewAIHub(first.options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(first, nil)
	hub.Add(second, nil)
	copyText := func(state *State) *string {
		var copied string
		state.options.SetClipboardText = func(text string) error { copied = text; return nil }
		return &copied
	}
	firstCopy, secondCopy := copyText(first), copyText(second)
	workspace := first.deck.ActiveWorkspace()
	tab := hitTabList.At(int(workspace))
	size := gfx.Size{Width: 1400, Height: 900}
	readHint := func() string {
		t.Helper()
		canvas, _ := paintAt(first, size)
		return panelHit(t, canvas, tab).Hint
	}
	for _, orientation := range []tabOrientation{tabsHorizontal, tabsVertical} {
		first.setTabOrientation(orientation)
		canvas, _ := paintAt(first, size)
		hit := panelHit(t, canvas, tab)
		if !canvas.DeliverPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: tab,
			X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2,
		}, size, first.Paint) {
			t.Fatal("the tab did not handle the right-click")
		}
		chooseTabMenuCopyRow(t, first, hitTabMenuCopySessionID)
		for _, numbers := range []bool{false, true} {
			first.setTabNumbers(numbers)
			if hint := readHint(); *firstCopy == "" || !strings.Contains(hint, " "+*firstCopy+"\n") {
				t.Fatalf("tab hint %q does not identify the copied session %q", hint, *firstCopy)
			}
		}
	}
	// Even when a different pane has focus, the title's menu copies the
	// background pane the pointer named.
	background := second.sessions[0].ID
	if second.activeSessionID == background {
		t.Fatal("the first pane should be in the background")
	}
	pressPaneBar(t, second, background, gfx.PointerButtonSecondary, 1)
	clickPageMenuRow(t, second, second.messages.CopySessionID)
	if *secondCopy == "" || *firstCopy == *secondCopy {
		t.Fatalf("the two windows copied %q and %q", *firstCopy, *secondCopy)
	}
	for id, want := range map[string]*State{*firstCopy: first, *secondCopy: second} {
		window, local, err := hub.resolve(context.Background(), id)
		if err != nil || window.state != want || local != sessionHandle(background) {
			t.Fatalf("copied ID %q does not resolve to the selected pane", id)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result := make(chan gate.Result, 1)
	go func() { result <- hub.gate().Run(ctx, tools.NameListSessions, nil) }()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case list := <-result:
			lines := strings.Split(list.Text, "\n")
			hasSession := func(id string) bool {
				return slices.ContainsFunc(lines, func(line string) bool {
					return strings.HasPrefix(line, id+": ")
				})
			}
			if list.IsError || !hasSession(*firstCopy) || !hasSession(*secondCopy) {
				t.Fatalf("desktop MCP listed %q for clipboard IDs %q and %q", list.Text, *firstCopy, *secondCopy)
			}
			return
		case <-ticker.C:
			first.Wake()
			second.Wake()
		case <-ctx.Done():
			t.Fatal("MCP did not list sessions from both windows")
		}
	}
}
