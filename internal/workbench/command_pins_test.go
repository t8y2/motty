package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestCommandPinsDragAndRestore(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.commands.shown = true
	state.commands.sort = commandsSortName
	state.snippets.list = []snippet{{Name: "disk", Command: "df", Group: "Ops"}, {Name: "disk", Command: "du", Group: "Ops"}, {Name: "date", Command: "date"}}
	state.refreshSnippets()
	state.toggleCommandPin(0)
	state.toggleCommandPin(1)
	first, second := state.snippets.list[0].recordID, state.snippets.list[1].recordID
	before := shell.typed()
	driver := paneDriver(t, state, gfx.Size{Width: 930, Height: 620})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(driver.Paint())
	pins := &state.commands.pins
	if pins.reserve != 0 || pins.leading == 0 || !slices.Equal(state.commandDisplayOrder(), []int{2}) {
		t.Fatal("integrated strip duplicated a command or reserved an extra row")
	}
	drag := func(cancel bool) {
		t.Helper()
		from, to := hitOf(t, driver, hitCommandPin.At(0)).Bounds, hitOf(t, driver, hitCommandPin.At(1)).Bounds
		x, y := to.X+to.Width/2, to.Y+to.Height/2
		must(driver.Press(from.X+from.Width/2, y, gfx.PointerButtonPrimary))
		must(driver.Move(x, y))
		must(driver.Paint())
		if !pins.drag.Dragging() {
			t.Fatal("pin drag not active")
		}
		if cancel {
			must(driver.Key(gfx.KeyEscape, 0))
		}
		must(driver.Release(x, y, gfx.PointerButtonPrimary))
		must(driver.Paint())
		if state.composerSession().term.draftField().Text() != "" || shell.typed() != before {
			t.Fatal("drag inserted or sent a command")
		}
	}
	drag(true)
	if !slices.Equal(pins.ids, []string{first, second}) {
		t.Fatal("Esc changed order")
	}
	drag(false)
	if !slices.Equal(pins.ids, []string{second, first}) || state.snippets.list[0].recordID != first || state.commands.sort != commandsSortName {
		t.Fatal("pin drag changed library order or did not persist")
	}
	state.swapSnippetOrder(0, 2)
	if !slices.Equal(pins.indices, []int{1, 2}) {
		t.Fatal("library reorder broke references")
	}
	state.snippets.list[2].Command = "df -h /"
	state.snippets.list[2].Name = "space"
	state.refreshSnippets()
	if !state.saveResult() {
		t.Fatal("save")
	}
	reopened := newTestState(t, state.options)
	if !slices.Equal(reopened.commands.pins.ids, []string{second, first}) || !reopened.commands.composer.open {
		t.Fatalf("restore %v", reopened.commands.pins.ids)
	}
	state.setCommandsPlacement(commandsPlacementSide)
	must(driver.Paint())
	if pins.reserve != commandsBarHeight || pins.leading != 0 {
		t.Fatal("sidebar interferes with pin strip")
	}
	hitOf(t, driver, hitCommandsTag.At(2))
	b := hitOf(t, driver, hitCommandPin.At(2)).Bounds
	must(driver.Click(b.X+4, b.Y+4))
	must(driver.Paint())
	if state.composerSession().term.draftField().Text() != "df -h /" || shell.typed() != before {
		t.Fatal("pin did not insert updated command without sending")
	}
	state.deleteSnippet(1)
	if !slices.Equal(pins.ids, []string{first}) {
		t.Fatal("delete left stale references")
	}
	state.toggleCommandPin(1)
	must(driver.Paint())
	if pins.reserve != 0 || pins.leading != 0 || len(pins.ids) > 0 || len(state.snippets.list) != 2 {
		t.Fatal("unpin lost a command or left a blank strip")
	}
}

