package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/field"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/cli"
	"motty/internal/ai/store"
	"motty/internal/workbench/icons"
)

// aiFormRoot names the provider form's controls in the page it is declared in.
const aiFormRoot = "ai-form"

func (state *State) aiDiscoverCLIPath() {
	cfg := &state.ai.cfg
	if !store.IsCLIKind(cfg.kind) || strings.TrimSpace(cfg.cliPath.String()) != "" {
		return
	}
	path, err := cli.ExecutablePath(cfg.kind, "")
	cfg.cliPathMissing = err != nil
	if err != nil {
		return
	}
	cfg.cliAutoPath = path
	cfg.cliPath.Insert(path)
	cfg.cliPath.SetSelection(text.Range{Start: 0, End: cfg.cliPath.RuneCount()})
}

// bindAIFormFields points the provider form's page handles at the editors the
// application reads. The editors keep their addresses across the config's life,
// so this runs once; a closed form clears their text, not the handles.
func (cfg *aiSettingsUI) bindAIFormFields() {
	if cfg.formBound {
		return
	}
	cfg.formBound = true
	cfg.formName.Bind(&cfg.name)
	cfg.formCLIPath.Bind(&cfg.cliPath)
	cfg.formBaseURL.Bind(&cfg.baseURL)
	cfg.formModelsURL.Bind(&cfg.modelsURL)
	cfg.formProxyURL.Bind(&cfg.proxyURL)
	cfg.formAPIKey.Bind(&cfg.apiKey)
}

func (state *State) aiProviderFormGeometry() (title, description, submit string, height float32) {
	m := state.messages.AISettings
	cfg := &state.ai.cfg
	cli := store.IsCLIKind(cfg.kind)
	title, submit = m.FormAddTitle, m.FormAdd
	description = m.FormDescription
	if cli {
		description = m.CLIFormDescription
		height = 182
		if cfg.editID != "" {
			title, submit, height = m.FormEditTitle, m.FormSave, 122
			title += " (" + aiPresets[aiPresetOf(store.Provider{Kind: cfg.kind})].label + ")"
		}
		if cfg.cliAutoPath != "" && cfg.cliPath.String() == cfg.cliAutoPath {
			height += 28
		} else if cfg.cliPathMissing && strings.TrimSpace(cfg.cliPath.String()) == "" {
			height += 28
		}
		return title, description, submit, height
	}
	// Every row takes the dialog rhythm, as the forms of the other dialogs do;
	// a hint under a control adds one more line to its row.
	theme := ui.PageTheme()
	row, line := dialogRowHeight(theme), field.TextHeight(theme.Metrics)
	metrics := theme.Metrics
	presetHeight := float32(0) // a new provider can start from a preset
	if cfg.editID == "" {
		presetHeight = row
	} else {
		title, submit = m.FormEditTitle, m.FormSave
	}
	proxyHint, keyHint := float32(0), float32(0) // a kept secret is a line under its field
	if cfg.proxyHadPassword {
		proxyHint = line
	}
	if cfg.hadKey && !cfg.keySaved {
		keyHint = line
	}
	authHeight := float32(0) // only Anthropic has a choice of authentication header
	if cfg.kind == store.KindAnthropic {
		authHeight = row
	}
	formatHeight := float32(0) // only an OpenAI-compatible provider chooses a protocol
	if cfg.kind == store.KindOpenAI {
		formatHeight = row
	}
	headerHeight := float32(0) // the header rows: one per header plus the add button
	if !cli {
		// A title row, one row per editor pair, and the add button's row. The
		// form keeps at least the one blank pair ready for a new header.
		headerHeight = row + float32(len(cfg.headers))*metrics.ControlHeight + metrics.ControlHeight
	}
	// An HTTP provider can keep its model catalog discovery off.
	autoModelsHeight := row
	// name, kind, base URL, models URL, proxy and the header rows, then the
	// key. CLI forms take only their rows.
	height = 2 + presetHeight + 5*row + proxyHint + headerHeight + authHeight + formatHeight + autoModelsHeight + row + keyHint + 4
	return title, description, submit, height
}

