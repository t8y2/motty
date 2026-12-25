package workbench

import (
	"runtime"
	"slices"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// hostTypeChoiceHits is the place of the connection-type controls: the entry
// in the host form and the choices of the chooser page the New Host dialog
// opens on.
var hostTypeChoiceHits = tree.Feature("host-type-choice")

var (
	// hitDialogConnectionType is the form's connection-type entry: the current
	// type, leading to the chooser page where another can be picked.
	hitDialogConnectionType = tree.ID(hostTypeChoiceHits, "dialog-connection-type")
	// hitHostTypeChoice is one connection type of the chooser page, by its
	// hostConnectionType.
	hitHostTypeChoice = tree.Sub(hostTypeChoiceHits, tree.Name("host-type-choice"))
)

const (
	// hostTypeDialogWidth fits two connection-type choices a row without the
	// host form's width.
	hostTypeDialogWidth = 440
	// hostTypeChoiceColumns is the number of choices a chooser row holds; the
	// arrow keys move by it.
	hostTypeChoiceColumns = 3
	// hostTypeChoiceGap separates the chooser's heading and its rows.
	hostTypeChoiceGap = 8
	// hostTypeChoiceHeading is the line box of the chooser's heading.
	hostTypeChoiceHeading = 20
)

// connectionChoices are the connection types the chooser offers: WSL is only
// offered where it can run, or when a WSL host is what the form already shows.
func (editor *hostEditor) connectionChoices() []hostConnectionType {
	choices := hostConnectionChoices[:]
	if runtime.GOOS != "windows" && editor.protocol != protocolWSL {
		choices = choices[:len(choices)-1]
	}
	return choices
}

// declareHostTypeDialog declares the connection-type chooser page: the first
// page of the New Host dialog, and the page the form's type entry opens.
func (state *State) declareHostTypeDialog() {
	editor := &state.editor
	choices := editor.connectionChoices()
	if len(choices) == 0 {
		return
	}
	rows := (len(choices) + hostTypeChoiceColumns - 1) / hostTypeChoiceColumns
	buttonHeight := metrics.ControlHeight
	bodyHeight := hostTypeChoiceHeading + hostTypeChoiceGap + float32(rows)*buttonHeight + float32(rows-1)*hostTypeChoiceGap
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, hostTypeDialogWidth, "", bodyHeight)
	current := editor.connectionType()
	initial := hitHostTypeChoice.At(int(choices[0]))
	for _, kind := range choices {
		if kind == current {
			initial = hitHostTypeChoice.At(int(kind))
			break
		}
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: state.hostDialogTitle(), Width: hostTypeDialogWidth, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitDialogClose, InitialFocusID: initial,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(hostTypeChoiceGap).Children(func() {
			ui.Text(state.messages.FieldConnectionType).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).
				Color(state.pal.muted).LineHeight(hostTypeChoiceHeading)
			for row := 0; row < rows; row++ {
				ui.Row().FillWidth().Height(buttonHeight).Gap(hostTypeChoiceGap).Children(func() {
					for column := 0; column < hostTypeChoiceColumns; column++ {
						index := row*hostTypeChoiceColumns + column
						if index >= len(choices) {
							ui.Slot().Grow(1).Basis(0)
							continue
						}
						kind := choices[index]
						label := state.hostConnectionChoiceLabel(kind)
						button := ui.Button(label).Height(buttonHeight).Grow(1).Basis(0).
							Hit(hitHostTypeChoice.At(int(kind)), label)
						if kind == current {
							button = button.Primary()
						} else {
							button = button.Outline()
						}
					}
				})
			}
		})
	})
	dialog.Footer(func() {
		ui.Button(state.messages.Cancel).Secondary().Hit(hitDialogCancel, state.messages.Cancel)
	})
}

// declareHostConnectionEntry declares the connection-type entry of the form:
// the current type, opening the chooser page where it can be changed.
func (state *State) declareHostConnectionEntry() ui.Box {
	editor, m := &state.editor, state.messages
	label := state.hostConnectionChoiceLabel(editor.connectionType())
	var button ui.Box
	ui.Row().FillWidth().Height(34).Gap(8).Items(ui.Center).Children(func() {
		ui.Text(m.FieldConnectionType).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).
			Color(state.pal.muted).LineHeight(20)
		button = ui.Button(label).Outline().Icon(lucideIcons[iconChevronDown]).Height(32).
			Hit(hitDialogConnectionType, label)
	})
	return button
}

// openHostTypeChooser shows the connection-type chooser page over the form.
func (state *State) openHostTypeChooser() {
	editor := &state.editor
	editor.choosingType = true
	editor.identityOpen, editor.credentialOpen = false, false
	state.dialogError = ""
}

// chooseHostConnection switches the form to kind and shows it. The fields that
// belong to one protocol do not carry to another, as they did not when the
// form had a segmented choice.
func (state *State) chooseHostConnection(kind hostConnectionType) {
	editor := &state.editor
	previous := editor.connectionType()
	editor.connection = kind
	editor.applyConnection(previous)
	if editor.protocol == protocolWSL {
		ui.After(state.listWSLDistros)
	}
	editor.choosingType = false
	state.dialogError = ""
}

// clickHostType handles the connection-type entry and the choices of the
// chooser page.
func (state *State) clickHostType(id gfx.ID) bool {
	if id == hitDialogConnectionType {
		state.openHostTypeChooser()
		return true
	}
	if id.Scope() != hitHostTypeChoice {
		return false
	}
	kind := hostConnectionType(item(id))
	if slices.Contains(state.editor.connectionChoices(), kind) {
		state.chooseHostConnection(kind)
	}
	return true
}

// hostTypeKey moves the focus through the chooser's grid with the arrow keys.
func (state *State) hostTypeKey(event gfx.KeyEvent) gfx.EventResult {
	editor := &state.editor
	if state.modal != modalNewHost || !editor.choosingType || event.Release || event.Modifiers != 0 ||
		event.Target.Scope() != hitHostTypeChoice {
		return gfx.EventResult{}
	}
	choices := editor.connectionChoices()
	at := slices.Index(choices, hostConnectionType(item(event.Target)))
	if at < 0 {
		return gfx.EventResult{}
	}
	next := at
	switch event.Key {
	case gfx.KeyLeft:
		next = at - 1
	case gfx.KeyRight:
		next = at + 1
	case gfx.KeyUp:
		next = at - hostTypeChoiceColumns
	case gfx.KeyDown:
		next = at + hostTypeChoiceColumns
	default:
		return gfx.EventResult{}
	}
	if next < 0 || next >= len(choices) {
		return gfx.EventResult{Handled: true}
	}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitHostTypeChoice.At(int(choices[next])), FocusVisible: true}
}
