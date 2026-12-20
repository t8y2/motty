package workbench

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/multiselect"

	"motty/internal/configstore"
	"motty/internal/sshconn"
)

var shellProfileHits = tree.Feature("shell-profiles")

var (
	hitShellProfileAdd            = tree.ID(shellProfileHits, "shell-profile-add")
	hitShellProfileName           = tree.ID(shellProfileHits, "shell-profile-name")
	hitShellProfileEnv            = tree.ID(shellProfileHits, "shell-profile-env")
	hitShellProfileScript         = tree.ID(shellProfileHits, "shell-profile-script")
	hitShellProfileFileChoose     = tree.ID(shellProfileHits, "shell-profile-file-choose")
	hitShellProfileFileClear      = tree.ID(shellProfileHits, "shell-profile-file-clear")
	hitShellProfileSubmit         = tree.ID(shellProfileHits, "shell-profile-submit")
	hitShellProfileCancel         = tree.ID(shellProfileHits, "shell-profile-cancel")
	hitShellProfileClose          = tree.ID(shellProfileHits, "shell-profile-close")
	hitTerminalMenuReloadShellEnv = tree.ID(shellProfileHits, "terminal-menu-reload-shell-env")
	hitReloadShellEnv             = tree.ID(shellProfileHits, "reload-shell-env")
	hitReloadAllShellEnv          = tree.ID(shellProfileHits, "reload-all-shell-env")
	hitDialogShellProfileHelp     = tree.ID(shellProfileHits, "dialog-shell-profile-help")
	hitDialogShellProfiles        = tree.ID(shellProfileHits, "dialog-shell-profiles")
	hitDialogShellProfileOptions  = tree.Sub(shellProfileHits, tree.Name("dialog-shell-profile-options"))
	hitDialogShellProfileRemoves  = tree.Sub(shellProfileHits, tree.Name("dialog-shell-profile-removes"))
	hitBatchShellProfileOptions   = tree.Sub(shellProfileHits, tree.Name("batch-shell-profile-options"))
	hitBatchShellProfileRemoves   = tree.Sub(shellProfileHits, tree.Name("batch-shell-profile-removes"))
)

var (
	hitShellProfileEditList   = tree.Sub(shellProfileHits, tree.Name("shell-profile-edit"))   // + profile index
	hitShellProfileDeleteList = tree.Sub(shellProfileHits, tree.Name("shell-profile-delete")) // + profile index
)

type shellProfileUI struct {
	editing      string
	source       shellProfileSource
	sourceChoice shellProfileSource
	name         text.Editor
	env          text.Editor
	script       text.Editor
	localPath    string
	dialogError  string
	nameField    ui.Field
	envField     ui.Field
	scriptField  ui.Field
}

func (state *State) shellProfileSourceLabel(source shellProfileSource) string {
	m := state.messages.ShellProfiles
	if source == shellProfileLocalFile {
		return m.SourceLocalFile
	}
	return m.SourceInline
}

func (state *State) shellProfileSummary(entry shellProfile) string {
	m := state.messages.ShellProfiles
	detail := ""
	if entry.Source == shellProfileLocalFile {
		if path := state.shellProfileLocalFiles[entry.ID]; path != "" {
			detail = path
		} else {
			detail = m.LocalFileUnset
		}
	} else if len(entry.Script) > 0 {
		detail = fmt.Sprintf(m.InlineSummaryFmt, len(entry.Script))
	} else {
		detail = m.InlineEmptySummary
	}
	uses := m.UsedByNone
	if count := state.shellProfileUses(entry.ID); count > 0 {
		uses = fmt.Sprintf(m.UsedByFmt, count)
	}
	summary := state.shellProfileSourceLabel(entry.Source) + " · " + detail + " · " + uses
	if !entry.confirmed {
		summary += " · " + m.NeedsReviewBadge
	}
	return summary
}

func (state *State) shellProfileSelectOptions() []base.MultiSelectOption {
	m := state.messages.ShellProfiles
	options := make([]base.MultiSelectOption, 0, len(state.shellProfiles))
	for _, entry := range state.shellProfiles {
		label := entry.Name
		if !entry.confirmed {
			label += m.HostNeedsReviewSuffix
		}
		options = append(options, base.MultiSelectOption{Value: entry.ID, Label: label})
	}
	return options
}

func (state *State) ensureHostShellProfilePicker() {
	editor := &state.editor
	if editor.shellProfilePicker == nil {
		editor.shellProfilePicker = multiselect.New(&editor.shellProfiles)
	}
	if !editor.shellProfilesReady {
		editor.shellProfiles.AllowCreate = false
		editor.shellProfiles.MatchCaseInsensitive = true
		editor.shellProfiles.Limit = maxHostShellProfiles
		options := state.shellProfileSelectOptions()
		for _, id := range editor.shellProfiles.Values() {
			if _, ok := state.shellProfileByID(id); !ok {
				options = append(options, base.MultiSelectOption{
					Value:    id,
					Label:    id + state.messages.ShellProfiles.HostMissingSuffix,
					Disabled: true,
				})
			}
		}
		editor.shellProfiles.SetOptions(options)
		editor.shellProfilesReady = true
	}
}