func (state *State) declareAIProviderFormDialog() {
	if !state.aiSettingsVisible() || state.ai.cfg.dialog != aiDialogProvider {
		return
	}
	cfg := &state.ai.cfg
	cfg.bindAIFormFields()
	title, description, submit, bodyHeight := state.aiProviderFormGeometry()
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: aiProviderFormWidth, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitAISetFormClose, InitialFocusID: hitAISetFormName,
	})
	dialog.Body(func() {
		ui.Scroll().FillWidth().MaxHeight(dialogViewport().Height).Shrink(1).Scrollbars().Children(func() {
			state.declareAIProviderForm(withError(bodyHeight, cfg.formErr))
		})
	})
	dialog.Footer(func() {
		if ui.Button(state.messages.Cancel).Secondary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetFormCancel) })
		}
		if ui.Button(submit).Primary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetFormSubmit) })
		}
	})
	if dialog.Dismissed() {
		state.aiCloseDialog()
	}
}

// declareAIProviderForm declares the provider form: the preset a new provider
// starts from, then the fields and choices that provider kind needs.
func (state *State) declareAIProviderForm(height float32) {
	cfg, m := &state.ai.cfg, state.messages.AISettings
	cli := store.IsCLIKind(cfg.kind)
	kind := cfg.kind
	theme := ui.PageTheme()
	row, line := dialogRowHeight(theme), field.TextHeight(theme.Metrics)
	metrics := theme.Metrics
	ui.Column().Height(height).PadSides(2, 4, 0, 4).Children(func() {
		if cfg.editID == "" {
			state.declareAIPresetField(row)
		}
		state.aiFormField(hitAISetFormName, &cfg.formName, m.FormName, m.FormNamePH, "", row, aiFormFocusName, aiFormHelp{})
		if cli {
			hint := ""
			if cfg.cliAutoPath != "" && cfg.cliPath.String() == cfg.cliAutoPath {
				hint = m.CLIPathDetected
			} else if cfg.cliPathMissing && strings.TrimSpace(cfg.cliPath.String()) == "" {
				hint = m.CLIPathNotFound
			}
			pathHeight := row
			if hint != "" {
				pathHeight = row + line
			}
			// The CLI path is a path: the keyboard's entry into it selects the
			// whole path, so a paste replaces it (#3549).
			state.aiFormField(hitAISetFormCLIPath, &cfg.formCLIPath, m.CLIPath, m.CLIPathDefault, hint, pathHeight, aiFormFocusCLIPath, aiFormHelp{}, ui.SelectAllOnFocus())
		} else {
			cfg.formKind = kind
			if cfg.formKind != store.KindAnthropic {
				cfg.formKind = store.KindOpenAI
			}
			state.aiFormChoice(m.FormKind, aiFormHelp{}, &cfg.formKind, aiFormKindChoices[:], state.aiProviderKindLabel, row, func() { cfg.kind = cfg.formKind })
			if kind == store.KindAnthropic {
				cfg.formAuth = cfg.authStyle
				if cfg.formAuth != store.AuthStyleBearer {
					cfg.formAuth = store.AuthStyleAPIKey
				}
				state.aiFormChoice(m.FormAuth, aiFormHelp{}, &cfg.formAuth, aiFormAuthChoices[:], state.aiAuthStyleLabel, row, func() { cfg.authStyle = cfg.formAuth })
			}
			placeholder := m.FormBaseURLOpenAI
			if kind == store.KindAnthropic {
				placeholder = m.FormBaseURLClaude
			}
			state.aiFormField(hitAISetFormURL, &cfg.formBaseURL, m.FormBaseURL, placeholder, "", row, aiFormFocusURL, aiFormHelp{})
			state.aiFormField(hitAISetFormModelsURL, &cfg.formModelsURL, m.FormModelsURL, m.FormModelsURLPH, "", row, aiFormFocusModelsURL, aiFormHelp{})
			proxyHint, proxyHeight := "", row
			if cfg.proxyHadPassword {
				proxyHint, proxyHeight = m.FormProxySaved, row+line
			}
			state.aiFormField(hitAISetFormProxy, &cfg.formProxyURL, m.FormProxy, m.FormProxyPH, proxyHint, proxyHeight, aiFormFocusProxy,
				aiFormHelp{hitAISetFormProxyHelp, m.FormProxyHelp})
			// The extra request headers: one row per header, a name and the
			// value it carries, each row with a remove button, and the add
			// button after the last. Blank rows are dropped on save; the store
			// rejects a name that is not a bare token or the same name twice.
			state.aiDeclareHeaderRows(row)
			if kind == store.KindOpenAI {
				cfg.formFormat = cfg.apiFormat
				if cfg.formFormat != store.APIFormatResponses {
					cfg.formFormat = ""
				}
				route := m.FormFormatChatRoute
				if cfg.formFormat == store.APIFormatResponses {
					route = m.FormFormatResponsesRoute
				}
				state.aiFormChoice(m.FormFormat, aiFormHelp{hitAISetFormFormatHelp, route}, &cfg.formFormat, aiFormFormatChoices[:], state.aiFormatLabel, row,
					func() { cfg.apiFormat = cfg.formFormat })
			}
			// The submit reads the choice directly, so the change needs no sync.
			state.aiFormChoice(m.FormAutoModels, aiFormHelp{hitAISetFormAutoModelsHelp, m.FormAutoModelsHelp}, &cfg.formAutoModels, aiFormAutoModelsChoices[:], state.aiAutoModelsLabel, row, func() {})
			hint := ""
			keyHeight := row
			if cfg.hadKey && !cfg.keySaved {
				hint, keyHeight = m.FormKeySaved, row+line
			}
			state.aiFormKeyField(hitAISetFormKey, &cfg.formAPIKey, m.FormKey, m.FormKeyPH, hint, keyHeight, aiFormFocusKey)
		}
		if cfg.formErr != "" {
			ui.TextSelectionArea(&cfg.formErrSelection).Children(func() {
				problem := ui.Text(cfg.formErr).FontSize(metrics.FontSizeS).Color(state.pal.danger).LineHeight(18)
				if !cli {
					problem.Weight(gfx.WeightMedium)
				}
			})
		}
	})
}

