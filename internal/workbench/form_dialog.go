package workbench

import (
	"math"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// A form dialog is one modal with up to a few text fields, an error line and a
// submit button, for the actions that only need a password or an address. The
// caller says what the fields are and what submitting does; the dialog does the
// rest, so each such action is a few lines instead of another dialog.

// formDialogHits is the place of the controls this file paints.
var formDialogHits = tree.Feature("form-dialog")

var (
	hitFormFieldList      = tree.Sub(formDialogHits, tree.Name("form-field"))
	hitFormSubmit         = tree.ID(formDialogHits, "form-submit")
	hitFormTest           = tree.ID(formDialogHits, "form-test")
	hitFormBack           = tree.ID(formDialogHits, "form-back")
	hitFormAlt            = tree.ID(formDialogHits, "form-alt")
	hitFormCancel         = tree.ID(formDialogHits, "form-cancel")
	hitFormClose          = tree.ID(formDialogHits, "form-close")
	hitFormCheckbox       = tree.ID(formDialogHits, "form-checkbox")
	hitFormCheckHelp      = tree.ID(formDialogHits, "form-check-help")
	hitFormFieldCheck     = tree.Sub(formDialogHits, tree.Name("form-field-check"))
	hitFormChoiceList     = tree.Sub(formDialogHits, tree.Name("form-choice"))
	hitFormChoicesDismiss = tree.ID(formDialogHits, "form-choices-dismiss")
	// formDialogScope is the form's own focus scope: while the form is trapped
	// inside it, the controls of the tools and details dialogs beneath keep
	// their scope and cannot be reached by a click or Tab.
	formDialogScope = tree.ID(formDialogHits, "scope")
)

const maxFormFields = 11

// formTextareaHeight is the height of a multiline field's slot, its title
// included: about seven rows of text under the title.
const formTextareaHeight = 190

// formField is one input of a form. A multiline field is a box of several rows
// that takes Enter as a new line, for text that is pasted whole, a private key
// for one.
type formField struct {
	label, placeholder string
	secure             bool
	multiline          bool
	// choices makes a single-line field a combobox: the name is typed or picked
	// from the list the field opens, which keeps a name the engine knows one
	// click away without taking the typing away. choiceNotes, when set, carries
	// one muted note per choice (a network's subnet and how many containers it
	// already holds).
	choices     []string
	choiceNotes map[string]string
	choicesOpen bool
	// path marks a field that holds a path: the keyboard's entry into it selects
	// the whole path, ready to be replaced (#3549, ui.SelectAllOnFocus).
	path   bool
	editor text.Editor
	// pageField and pageBound are the page field declared over the editor; row is its
	// labelled row and shown reveals a secret one. A multiline field is a page text
	// area, area, bound to the same editor; reveal is, for a secret one, the words
	// of the button that shows and hides its text.
	pageField ui.Field
	pageBound bool
	row       ui.FormFieldState
	shown     bool
	area      dialogArea
	reveal    secretWords
}

// formDialog is the open form. run is called when the user submits: it returns
// the text of an error to show (the form stays open) or "" when the work is done
// or started, which closes the form.
type formDialog struct {
	refreshLabels      func(*formDialog)
	title, description string
	submit             string
	submitLabel        func(*formDialog) string
	backLabel          string
	back               func(*State, *formDialog)
	danger             bool
	// test, if set, gives the form a button that tries what the fields say
	// without saving them. It starts its network work and returns "" at once;
	// its result comes back on the window thread.
	test        func(*State, *formDialog) string
	testRunning bool
	// testNote is what a test that went through says in the form; the status
	// line behind a dialog is not seen.
	testNote string
	// A form may ask for explicit consent after its fields. The caller owns
	// the label, explanation and saved value; the explanation is shown by the
	// help icon beside the label. Other forms have no checkbox.
	checkLabel, checkDescription string
	checked                      bool
	batchEdit                    bool
	batch                        *hostBatchEditState
	selectedFields               [maxFormFields]bool
	fields                       [maxFormFields]formField
	count                        int
	dialogError                  string
	dialogErrorSelection         ui.TextSelectionState // what the user selected of dialogError, to copy it
	scrollSerial                 uint32
	lastProblem                  string
	revealProblem                bool // a repeated submission can report the same error
	run                          func(*State, *formDialog) string
	// cancel, if set, runs instead of closing when the user cancels; a form that
	// stands between two screens uses it to go back.
	cancel      func(*State)
	cancelLabel string
	// alt, if set, adds one more action beside Cancel and Submit. The dialog
	// closes first and alt runs on the window thread; errors it finds are its
	// own to report. initial, when non-zero, changes which control starts focused.
	alt      func(*State)
	altLabel string
	initial  gfx.ID
}

func initForm(dst *formDialog, form formDialog, fields ...formField) *formDialog {
	*dst = form
	dst.count = copy(dst.fields[:], fields)
	for index := range dst.fields {
		// A field copied from another form is bound to that form's editor.
		dst.fields[index].pageBound, dst.fields[index].shown = false, false
	}
	dst.dialogError = ""
	dst.testRunning = false
	return dst
}

// openForm shows a form on the main workbench window. The fields are copied in;
// use the returned form to preset their text.
func (state *State) openForm(form formDialog, fields ...formField) *formDialog {
	state.formSerial++
	initForm(&state.form, form, fields...)
	state.modal = modalForm
	return &state.form
}

// openPanelForm shows a form in the detached panel window currently handling
// an event, or on the main workbench window when invoked from a docked panel.
func (state *State) openPanelForm(form formDialog, fields ...formField) *formDialog {
	if w := state.moduleWindows.detachedOwner; w != nil && !w.closed && w.owner == state {
		return w.openForm(form, fields...)
	}
	return state.openForm(form, fields...)
}

// value is the trimmed-free text of field index.
func (form *formDialog) value(index int) string {
	if index < 0 || index >= form.count {
		return ""
	}
	return form.fields[index].editor.String()
}

func (form *formDialog) set(index int, value string) {
	form.fields[index].editor = text.Editor{}
	form.fields[index].editor.Insert(value)
}

// slotHeight is the room field index takes in the dialog, its title and the gap
// below it included.
func (form *formDialog) slotHeight(theme *base.Theme, index int) float32 {
	field := &form.fields[index]
	height := dialogRowHeight(theme)
	if field.multiline {
		height = formTextareaHeight + 4
	}
	return height
}

// formChoiceRowsMax is how many of a field's choices are shown at once; the rest
// are scrolled to.
const (
	formChoiceRowHeight = float32(32)
	formChoiceRowsMax   = 6
	formChoicePanelPad  = float32(4)
	formChoiceRowGap    = float32(2)
)

func (form *formDialog) multilineField(hit gfx.ID) *formField {
	if hit.Scope() != hitFormFieldList {
		return nil
	}
	index := int(uint32(item(hit)))
	if index < 0 || index >= form.count {
		return nil
	}
	if field := &form.fields[index]; field.multiline {
		return field
	}
	return nil
}

func (form *formDialog) editor(hit gfx.ID) *text.Editor {
	if hit.Scope() != hitFormFieldList {
		return nil
	}
	index := int(uint32(item(hit)))
	if index < 0 || index >= form.count {
		return nil
	}
	return &form.fields[index].editor
}

// multilineField is the field that has the focus when it is a multiline one.
func (state *State) multilineField(hit gfx.ID) *formField {
	if state.modal != modalForm {
		return nil
	}
	return state.form.multilineField(hit)
}

func (state *State) formEditor(hit gfx.ID) *text.Editor {
	return state.form.editor(hit)
}

func (state *State) clickForm(id gfx.ID) {
	if id.Scope() == hitFormFieldCheck && state.form.batchEdit {
		index := item(id)
		if index >= 0 && index < state.form.count {
			state.form.selectedFields[index] = !state.form.selectedFields[index]
		}
		return
	}
	switch id {
	case hitFormCheckbox:
		if state.form.checkLabel != "" {
			state.form.checked = !state.form.checked
		}
	case hitFormSubmit:
		state.submitForm()
	case hitFormTest:
		if message := state.startFormTest(); message != "" {
			state.form.dialogError = message
			state.form.revealProblem = true
		}
	case hitFormBack:
		if state.form.back != nil {
			form := state.form
			state.clearFormTestStatus()
			state.closeModal()
			form.back(state, &form)
		}
	case hitFormAlt:
		alt := state.form.alt
		state.clearFormTestStatus()
		state.closeModal()
		if alt != nil {
			alt(state)
		}
	case hitFormCancel, hitFormClose:
		cancel := state.form.cancel
		state.clearFormTestStatus()
		state.closeModal()
		if cancel != nil {
			cancel(state)
		}
	}
}

// startFormTest runs the form's optional test without saving. The form stays
// open; the test's asynchronous result also stays in this exact form.
func (state *State) startFormTest() string {
	if state.form.test == nil || state.form.testRunning {
		return ""
	}
	message := state.form.test(state, &state.form)
	if message != "" {
		return message
	}
	state.form.testRunning = true
	state.form.dialogError, state.form.testNote = "", ""
	state.status = state.messages.Tools.SyncTestRunning
	return ""
}

// clearFormTestStatus takes "testing" off the status line when no result is
// going to replace it.
func (state *State) clearFormTestStatus() {
	if state.status == state.messages.Tools.SyncTestRunning {
		state.status = ""
	}
}

// finishFormTest reports an asynchronous form test in the open form. A closed
// or replaced form drops the stale result.
func (state *State) finishFormTest(serial uint32, err error) {
	if state.modal != modalForm || state.formSerial != serial {
		state.clearFormTestStatus()
		return
	}
	state.form.testRunning = false
	state.form.revealProblem = true
	if err != nil {
		state.clearFormTestStatus()
		state.form.dialogError = state.backupErrorText(err)
		return
	}
	state.form.dialogError, state.form.testNote = "", state.messages.Tools.SyncTestOK
	state.status = state.messages.Tools.SyncTestOK
}

func (state *State) submitForm() {
	form := &state.form
	if form.run == nil {
		state.closeModal()
		return
	}
	serial := state.formSerial
	message := form.run(state, form)
	if state.formSerial != serial || state.modal != modalForm {
		return // run opened another form or dialog; that one stands
	}
	if message != "" {
		form.dialogError = message
		form.revealProblem = true
		return
	}
	state.closeModal()
}

// bodyHeight is the dialog body's height: its fields and consent box. The error
// under them, if any, adds its wrapped lines (formProblemHeight).
func (form *formDialog) bodyHeight(theme *base.Theme) float32 {
	if form.batchEdit {
		return float32((form.count+1)/2) * batchEditFieldHeight(theme)
	}
	height := float32(0)
	for index := 0; index < form.count; index++ {
		height += form.slotHeight(theme, index)
	}
	if form.checkLabel != "" {
		height += formConsentHeight
	}
	return height
}

// The form dialog's width, the room its body keeps on each side of its fields,
// and the error line under them. The error's words can be a server's or the
// network stack's and are not known when the dialog is written, so the dialog is
// sized to the lines they wrap to instead of cutting them at its edge.
const (
	formWidth       = float32(540)
	formBodyPad     = float32(4)
	formProblemLine = float32(18)
	formProblemGap  = float32(12)
	// formConsentHeight is the consent row's height: its checkbox and help
	// icon, with the room above and below them.
	formConsentHeight = float32(36)
)

// formProblemHeight is the room the error or test note under the form's fields
// takes: its gap above and as many lines as its words need at the body's width.
func (state *State) formProblemHeight(canvas *gfx.Canvas, problem string) float32 {
	return state.formProblemHeightFor(canvas, formWidth, problem)
}

func (state *State) formProblemHeightFor(canvas *gfx.Canvas, dialogWidth float32, problem string) float32 {
	if problem == "" {
		return 0
	}
	metrics := state.Theme().Metrics
	width := dialogWidth - 2*(metrics.PadSurface+metrics.GapItem) - 2*formBodyPad
	// The scratch holds the lines of a reason of ordinary length; a longer one
	// allocates, which is rare enough not to keep room for.
	var scratch [8]string
	lines := canvas.WrapLines(scratch[:0], problem, metrics.FontSizeS, gfx.WeightMedium, max(width, 1), math.MaxInt32)
	return formProblemGap + float32(len(lines))*formProblemLine
}

// formProblem is what the form says under its fields: the error of the last
// submit, or the note of a test that went through.
func (form *formDialog) formProblem() string {
	if form.dialogError != "" {
		return form.dialogError
	}
	return form.testNote
}

// problemWrapC declares a form's error under its fields: its words are the
// server's or the network stack's, not the application's, so it takes as many
// lines as the room needs. The dialog is sized with the same lines
// (formProblemHeight).
func (state *State) problemWrapC(problem string) {
	if problem != "" {
		ui.Paragraph(problem, 0).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(formProblemLine)
	}
}

// declareFormDialog declares the open form as a dialog of the page.
func (state *State) declareFormDialog() {
	state.declareFormDialogFor(&state.form, state.formSerial)
}

func (state *State) declareFormDialogFor(form *formDialog, serial uint32) {
	initial := hitFormSubmit
	if form.count > 0 {
		initial = hitFormFieldList.At(0)
	}
	if form.batchEdit {
		initial = hitFormFieldCheck.At(0)
	}
	if !form.initial.IsZero() {
		initial = form.initial
	}
	viewport := dialogViewport()
	width := min(formWidth, max(viewport.Width-32, 1))
	bodyHeight := form.bodyHeight(ui.PageTheme()) + state.formProblemHeightFor(ui.Canvas(), width, form.formProblem())
	layout := dialogContentRect(ui.Canvas(), *ui.PageTheme(), viewport, width, form.description, bodyHeight)
	// No scrim dismiss: a press beside the form must not discard its input. The
	// form stands above a details window it was opened from, which is the layer
	// the container and process details take. Its own focus scope keeps clicks
	// and Tab from reaching the dialogs or page controls beneath it.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: form.title, Description: form.description, Width: width, Height: layout.Content.Height, Layer: dialogLayer + 4,
		Scope: formDialogScope, CloseID: hitFormClose, InitialFocusID: initial,
	})
	dialog.Body(func() { state.declareFormDialogBodyFor(form, serial, bodyHeight > layout.Body.Height) })
	dialog.Footer(func() {
		cancelLabel := state.messages.Cancel
		if form.cancelLabel != "" {
			cancelLabel = form.cancelLabel
		}
		actions := []components.ButtonAction{
			{ID: hitFormCancel, Label: cancelLabel, Variant: components.ButtonSecondary},
		}
		if form.back != nil {
			actions = append(actions, components.ButtonAction{ID: hitFormBack, Label: form.backLabel, Variant: components.ButtonDefault})
		}
		if form.test != nil {
			actions = append(actions, components.ButtonAction{ID: hitFormTest, Label: state.messages.Tools.SyncTest, Variant: components.ButtonDefault, Disabled: form.testRunning})
		}
		if form.alt != nil {
			actions = append(actions, components.ButtonAction{ID: hitFormAlt, Label: form.altLabel, Variant: components.ButtonDefault})
		}
		variant := components.ButtonPrimary
		if form.danger {
			variant = components.ButtonDanger
		}
		label := form.submit
		if form.submitLabel != nil {
			label = form.submitLabel(form)
		}
		actions = append(actions, components.ButtonAction{ID: hitFormSubmit, Label: label, Variant: variant})
		state.dialogActionFooter(actions...)
	})
}