func (state *State) openShellProfileDialog(id string) {
	form := &state.shellProfileForm
	*form = shellProfileUI{
		editing:      id,
		source:       shellProfileInline,
		sourceChoice: shellProfileInline,
	}
	form.nameField.Bind(&form.name)
	form.envField.Bind(&form.env)
	form.scriptField.Bind(&form.script)
	if entry, ok := state.shellProfileByID(id); ok {
		form.name.Insert(entry.Name)
		form.env.Insert(entry.Env)
		form.script.Insert(entry.Script)
		form.source, form.sourceChoice = entry.Source, entry.Source
		if entry.Source == shellProfileLocalFile {
			form.localPath = state.shellProfileLocalFiles[entry.ID]
		}
	}
	state.modal = modalShellProfile
}

func (state *State) clickShellProfileDialog(id gfx.ID) {
	switch id {
	case hitShellProfileSubmit:
		state.submitShellProfile()
	case hitShellProfileFileChoose:
		state.chooseShellProfileFile()
	case hitShellProfileFileClear:
		state.clearShellProfileFile()
	case hitShellProfileCancel, hitShellProfileClose:
		state.closeModal()
	}
}

func (state *State) chooseShellProfileFile() {
	if browserPlatform() {
		return
	}
	form, m := &state.shellProfileForm, state.messages.ShellProfiles
	paths, err := state.options.OpenFiles(app.OpenFileOptions{Title: m.FilePickerTitle, ShowHiddenFiles: true})
	if errors.Is(err, app.ErrCanceled) {
		return
	}
	if err != nil {
		form.dialogError = m.FilePickerFailed
		return
	}
	if len(paths) != 1 {
		return
	}
	path := strings.TrimSpace(paths[0])
	if !validLocalRCPath(path) {
		form.dialogError = m.ErrorFileNotRegular
		return
	}
	if _, err := readLocalRCFile(path); err != nil {
		form.dialogError = shellProfileReadErrorText(m, err)
		return
	}
	form.localPath = path
	form.dialogError = ""
}

func (state *State) clearShellProfileFile() {
	form := &state.shellProfileForm
	form.localPath = ""
	form.dialogError = ""
}

func (state *State) submitShellProfile() {
	form, m := &state.shellProfileForm, state.messages.ShellProfiles
	name := cleanSnippetText(form.name.String(), maxShellProfileName)
	switch {
	case name == "":
		form.dialogError = m.ErrorName
		return
	case slices.ContainsFunc(state.shellProfiles, func(entry shellProfile) bool {
		return entry.ID != form.editing && strings.EqualFold(entry.Name, name)
	}):
		form.dialogError = m.ErrorNameTaken
		return
	case form.editing == "" && len(state.shellProfiles) >= maxShellProfiles:
		form.dialogError = m.ErrorTooMany
		return
	}
	env := normalizeShellProfileEnv(form.env.String())
	if strings.ContainsRune(env, 0) {
		form.dialogError = m.ErrorEnv
		return
	}
	if _, ok := parseHostSetEnv(env); !ok {
		form.dialogError = m.ErrorEnv
		return
	}
	var script, localPath string
	if form.source == shellProfileLocalFile {
		if browserPlatform() {
			form.dialogError = m.WarnWebLocalFile
			return
		}
		localPath = strings.TrimSpace(form.localPath)
		if !validLocalRCPath(localPath) {
			form.dialogError = m.ErrorFileNotRegular
			return
		}
		fileData, err := readLocalRCFile(localPath)
		if err != nil {
			form.dialogError = shellProfileReadErrorText(m, err)
			return
		}
		rawSize, _, ok := renderShellProfilePayload(env, fileData)
		if !ok {
			form.dialogError = m.ErrorEnv
			return
		}
		if rawSize > sshconn.MaxUserRCSize {
			form.dialogError = m.ErrorTooLarge
			return
		}
	} else {
		script = normalizeLF(form.script.String())
		if strings.ContainsRune(script, 0) {
			form.dialogError = m.ErrorBinary
			return
		}
		rawSize, _, ok := renderShellProfilePayload(env, []byte(script))
		if !ok {
			form.dialogError = m.ErrorEnv
			return
		}
		if rawSize > sshconn.MaxUserRCSize {
			form.dialogError = m.ErrorTooLarge
			return
		}
		if strings.TrimSpace(env) == "" && strings.TrimSpace(script) == "" {
			form.dialogError = m.ErrorEmpty
			return
		}
	}

	id := form.editing
	if id == "" {
		id = freshShellProfileID(func(candidate string) bool {
			_, taken := state.shellProfileByID(candidate)
			return taken
		})
	}
	profile := shellProfile{
		ID:        id,
		Name:      name,
		Source:    form.source,
		Env:       env,
		Script:    script,
		confirmed: true,
	}
	if err := state.storeShellProfile(profile, localPath); err != nil {
		form.dialogError = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
		return
	}
	state.closeModal()
}