// aiDeclareHeaderRows declares the extra request headers of the form: the
// section title, one row per header with its remove button, and the add
// button under the last. Each row keeps its own editors and field handles,
// so they never go stale while rows are added or removed.
func (state *State) aiDeclareHeaderRows(row float32) {
	cfg, m := &state.ai.cfg, state.messages.AISettings
	gap := ui.PageTheme().Metrics.GapItem / 2
	state.aiFormTitle(m.FormHeader, aiFormHelp{hitAISetFormHeaderHelp, m.FormHeaderHelp})
	for i, row := range cfg.headers {
		// Every element bound to one field needs its own value, so each row's
		// pair takes a value of its own above the named ones.
		nameFocus, valueFocus := aiFormFocusHeaderNames(i), aiFormFocusHeaderValues(i)
		ui.Row().FillWidth().Height(metrics.ControlHeight).Gap(6).Items(ui.Center).Children(func() {
			box := ui.TextField(&row.nameField, m.FormHeader, m.FormHeaderPH, ui.WithID(hitAISetFormHeader.At(i))).Grow(2)
			ui.FocusBind(box, &cfg.formFocus, nameFocus)
			valueBox := ui.TextField(&row.valueField, m.FormHeaderValue, m.FormHeaderValuePH, ui.WithID(hitAISetFormHeaderValue.At(i))).Grow(3)
			ui.FocusBind(valueBox, &cfg.formFocus, valueFocus)
			state.declareIconButton(hitAISetFormHeaderRemove.At(i), iconTrash, m.FormHeaderRemove, false, iconButtonQuiet).Size(26, 26).Shrink(0)
		})
	}
	ui.Row().FillWidth().Height(metrics.ControlHeight).Gap(6).Items(ui.Center).MarginSides(gap, 0, 0, 0).Children(func() {
		ui.Button(m.FormHeaderAdd).Icon(lucideIcons[iconPlus]).Outline().Hit(hitAISetFormHeaderAdd, m.FormHeaderAdd)
	})
}

// The provider picker's geometry: a row, the most rows a column shows before it
// scrolls, and the width of the dialog it hangs in. Twelve rows keep the panel
// shorter than the window it opens in, so the field stays where it was. The panel
// is as wide as the field it opens under and its columns share that width, so the
// layout works it out; nothing here repeats the dialog's.
const (
	aiPresetRowHeight   = float32(32)
	aiPresetPickerRows  = 12
	aiProviderFormWidth = float32(760)
	aiPresetPanelPad    = float32(10)
	// aiPresetPanelGap is the room between the panel's two columns, on each side
	// of the line that divides them.
	aiPresetPanelGap = float32(10)
	// aiPresetHeadingHeight is the room a column's heading takes above its list.
	aiPresetHeadingHeight = float32(22)
)