// declareFormDialogBodyFor lays out a form: its fields, its consent box and the
// error or test note under them, and paints the fields into their slots.
func (state *State) declareFormDialogBodyFor(form *formDialog, serial uint32, overflow bool) {
	problem := form.formProblem()
	var body ui.Box
	if overflow && !form.batchEdit {
		// Keep the footer fixed and scroll the fields and their feedback together.
		body = ui.Scroll().Scrollbars()
		scroll := body.ScrollState()
		if form.scrollSerial != serial {
			form.scrollSerial = serial
			scroll.ScrollTo(0)
		}
		if problem != "" && (problem != form.lastProblem || form.revealProblem) {
			scroll.ScrollToEnd()
		}
	} else {
		body = ui.Column()
	}
	form.lastProblem, form.revealProblem = problem, false
	body.Fill().PadSides(4, 4, 0, 4).Children(func() {
		if form.batchEdit {
			ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
				state.declareHostBatchEditFields()
			})
		} else {
			state.declareFormFieldsFor(form)
		}
		if form.checkLabel != "" {
			ui.Column().Height(formConsentHeight).PadSides(8, 0, 4, 0).Children(func() {
				ui.Row().Height(24).Gap(8).Items(ui.Center).Children(func() {
					ui.Checkbox(state.pageFlag(form.checked), form.checkLabel).Hit(hitFormCheckbox, form.checkLabel)
					if form.checkDescription != "" {
						// The hit carries the explanation as its hint; the window tooltip
						// opens it beside the icon where it covers neither fields nor actions.
						ui.Icon(lucideIcons[iconHelp]).Size(16, 16).Muted().Shrink(0).
							HitWith(hitFormCheckHelp, form.checkDescription, gfx.HitOptions{SkipFocus: true, Hint: form.checkDescription})
					}
				})
			})
		}
		state.problemWrapC(form.dialogError)
		if form.dialogError == "" && form.testNote != "" {
			ui.Paragraph(form.testNote, 0).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.success).LineHeight(formProblemLine)
		}
	})
}