func (state *State) storeShellProfile(profile shellProfile, localPath string) error {
	beforeProfiles := state.shellProfiles
	beforeFiles := make(map[string]string, len(state.shellProfileLocalFiles))
	for k, v := range state.shellProfileLocalFiles {
		beforeFiles[k] = v
	}
	saved := state.lastSaved

	state.shellProfiles = slices.Clone(beforeProfiles)
	if index := slices.IndexFunc(beforeProfiles, func(p shellProfile) bool { return p.ID == profile.ID }); index >= 0 {
		state.shellProfiles[index] = profile
	} else {
		state.shellProfiles = append(state.shellProfiles, profile)
	}
	if state.shellProfileLocalFiles == nil {
		state.shellProfileLocalFiles = make(map[string]string)
	}
	if profile.Source == shellProfileLocalFile && localPath != "" {
		state.shellProfileLocalFiles[profile.ID] = localPath
	} else {
		delete(state.shellProfileLocalFiles, profile.ID)
	}
	if err := state.saveWithResultWithoutRefresh(); err != nil {
		state.shellProfiles = beforeProfiles
		state.shellProfileLocalFiles = beforeFiles
		if errors.Is(err, configstore.ErrConflict) {
			err = errors.Join(err, state.refreshShared())
		}
		return err
	}
	fields := changedSavedFields(saved, state.lastSaved)
	state.configurationSaved(fields, len(fields) > 0, true)
	state.sshSyncFlush()
	return nil
}

func (state *State) deleteShellProfile(id string) {
	index := slices.IndexFunc(state.shellProfiles, func(entry shellProfile) bool { return entry.ID == id })
	if index < 0 {
		return
	}
	state.shellProfiles = slices.Delete(state.shellProfiles, index, index+1)
	delete(state.shellProfileLocalFiles, id)
	for hostIndex := range state.hosts {
		previous := state.hosts[hostIndex]
		if !slices.Contains(previous.ShellProfiles, id) {
			continue
		}
		updated := previous
		filtered := slices.DeleteFunc(slices.Clone(previous.ShellProfiles), func(item string) bool { return item == id })
		if len(filtered) == 0 {
			filtered = nil
		}
		updated.ShellProfiles = filtered
		state.replaceHost(hostIndex, previous, updated)
	}
	state.hostDataChanged()
	state.save()
}

func (state *State) paintShellProfileSettings(page *settingsPage) {
	m := state.messages.ShellProfiles
	page.manageRow(m.Group, state.settingsManageSummary(len(state.shellProfiles))+" · "+m.RowDescription, hitSettingsShellProfilesManage)
}

// declareShellProfileRows is the list the Manage dialog shows: each profile
// with Edit/Review and Delete, and the way to add one.
func (state *State) declareShellProfileRows(page *settingsPage) {
	m := state.messages.ShellProfiles
	page.group("", func() {
		// The profiles are the user's own names, not settings to find.
		page.unanchored = true
		for index, entry := range state.shellProfiles {
			editLabel := m.Edit
			if !entry.confirmed {
				editLabel = m.Review
			}
			page.actionRow(entry.Name, state.shellProfileSummary(entry), false,
				components.ButtonAction{ID: hitShellProfileEditList.At(index), Label: editLabel, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitShellProfileDeleteList.At(index), Label: m.Delete, Variant: components.ButtonDefault})
		}
		page.unanchored = false
		page.actionRow(m.Add, m.RowDescription, len(state.shellProfiles) >= maxShellProfiles,
			components.ButtonAction{ID: hitShellProfileAdd, Label: m.Add, Variant: components.ButtonDefault})
	})
}

func (state *State) clickShellProfileSettings(id gfx.ID) bool {
	switch {
	case id == hitShellProfileAdd:
		state.openShellProfileDialog("")
	case id.Scope() == hitShellProfileEditList:
		if index := item(id); index >= 0 && index < len(state.shellProfiles) {
			state.openShellProfileDialog(state.shellProfiles[index].ID)
		}
	case id.Scope() == hitShellProfileDeleteList:
		state.askDeleteShellProfile(item(id))
	default:
		return false
	}
	return true
}

