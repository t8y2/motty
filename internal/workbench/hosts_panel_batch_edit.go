package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/multiselect"
)

const (
	batchUser = iota
	batchPort
	batchTags
	batchColor
	batchCredential
	batchKey
	batchLoginCommand
)

var hostBatchEditHits = tree.Feature("host-batch-edit")

var (
	hitBatchTagOptions = tree.Sub(hostBatchEditHits, tree.Name("tag-option"))
	hitBatchTagRemoves = tree.Sub(hostBatchEditHits, tree.Name("tag-remove"))
)

// hostBatchEditState is the part of the batch dialog that is not typed text:
// the password source, the private key and the tags. A password and a key are
// chosen by id and fingerprint, not by the name typed, so two names that differ
// only in case stay apart.
type hostBatchEditState struct {
	credential string
	identity   string
	tags       base.MultiSelectState
	tagPicker  *multiselect.Picker
}

func batchEditFieldHeight(theme *base.Theme) float32 {
	return 24 + theme.Metrics.ControlHeight + dialogRowGap
}

// openHostsPanelBatchEdit shows the fields several hosts can share. The batch
// state lives on State like every form's, so a reopened dialog starts clean
// instead of inheriting a popup or a value from an address the allocator reused.
func (state *State) openHostsPanelBatchEdit(ids []uint32) {
	_ = state.loadVaultIdentities()
	m := state.messages
	batch := &state.hostBatch
	batch.credential, batch.identity = "", ""
	batch.tags.Query, batch.tags.Open, batch.tags.Active = text.Editor{}, false, 0
	batch.tags.SetValues(nil)
	batch.tags.AllowCreate, batch.tags.MatchCaseInsensitive, batch.tags.Limit = true, true, maxHostTags
	batch.tags.SetValidateCreate(validHostTag)
	inventory := state.hostTagInventory()
	options := make([]base.MultiSelectOption, 0, len(inventory))
	for _, entry := range inventory {
		options = append(options, base.MultiSelectOption{Value: entry.name})
	}
	batch.tags.SetOptions(options)
	if batch.tagPicker == nil {
		batch.tagPicker = multiselect.New(&batch.tags)
	}
	state.openForm(formDialog{
		title: m.HostsPanel.EditSelected, description: fmt.Sprintf(m.HostSelectionFmt, len(ids)),
		submit: m.SaveHost, batchEdit: true, batch: batch,
		run: func(state *State, form *formDialog) string { return state.applyHostsPanelBatchEdit(ids, form) },
	}, formField{label: m.FieldUser, placeholder: m.FieldUserPlaceholder},
		formField{label: m.FieldPort}, formField{label: m.FieldTags, placeholder: m.FieldTagsPlaceholder},
		formField{label: m.FieldColor, placeholder: "#RRGGBB"},
		formField{label: m.Credentials.FieldSource},
		formField{label: m.FieldIdentity},
		formField{label: m.Tools.LoginCommandField, placeholder: m.Tools.LoginCommandPlaceholder})
}

func (state *State) declareHostBatchEditFields() {
	form := &state.form
	batch := form.batch
	m := state.messages
	for row := 0; row < form.count; row += 2 {
		ui.Row().FillWidth().Height(batchEditFieldHeight(ui.PageTheme())).Gap(12).Children(func() {
			for i := row; i < min(row+2, form.count); i++ {
				field := &form.fields[i]
				selected := form.selectedFields[i]
				ui.Column().Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Checkbox(state.pageFlag(selected), field.label).
						Hit(hitFormFieldCheck.At(i), field.label)
					switch i {
					case batchTags:
						query := strings.TrimSpace(batch.tags.Query.String())
						batch.tagPicker.View(multiselect.Spec{
							Label: field.label, Placeholder: m.FieldTagsPlaceholder,
							EmptyLabel: m.HostTagsEmpty, CreatePrefix: m.HostTagsCreatePrefix,
							Invalid: query != "" && !validHostTag(query),
							Options: hitBatchTagOptions, Removes: hitBatchTagRemoves,
						}).FillWidth().Disabled(!selected)
						return
					case batchCredential:
						state.declareBatchCredentialSelect(batch, !selected)
						return
					case batchKey:
						state.declareBatchKeySelect(batch, !selected)
						return
					}
					if !field.pageBound {
						field.pageField.Bind(&field.editor)
						field.pageBound = true
					}
					field.pageField.Disabled = !selected
					ui.TextField(&field.pageField, field.label, field.placeholder, ui.WithID(hitFormFieldList.At(i))).FillWidth()
				})
			}
			if row+1 == form.count {
				ui.Spacer().Grow(1)
			}
		})
	}
}

// declareBatchCredentialSelect offers the identities as the password source of
// the checked hosts. Its first choice is the password each host keeps alone,
// which is also how a shared password is removed from hosts that have one.
func (state *State) declareBatchCredentialSelect(batch *hostBatchEditState, disabled bool) {
	m := state.messages.Credentials
	choices := make([]string, 0, len(state.credentials)+1)
	choices = append(choices, "")
	for _, entry := range state.credentials {
		// A password source only takes password identities.
		if entry.usesKey() {
			continue
		}
		choices = append(choices, entry.ID)
	}
	ui.Select(&batch.credential, choices, func(id string) string {
		if id == "" {
			return m.SourceOwn
		}
		if entry, ok := state.credentialByID(id); ok {
			return entry.Name
		}
		return m.SourceMissing
	}).Label(m.FieldSource).FillWidth().Disabled(disabled)
}