// declareFormFields declares the form's fields, each in the slot slotHeight
// reserves for it. Every surface that shows a form declares them here, so a field
// is the same labelled row wherever the form opens.
func (state *State) declareFormFields() {
	state.declareFormFieldsFor(&state.form)
}

func (state *State) declareFormFieldsFor(form *formDialog) {
	for index := 0; index < form.count; index++ {
		field := &form.fields[index]
		if field.multiline {
			height := form.slotHeight(ui.PageTheme(), index) - 4
			ui.Column().Height(height).Shrink(0).MarginSides(0, 0, 4, 0).Children(func() {
				field.area.declare(state, hitFormFieldList.At(index), &field.editor, field.label, field.placeholder, height, field.reveal)
			})
		} else {
			state.declareFormFieldFor(form, index)
		}
	}
}

// declareFormChoices opens a field's choices as a popover under it, as a
// select's list hangs under its field: the values the user can pick instead of
// typing, scrolled when there are more than fit. The form's own height does
// not change, and the list opens over whatever stands behind the dialog.
func (state *State) declareFormChoices(index int, anchor ui.Box) {
	state.declareFormChoicesFor(&state.form, index, anchor)
}

func (state *State) declareFormChoicesFor(form *formDialog, index int, anchor ui.Box) {
	field := &form.fields[index]
	choices := field.choices
	if !field.choicesOpen || len(choices) == 0 {
		return
	}
	opens := true
	ui.Popover(anchor, &opens, ui.PopoverSpec{
		Scope: hitFormChoicesDismiss, DismissID: hitFormChoicesDismiss,
		Side: components.PopoverBottom, Align: ui.Start, Offset: 4,
		MatchAnchorWidth: true, Padding: formChoicePanelPad,
		KeepOpenOnAnchor: true, ConsumeOutsidePress: true,
	}, func() { state.declareFormChoiceListFor(form, index) })
	if !opens {
		field.choicesOpen = false
	}
}

