package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/ui"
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

func batchEditFieldHeight(theme *base.Theme) float32 {
	return 24 + theme.Metrics.ControlHeight + dialogRowGap
}

func (state *State) openHostsPanelBatchEdit(ids []uint32) {
	m := state.messages
	state.openForm(formDialog{
		title: m.HostsPanel.EditSelected, description: fmt.Sprintf(m.HostSelectionFmt, len(ids)),
		submit: m.SaveHost, batchEdit: true,
		run: func(state *State, form *formDialog) string { return state.applyHostsPanelBatchEdit(ids, form) },
	}, formField{label: m.FieldUser, placeholder: m.FieldUserPlaceholder},
		formField{label: m.FieldPort}, formField{label: m.FieldTags, placeholder: m.FieldTagsPlaceholder},
		formField{label: m.FieldColor, placeholder: "#RRGGBB"},
		formField{label: m.FieldPassword, placeholder: m.HostsPanel.SavedPasswordName},
		formField{label: m.HostKeyTitle, placeholder: m.HostsPanel.SavedKeyName},
		formField{label: m.Tools.LoginCommandField, placeholder: m.Tools.LoginCommandPlaceholder})
}

func (state *State) declareHostBatchEditFields(c ui.C) {
	form := &state.form
	for row := 0; row < form.count; row += 2 {
		ui.Row(c).FillWidth().Height(batchEditFieldHeight(c.Theme())).Gap(12).Children(func() {
			for i := row; i < min(row+2, form.count); i++ {
				field := &form.fields[i]
				if !field.pageBound {
					field.pageField.Bind(&field.editor)
					field.pageBound = true
				}
				field.pageField.Disabled = !form.selectedFields[i]
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Checkbox(c, state.pageFlag(form.selectedFields[i]), field.label).
						Hit(hitFormFieldCheck.At(i), field.label)
					ui.TextField(c, &field.pageField, field.label, field.placeholder, ui.WithID(hitFormFieldList.At(i))).FillWidth()
				})
			}
			if row+1 == form.count {
				ui.Spacer(c).Grow(1)
			}
		})
	}
}

func (state *State) applyHostsPanelBatchEdit(ids []uint32, form *formDialog) string {
	m := state.messages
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
	tags, validTags := parseHostTags(form.value(batchTags))
	if form.selectedFields[batchTags] && !validTags {
		return m.ErrHostTagsInvalid
	}
	color, validColor := normalizeHostColor(form.value(batchColor))
	if form.selectedFields[batchColor] && !validColor {
		return m.ErrHostColorInvalid
	}
	credentialID, fingerprint, problem := state.resolveHostsPanelBatchCredential(form)
	if problem != "" {
		return problem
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
			updated.Credential = credentialID
		}
		if form.selectedFields[batchKey] {
			updated.Auth, updated.Identity = authPrivateKey, fingerprint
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
	case form.selectedFields[batchUser] && (host.Protocol == protocolTelnet || host.Protocol == protocolSerial):
		return batchUser
	case form.selectedFields[batchPort] && (host.Protocol == protocolSerial || host.Protocol == protocolWSL):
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

func (state *State) resolveHostsPanelBatchCredential(form *formDialog) (id, fingerprint, problem string) {
	if form.selectedFields[batchCredential] {
		name := strings.TrimSpace(form.value(batchCredential))
		if name == "" {
			return "", "", ""
		}
		for _, entry := range state.credentials {
			if strings.EqualFold(name, entry.Name) {
				if id != "" {
					return "", "", state.messages.HostsPanel.UnknownCredential
				}
				id = entry.ID
			}
		}
		if id == "" {
			return "", "", state.messages.HostsPanel.UnknownCredential
		}
	}
	if form.selectedFields[batchKey] {
		name := strings.TrimSpace(form.value(batchKey))
		for _, entry := range state.identities {
			if name != "" && entry.Error == "" && entry.Fingerprint != "" &&
				(strings.EqualFold(name, entry.Name) || name == entry.Fingerprint) {
				if fingerprint != "" && fingerprint != entry.Fingerprint {
					return "", "", state.messages.HostsPanel.UnknownCredential
				}
				fingerprint = entry.Fingerprint
			}
		}
		if fingerprint == "" {
			return "", "", state.messages.HostsPanel.UnknownCredential
		}
	}
	return id, fingerprint, ""
}