func (state *State) declareShellProfileDialog() {
	if state.modal != modalShellProfile {
		return
	}
	form, m := &state.shellProfileForm, state.messages.ShellProfiles
	title := m.DialogAddTitle
	saveLabel := m.Save
	description := ""
	if form.editing != "" {
		title = m.DialogEditTitle
		if existing, ok := state.shellProfileByID(form.editing); ok && !existing.confirmed {
			description = m.ReviewNotice
			saveLabel = m.TrustAndSave
		}
	}
	var bodyHeight float32 = 436
	if form.source == shellProfileLocalFile {
		bodyHeight = 350
	}
	bodyHeight = withError(bodyHeight, form.dialogError)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 580, Layer: dialogLayer, BodyHeight: bodyHeight,
		Scope: dialogScope, CloseID: hitShellProfileClose, InitialFocusID: hitShellProfileName,
	})
	theme := ui.PageTheme()
	metrics := theme.Metrics
	gap := metrics.GapItem / 2
	dialog.Body(func() {
		ui.Column().Height(bodyHeight).PadSides(2, 4, 0, 4).Children(func() {
			choices := []shellProfileSource{shellProfileInline, shellProfileLocalFile}
			if browserPlatform() && form.source == shellProfileInline {
				choices = []shellProfileSource{shellProfileInline}
			}
			ui.Column().Height(58).MarginSides(0, 0, 6, 0).Children(func() {
				ui.Text(m.SourceLabel).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).
					LineHeight(metrics.FontSizeM + 4).Ellipsis()
				form.sourceChoice = form.source
				if ui.Choice(&form.sourceChoice, choices, state.shellProfileSourceLabel).Fill().Changed() {
					form.source = form.sourceChoice
					form.dialogError = ""
				}
			})
			ui.Column().Height(62).MarginSides(0, 0, 6, 0).Children(func() {
				ui.Text(m.Name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
				ui.TextField(&form.nameField, m.Name, m.NamePlaceholder, ui.WithID(hitShellProfileName)).Height(metrics.ControlHeight).MarginSides(gap, 0, 0, 0)
			})
			ui.Column().Height(108).MarginSides(0, 0, 6, 0).Children(func() {
				ui.Text(m.EnvLabel).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
				ui.TextArea(&form.envField, m.EnvLabel, m.EnvPlaceholder, ui.WithID(hitShellProfileEnv)).FillWidth().Grow(1).MarginSides(gap, 0, 0, 0)
			})
			if form.source == shellProfileLocalFile {
				ui.Column().Height(86).MarginSides(0, 0, 6, 0).Children(func() {
					ui.Text(m.LocalFileLabel).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
					pathText := m.LocalFileUnset
					if form.localPath != "" {
						pathText = form.localPath
					}
					ui.Row().Height(metrics.ControlHeight).Gap(8).Items(ui.Center).MarginSides(gap, 0, 0, 0).Children(func() {
						ui.Text(pathText).FontSize(metrics.FontSizeS).Color(state.pal.muted).Grow(1).Ellipsis()
						if !browserPlatform() {
							if dialogButton(m.ChooseFile, components.ButtonDefault, false).Clicked() {
								ui.After(func() { state.clickShellProfileDialog(hitShellProfileFileChoose) })
							}
							if form.localPath != "" {
								if dialogButton(m.ClearFile, components.ButtonGhost, false).Clicked() {
									ui.After(func() { state.clickShellProfileDialog(hitShellProfileFileClear) })
								}
							}
						}
					})
					hint := m.LocalFileHint
					if browserPlatform() {
						hint = m.WarnWebLocalFile
					}
					ui.Text(hint).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(metrics.FontSizeS+4).MarginSides(2, 0, 0, 0).Ellipsis()
				})
			} else {
				ui.Column().Height(172).MarginSides(0, 0, 6, 0).Children(func() {
					ui.Text(m.ScriptLabel).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
					ui.TextArea(&form.scriptField, m.ScriptLabel, m.ScriptPlaceholder, ui.WithID(hitShellProfileScript)).FillWidth().Grow(1).MarginSides(gap, 0, 0, 0)
				})
			}
			if form.dialogError != "" {
				state.problemLineC(form.dialogError)
			}
		})
	})
	dialog.Footer(func() {
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickShellProfileDialog(hitShellProfileCancel) })
		}
		if dialogButton(saveLabel, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickShellProfileDialog(hitShellProfileSubmit) })
		}
	})
	if dialog.Dismissed() {
		state.clickShellProfileDialog(hitShellProfileClose)
	}
}

func (state *State) hasAnyReloadableShellEnvSession() bool {
	for index := range state.sessions {
		if state.canReloadShellEnv(&state.sessions[index]) {
			return true
		}
	}
	return false
}