// declareFormChoiceList is the popover's body: one row per choice, the row
// holding what the field holds marked as chosen, the rows scrolled when there
// are more than formChoiceRowsMax.
func (state *State) declareFormChoiceListFor(form *formDialog, index int) {
	field := &form.fields[index]
	choices := field.choices
	current := field.editor.String()
	pal := state.pal
	rows := min(len(choices), formChoiceRowsMax)
	height := float32(rows)*formChoiceRowHeight + float32(max(rows-1, 0))*formChoiceRowGap
	ui.Column().FillWidth().Children(func() {
		list := ui.Scroll().FillWidth().Height(height).Shrink(0)
		if len(choices) > formChoiceRowsMax {
			list = list.Scrollbars()
		}
		list.Children(func() {
			ui.Column().FillWidth().Gap(formChoiceRowGap).Children(func() {
				for rowIndex, choice := range choices {
					choice := choice
					selected := choice == current
					row := ui.Row().FillWidth().Height(formChoiceRowHeight).PadX(10).Gap(8).Items(ui.Center).Radius(6).
						Hover(ui.Look{}.Background(pal.surfaceSoft)).
						HitWith(hitFormChoiceList.At(rowIndex), choice, gfx.HitOptions{Role: gfx.RoleOption, Selected: selected})
					if selected {
						row = row.Background(pal.accentSoft)
					}
					if row.Clicked() {
						state.after(func() {
							form.set(index, choice)
							form.fields[index].choicesOpen = false
						})
					}
					row.Children(func() {
						ui.Text(choice).FontSize(metrics.FontSizeM).Color(pal.text).Ellipsis().Grow(1)
						if note := field.choiceNotes[choice]; note != "" {
							ui.Text(note).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
						}
						if selected {
							ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(pal.accent).Shrink(0)
						}
					})
				}
			})
		})
	})
}