func TestCommandPinsDraftIsolation(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	state.commands.shown = false
	state.snippets.list = []snippet{
		{Name: "time", Command: "date", Run: true, Group: "Ops"},
		{Name: "param", Command: "echo {{port:22}}", Group: "Net"},
		{Name: "bound", BoundHost: "x", Command: "ls"},
		{Name: "background", Background: true, Command: "pwd"},
	}
	state.refreshSnippets()
	for i := range state.snippets.list {
		state.toggleCommandPin(i)
	}
	if !slices.Equal(state.commands.pins.indices, []int{0, 1}) {
		t.Fatal("pinned a command with a different execution policy")
	}
	s := state.composerSession()
	field := s.term.draftField()
	field.SetText("echo  | cat")
	field.Select(5, 5)
	before, other := shell.typed(), peer.typed()
	driver := paneDriver(t, state, gfx.Size{Width: 860, Height: 570})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	click := func(i int) {
		t.Helper()
		must(driver.Paint())
		r := hitOf(t, driver, hitCommandPin.At(i)).Bounds
		must(driver.Click(r.X+r.Width/2, r.Y+r.Height/2))
		must(driver.Paint())
	}
	click(0)
	if field.Text() != "echo date | cat" || !field.GetEditor().Undo() || field.Text() != "echo  | cat" {
		t.Fatalf("caret insertion or undo: %q", field.Text())
	}
	field.SetText("sudo ")
	click(1)
	if state.modal != modalSnippetVariables || !state.snippetPrompt.insert {
		t.Fatal("missing parameter prompt")
	}
	state.submitSnippetVariables()
	must(driver.Paint())
	must(driver.Type("!"))
	if field.Text() != "sudo echo 22!" {
		t.Fatalf("resolved insertion or focus: %q", field.Text())
	}
	click(1)
	state.snippets.list[1].Command = "other"
	state.submitSnippetVariables()
	if state.modal != modalSnippetVariables || state.snippetPrompt.dialogError == "" {
		t.Fatal("accepted changed command")
	}
	state.closeModal()
	field.GetEditor().SetMarkedText("候选", text.Range{})
	state.editCommandDraft(0, true)
	if !field.GetEditor().CompositionActive() || shell.typed() != before || peer.typed() != other {
		t.Fatal("insert interrupted composition or sent input")
	}
	state.setCommandHostGroup(s.savedCatalogID(), "Net")
	must(driver.Paint())
	if len(state.commands.pins.visible) != 1 || state.commands.pins.visible[0].index != 1 {
		t.Fatal("pins ignored host group")
	}
	state.toggleCommandGroupVisible("Net")
	must(driver.Paint())
	if state.commands.pins.reserve != 0 || len(state.commands.pins.ids) != 2 {
		t.Fatal("hidden pins took space or forgot order")
	}
}

func TestCommandPinsOverflowAndPolicy(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.commands.shown = true
	for range 12 {
		state.snippets.list = append(state.snippets.list, snippet{Name: "An unusually long command", Command: "date"})
	}
	state.refreshSnippets()
	for i := range 10 {
		state.toggleCommandPin(i)
	}
	p := &state.commands.pins
	driver := paneDriver(t, state, gfx.Size{Width: 780, Height: 540})
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if p.scroll == nil || p.scroll.MaxX() <= 0 || p.scroll.OffsetX <= 0 {
		t.Fatal("new pin not revealed in scrolling strip")
	}
	original := p.scroll.OffsetX
	result, handled := state.scrollCommandsBar(gfx.ScrollEvent{X: p.bounds.X + 50, Y: p.bounds.Y + 10, DeltaY: -100, Precise: true})
	if !handled || !result.Handled || p.scroll.OffsetX >= original || state.commands.offset != 0 {
		t.Fatal("pin scrolling leaked to drawer")
	}
	state.snippets.list[0].Background = true
	state.snippets.list[1].BoundHost = "host"
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.visibleCommandPin(0) || state.visibleCommandPin(1) || !slices.Contains(state.commandDisplayOrder(), 0) || !slices.Contains(state.commandDisplayOrder(), 1) {
		t.Fatal("changed execution policy removed commands or redirected input")
	}
	state.toggleComposer()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if p.leading != 0 || p.reserve != 0 || len(state.commandDisplayOrder()) != 12 {
		t.Fatal("closed composer hid drawer commands")
	}
}