// declareAIPresetField declares the provider the form starts from: the field
// that names the chosen entry, and the picker it opens.
func (state *State) declareAIPresetField(height float32) {
	m := state.messages.AISettings
	theme := ui.PageTheme()
	metrics := theme.Metrics
	gap := metrics.GapItem / 2
	ui.Column().Height(height).Children(func() {
		ui.Text(m.FormPreset).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
		state.declareAIPresetTrigger(metrics.ControlHeight, gap)
	})
}

// declareAIPresetTrigger is the field that shows the entry the form starts from
// and opens the picker over itself, as a select does.
func (state *State) declareAIPresetTrigger(height, topGap float32) {
	cfg := &state.ai.cfg
	theme := ui.PageTheme()
	metrics := theme.Metrics
	pal := state.pal
	index := cfg.preset
	label := state.aiPresetLabel(index)
	trigger := ui.Row().FillWidth().Height(height).MarginSides(topGap, 0, 0, 0).
		PadX(10).Gap(8).Items(ui.Center).Radius(radius.control).
		Background(pal.surface).Border(1, pal.line)
	trigger.HitWith(hitAISetFormPreset, state.messages.AISettings.FormPreset, gfx.HitOptions{
		Role: gfx.RoleCombobox, Value: label, Expanded: cfg.presetOpen, Expandable: true,
	})
	trigger.Focus(ui.Look{}.Ring(metrics.FocusRing(), pal.focus))
	trigger.Children(func() {
		ui.Icon(aiPresets[index].icon).Size(16, 16).Color(pal.text).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeM).Color(pal.text).Grow(1).Ellipsis()
		ui.Icon(lucideIcons[iconChevronDown]).Size(16, 16).Color(pal.muted).Shrink(0)
	})
	state.declareAIPresetPicker(trigger)
}

// declareAIPresetPicker hangs the picker off the field: the providers Motty
// supports in one column, the sponsors in the other, each entry filling the
// form and closing the picker. The sponsors' column is there while the table
// has a sponsor.
func (state *State) declareAIPresetPicker(anchor ui.Box) {
	cfg := &state.ai.cfg
	if !cfg.presetOpen {
		return
	}
	m := state.messages.AISettings
	pal := state.pal
	opens := true
	sponsored := len(aiSponsorPresets) > 0
	rows := min(max(len(aiSupportedPresets), len(aiSponsorPresets)), aiPresetPickerRows)
	listHeight := float32(rows) * aiPresetRowHeight
	// The panel is as wide as the field it opens under, so the two line up on both
	// edges however wide the window is, and its columns share that width.
	ui.Popover(anchor, &opens, ui.PopoverSpec{
		Scope: hitAISetPresetDismiss, DismissID: hitAISetPresetDismiss, ConsumeOutsidePress: true, KeepOpenOnAnchor: true,
		Side: components.PopoverBottom, Align: ui.Start, Offset: 2,
		MatchAnchorWidth: true, Padding: aiPresetPanelPad,
	}, func() {
		ui.Row().Gap(aiPresetPanelGap).Items(ui.Start).Children(func() {
			state.declareAIPresetColumn(&cfg.presetLists[0], aiSupportedPresets, m.FormPresetSupported, listHeight)
			if sponsored {
				ui.Column().Width(1).FillHeight().Background(pal.line).Shrink(0)
				state.declareAIPresetColumn(&cfg.presetLists[1], aiSponsorPresets, m.FormPresetSponsors, listHeight)
			}
		})
		// The picker opens on the entry the form holds, so the arrows move from
		// there and Enter keeps it. The custom entry means no provider is chosen
		// yet: then the list starts at its top, where the picker's own first
		// entry is, instead of at the bottom the custom entry sits on.
		if cfg.presetFocus {
			cfg.presetFocus = false
			row := slices.Index(aiSupportedPresets, cfg.preset)
			if cfg.preset == aiPresetCustom || row < 0 {
				row = 0
			}
			list := &cfg.presetLists[0]
			list.Select(row)
			list.ScrollTo(row, ui.ListStart)
			if id := list.RowID(row); !id.IsZero() {
				ui.Canvas().RequestFocusOnce(id)
			}
		}
	})
	if !opens {
		cfg.presetOpen = false
		return
	}
	state.aiChoosePresetFromList(&cfg.presetLists[0], aiSupportedPresets)
	if sponsored {
		state.aiChoosePresetFromList(&cfg.presetLists[1], aiSponsorPresets)
	}
}