// declareFormField declares a single-line field i of the form: a labelled row around a page
// text bound to the field's editor. A secret one has a button that reveals it.
func (state *State) declareFormField(i int) {
	state.declareFormFieldFor(&state.form, i)
}

func (state *State) declareFormFieldFor(form *formDialog, i int) {
	field, m := &form.fields[i], state.messages
	if !field.pageBound {
		field.pageField.Bind(&field.editor)
		field.pageBound = true
	}
	field.pageField.Secure = field.secure && !field.shown
	var anchor ui.Box
	ui.FormField(&field.row, field.label).FillWidth().Height(dialogRowHeight(ui.PageTheme())).Children(func() {
		opts := []ui.Option{ui.WithID(hitFormFieldList.At(i))}
		if field.path {
			opts = append(opts, ui.SelectAllOnFocus())
		}
		box := ui.TextField(&field.pageField, field.label, field.placeholder, opts...)
		// The list hangs off the field itself, not its labelled row, so the
		// panel lines up with the control's edges and leaves no seam over it.
		anchor = box
		if field.secure {
			icon, name := lucideIcons[iconEye], m.ShowSecret
			if field.shown {
				icon, name = lucideIcons[iconEyeOff], m.HideSecret
			}
			box.Action(icon, name)
			if box.ActionClicked() {
				field.shown = !field.shown
			}
		}
		if len(field.choices) > 0 {
			glyph := lucideIcons[iconChevronDown]
			if field.choicesOpen {
				glyph = lucideIcons[iconChevronUp]
			}
			box.Action(glyph, m.Tools.RemoteContainerNetworkChoices)
			if box.ActionClicked() {
				field.choicesOpen = !field.choicesOpen
				if field.choicesOpen {
					// One list at a time: opening this field's closes another's.
					for other := range form.fields[:form.count] {
						if other != i {
							form.fields[other].choicesOpen = false
						}
					}
				}
			}
		}
	})
	if len(field.choices) > 0 {
		state.declareFormChoicesFor(form, i, anchor)
	}
}