// declareBatchKeySelect offers the imported keys as the private key of the
// checked hosts. The choice is the key's fingerprint, as it is in the host form;
// the empty first choice asks the user to choose instead of silently taking one.
func (state *State) declareBatchKeySelect(batch *hostBatchEditState, disabled bool) {
	m := state.messages
	choices := make([]string, 0, len(state.identities)+1)
	choices = append(choices, "")
	for _, identity := range state.identities {
		if identity.Error == "" && identity.Fingerprint != "" {
			choices = append(choices, identity.Fingerprint)
		}
	}
	ui.Select(&batch.identity, choices, func(fingerprint string) string {
		if fingerprint == "" {
			return m.HostsPanel.ChooseKey
		}
		if identity, ok := state.identityForFingerprint(fingerprint); ok {
			return identity.Name
		}
		return m.AuthKeyUnavailable
	}).Label(m.FieldIdentity).FillWidth().Disabled(disabled)
}

// tagValues is the tag list the tags field shows: its chips plus a valid query
// the user typed but did not confirm with Enter.
func (batch *hostBatchEditState) tagValues() ([]string, bool) {
	values := append([]string(nil), batch.tags.Values()...)
	if query := strings.TrimSpace(batch.tags.Query.String()); query != "" {
		pending, ok := pendingHostTags(query)
		if !ok {
			return nil, false
		}
		values = append(values, pending...)
	}
	return normalizeHostTags(values)
}

func (state *State) applyHostsPanelBatchEdit(ids []uint32, form *formDialog) string {
	m, batch := state.messages, form.batch
	if form.selectedFields[batchCredential] && form.selectedFields[batchKey] {
		return m.HostsPanel.ChooseOneAuthentication
	}
	wantsEdit := false
	for _, checked := range form.selectedFields {
		wantsEdit = wantsEdit || checked
	}
	if !wantsEdit {
		return m.HostsPanel.ChooseFields
	}
	port, err := strconv.ParseUint(strings.TrimSpace(form.value(batchPort)), 10, 16)
	if form.selectedFields[batchPort] && (err != nil || port == 0) {
		return m.ErrPortInvalid
	}
	color, validColor := normalizeHostColor(form.value(batchColor))
	if form.selectedFields[batchColor] && !validColor {
		return m.ErrHostColorInvalid
	}
	var tags []string
	if form.selectedFields[batchTags] {
		var validTags bool
		if tags, validTags = batch.tagValues(); !validTags {
			return m.ErrHostTagsInvalid
		}
	}
	if form.selectedFields[batchCredential] && batch.credential != "" {
		if entry, ok := state.credentialByID(batch.credential); !ok || entry.usesKey() {
			return m.HostsPanel.ChooseOneAuthentication
		}
	}
	if form.selectedFields[batchKey] {
		identity, ok := state.identityForFingerprint(batch.identity)
		if !ok || identity.Error != "" || identity.Fingerprint == "" {
			return m.HostsPanel.ChooseKey
		}
	}
	if !state.flushNoteDraft() {
		return m.ActionFeedback.SaveFailed
	}
	count := 0
	var failures []string
	for _, id := range ids {
		previous, ok := state.hostByID(id)
		if !ok {
			failures = append(failures, m.HostSaveMissing)
			continue
		}
		label := state.hostPrivacySemanticLabel(previous)
		if field := incompatibleBatchHostField(previous, form); field >= 0 {
			failures = append(failures, label+" · "+form.fields[field].label+" · "+m.HostsPanel.UnsupportedField)
			continue
		}
		updated := previous
		if form.selectedFields[batchUser] {
			updated.User = strings.TrimSpace(form.value(batchUser))
		}
		if form.selectedFields[batchPort] {
			updated.Port = uint16(port)
		}
		if form.selectedFields[batchTags] {
			updated.Tags = strings.Join(tags, ", ")
		}
		if form.selectedFields[batchColor] {
			updated.Color = color
		}
		if form.selectedFields[batchCredential] {
			updated.Credential = batch.credential
		}
		if form.selectedFields[batchKey] {
			updated.Auth, updated.Identity, updated.AppendTOTP = authPrivateKey, batch.identity, false
		}
		if form.selectedFields[batchLoginCommand] {
			updated.LoginCommand = strings.TrimSpace(form.value(batchLoginCommand))
		}
		updated.finish()
		var editor hostEditor
		editor.load(updated)
		if validation := editor.validate(state.hosts, previous.ID, m); validation != "" {
			failures = append(failures, label+" · "+validation)
			continue
		}
		if err := state.saveEditedHost(updated, previous, true); err != nil {
			failures = append(failures, label+" · "+m.ActionFeedback.SaveFailed)
			continue
		}
		count++
	}
	state.showHostsPanelBatchResult(form.title, count, failures)
	return ""
}

func incompatibleBatchHostField(host Host, form *formDialog) int {
	switch {
	case form.selectedFields[batchUser] && (host.Protocol == protocolTelnet || host.Protocol == protocolSerial || host.Protocol == protocolWeb || host.Protocol == protocolSPICE):
		return batchUser
	case form.selectedFields[batchPort] && (host.Protocol == protocolSerial || host.Protocol == protocolWSL || host.Protocol == protocolWeb):
		return batchPort
	case form.selectedFields[batchCredential] && !(host.isSSH() && host.Auth.usesPassword() || host.Protocol.isDesktop()):
		return batchCredential
	case form.selectedFields[batchKey] && !host.isSSH():
		return batchKey
	case form.selectedFields[batchLoginCommand] && !host.isSSH():
		return batchLoginCommand
	default:
		return -1
	}
}