// declareAIPresetColumn declares one column of the picker: its heading and the
// list of the entries that column holds. The column takes its share of the
// panel's width.
func (state *State) declareAIPresetColumn(list *ui.ListState, indexes []int, heading string, height float32) {
	ui.Column().FillWidth().Children(func() {
		ui.Text(heading).FontSize(ui.PageTheme().Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.muted).
			LineHeight(aiPresetHeadingHeight).MarginSides(0, 0, 6, 4)
		entries := ui.List(list, len(indexes), func(row ui.ListRow) {
			state.declareAIPresetRow(row, indexes)
		}).FillWidth().Height(height)
		// A column that shows every entry needs no bar: the panel's own edge
		// already closes it.
		if float32(len(indexes))*aiPresetRowHeight > height {
			entries.Scrollbars()
		}
		entries.Label(heading)
	})
}

// declareAIPresetRow declares one entry of the picker: its mark, its name and,
// for a sponsor, the tag that says what it offers. The row keeps the list's own
// press for the keyboard, and the body the list declares inside it is the press
// that picks it, as a select's list is picked.
func (state *State) declareAIPresetRow(row ui.ListRow, indexes []int) {
	cfg := &state.ai.cfg
	if row.Index < 0 || row.Index >= len(indexes) {
		return
	}
	index := indexes[row.Index]
	preset := aiPresets[index]
	theme := ui.PageTheme()
	metrics, pal := theme.Metrics, state.pal
	label := state.aiPresetLabel(index)
	chosen := cfg.preset == index
	id := hitAISetPresetRow.At(index)
	row.Element.Height(aiPresetRowHeight).PadX(2).PadY(2).Items(ui.Center).Label(label)
	row.Element.Children(func() {
		body := ui.Row().FillWidth().Height(aiPresetRowHeight - 4).PadX(8).Gap(8).Items(ui.Center).Radius(cornerPx(4))
		body.HitWith(id, label, gfx.HitOptions{Role: gfx.RoleOption, SkipFocus: true, Selected: chosen})
		switch {
		case row.Current():
			body.Background(pal.surfaceSoft)
		case ui.Canvas() != nil && ui.Canvas().Hovered() == id:
			body.Background(pal.surfaceSoft)
		case chosen:
			body.Background(pal.accentSoft)
		}
		body.Children(func() {
			ui.Icon(preset.icon).Size(16, 16).Color(pal.text).Shrink(0)
			ui.Text(label).FontSize(metrics.FontSizeM).Color(pal.text).Grow(1).Ellipsis()
			if offer := preset.badgeText(state.language); offer != "" {
				ui.Row().Shrink(0).Height(18).PadX(6).Items(ui.Center).Radius(9).
					Background(pal.surfaceSoft).Children(func() {
					ui.Text(offer).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
				})
			}
			if chosen {
				ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(pal.muted).Shrink(0)
			}
		})
	})
}

// aiChoosePresetFromList fills the form from what Enter submitted in one of the
// picker's lists, and reports whether it did.
func (state *State) aiChoosePresetFromList(list *ui.ListState, indexes []int) bool {
	row, ok := list.Submitted()
	if !ok || row < 0 || row >= len(indexes) {
		return false
	}
	index := indexes[row]
	ui.After(func() {
		state.aiChoosePreset(index)
		state.ai.cfg.presetOpen = false
	})
	return true
}

// aiFormHelp is the note a field's title carries, when what the field takes is
// not clear from its label: a help icon after the title that shows the note
// while the pointer rests on it. A note is not where a field's state goes: what
// the form found or kept is a line under the field, the hint.
type aiFormHelp struct {
	id   gfx.ID
	text string
}

// aiFormField declares one labelled text field of the form: the title row, the
// control, and the hint under it, in the form's rhythm.
func (state *State) aiFormField(id gfx.ID, field *ui.Field, title, placeholder, hint string, height float32, focus aiFormFocus, help aiFormHelp, opts ...ui.Option) {
	theme := ui.PageTheme()
	m := theme.Metrics
	gap := m.GapItem / 2
	ui.Column().Height(height).Children(func() {
		state.aiFormTitle(title, help)
		box := ui.TextField(field, title, placeholder, append([]ui.Option{ui.WithID(id)}, opts...)...).Height(m.ControlHeight).MarginSides(gap, 0, 0, 0)
		ui.FocusBind(box, &state.ai.cfg.formFocus, focus)
		if hint != "" {
			ui.Text(hint).FontSize(m.FontSizeM).Color(theme.MutedForeground).LineHeight(m.FontSizeM+7).MarginSides(gap, 0, 0, 0)
		}
	})
}

// aiFormTitle is the title row of a field: its title, and the help icon of the
// note the title carries, if it has one.
func (state *State) aiFormTitle(title string, help aiFormHelp) {
	theme := ui.PageTheme()
	m := theme.Metrics
	rowHeight := m.FontSizeM + 4
	if help.text == "" {
		ui.Text(title).FontSize(m.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(rowHeight).Ellipsis()
		return
	}
	ui.Row().FillWidth().Height(rowHeight).Gap(m.GapItem).Items(ui.Center).Children(func() {
		ui.Text(title).FontSize(m.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(rowHeight).Ellipsis()
		// A help icon after the title, as the snippet editor's command field
		// has one: the note is the tip the pointer opens over it.
		ui.Icon(lucideIcons[iconHelp]).Size(16, 16).Muted().Shrink(0).
			HitWith(help.id, help.text, gfx.HitOptions{SkipFocus: true}).Tooltip(help.text)
	})
}

// aiFormKeyField is aiFormField for the API key, which shows bullets until its
// eye button shows the text. Where the form is filled from a sponsor, the key
// row ends with the button that opens where the sponsor's readers get a key.
func (state *State) aiFormKeyField(id gfx.ID, field *ui.Field, title, placeholder, hint string, height float32, focus aiFormFocus) {
	cfg := &state.ai.cfg
	theme := ui.PageTheme()
	m := theme.Metrics
	gap := m.GapItem / 2
	field.Secure = !cfg.formKeyShown
	ui.Column().Height(height).Children(func() {
		state.aiFormTitle(title, aiFormHelp{})
		row := ui.Row().FillWidth().Height(m.ControlHeight).MarginSides(gap, 0, 0, 0).Items(ui.Center)
		if _, ok := state.aiSponsorPreset(); ok {
			row.Gap(m.GapItem)
		}
		row.Children(func() {
			box := ui.TextField(field, title, placeholder, ui.WithID(id)).Grow(1)
			ui.FocusBind(box, &state.ai.cfg.formFocus, focus)
			icon, label := lucideIcons[iconEye], state.messages.ShowSecret
			if cfg.formKeyShown {
				icon, label = lucideIcons[iconEyeOff], state.messages.HideSecret
			}
			box.Action(icon, label)
			if box.ActionClicked() {
				cfg.formKeyShown = !cfg.formKeyShown
				if state.options.Invalidate != nil {
					state.options.Invalidate()
				}
			}
			if sponsor, ok := state.aiSponsorPreset(); ok {
				label := state.messages.AISettings.FormGetKey
				getKey := ui.Button(label).Icon(icons.ExternalLink).Outline().Height(m.ControlHeight).Shrink(0).
					Hit(hitAISetFormGetKey, label)
				if getKey.Clicked() {
					ui.After(func() { state.openExternal(sponsor.apiKeyURL) })
				}
			}
		})
		if hint != "" {
			ui.Text(hint).FontSize(m.FontSizeM).Color(theme.MutedForeground).LineHeight(m.FontSizeM+7).MarginSides(gap, 0, 0, 0)
		}
	})
}

// aiFormChoice declares one labelled choice of the form.
func (state *State) aiFormChoice(title string, help aiFormHelp, value *string, choices []string, label func(string) string, height float32, changed func()) {
	theme := ui.PageTheme()
	m := theme.Metrics
	gap := m.GapItem / 2
	ui.Column().Height(height).Children(func() {
		state.aiFormTitle(title, help)
		box := ui.Choice(value, choices, label).Height(m.ControlHeight).MarginSides(gap, 0, 0, 0)
		if box.Changed() {
			changed()
		}
	})
}
