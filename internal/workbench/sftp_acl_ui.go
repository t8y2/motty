package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hitSFTPACL   = tree.ID(sftpHits, "sftp-acl")
	hitACLAdd    = tree.ID(sftpHits, "sftp-acl-add")
	hitACLEdit   = tree.ID(sftpHits, "sftp-acl-edit")
	hitACLDelete = tree.ID(sftpHits, "sftp-acl-delete")
	hitACLUp     = tree.ID(sftpHits, "sftp-acl-up")
	hitACLDown   = tree.ID(sftpHits, "sftp-acl-down")
)

func (state *State) clickACL(view *sftpView, id gfx.ID) {
	a := view.acl
	if a.pending != nil && a.revision != "" {
		return
	}
	if id == hitSFTPDialogClose {
		state.closeSFTPDialog(view)
		return
	}
	if id == hitSFTPDialogCancel {
		if a.edit != nil {
			a.edit = nil
			return
		}
		if a.applied {
			state.closeSFTPDialog(view)
		} else {
			view.resetACL()
		}
		return
	}
	if a.pending != nil || a.revision == "" {
		return
	}
	if a.edit != nil {
		if id != hitSFTPDialogSubmit {
			return
		}
		if _, composing := view.dialogEditor2.Composition(); composing {
			return
		}
		e := a.edit.entry(view.dialogEditor2.String())
		switch {
		case !validNFSName(e.who):
			a.edit.warning = nfsACEBadName
			return
		case e.rights == "":
			a.edit.warning = nfsACEBadRights
			return
		case !e.valid():
			a.edit.warning = nfsACEBadFlags
			return
		}
		index := a.edit.index
		if index == len(a.entries) {
			a.entries = append(a.entries, e)
		} else if !a.entries[index].equivalent(e) {
			a.entries[index] = e
		}
		a.list.Select(index)
		a.list.ScrollIntoView(index)
		a.edit = nil
		return
	}
	switch id {
	case hitSFTPDialogSubmit:
		state.runACL(view, true)
		return
	case hitACLAdd:
		view.editACE(len(a.entries))
		return
	}
	i := a.list.Selected()
	if i < 0 || i >= len(a.entries) {
		return
	}
	switch id {
	case hitACLEdit:
		view.editACE(i)
		return
	case hitACLDelete:
		if len(a.entries) == 1 {
			return
		}
		a.entries = slices.Delete(a.entries, i, i+1)
		i = min(i, len(a.entries)-1)
	case hitACLUp, hitACLDown:
		j := i - 1
		if id == hitACLDown {
			j = i + 1
		}
		if j < 0 || j >= len(a.entries) {
			return
		}
		a.entries[i], a.entries[j] = a.entries[j], a.entries[i]
		i = j
	default:
		return
	}
	a.list.Select(i)
	a.list.ScrollIntoView(i)
	a.failure, a.problem, a.saved = 0, "", false
}

func (state *State) declareACL(view *sftpView) {
	a, m := view.acl, state.messages.ACL
	problem := a.problem
	switch a.failure {
	case nfsACLUnavailable:
		problem = state.messages.SFTPUnavailable
	case nfsACLInvalid:
		problem = m.Invalid
	case nfsACLTools:
		problem = m.Tools
	case nfsACLRead:
		problem = m.Read
	case nfsACLStale:
		problem = m.Stale
	case nfsACLVerify:
		problem = m.Verify
	}
	title := "NFSv4 ACL"
	body := float32(80 + min(len(a.entries), 9)*36)
	if problem != "" || a.saved {
		body += 42
	}
	focus := hitSFTPDialogCancel
	if a.edit != nil {
		title = m.Edit
		if a.edit.index == len(a.entries) {
			title = m.Add
		}
		body = 382
		if a.edit.who != nfsUser && a.edit.who != nfsGroup {
			body -= 40
			focus = hitSFTPDialogCancel
		} else {
			focus = hitSFTPDialogField2
		}
		if a.directory {
			body += 94
		}
		switch a.edit.warning {
		case nfsACEBadName:
			problem = m.BadName
		case nfsACEBadRights:
			problem = m.BadRights
		case nfsACEBadFlags:
			problem = m.BadFlags
		}
		if problem != "" {
			body += 36
		}
	} else if a.revision == "" || a.pending != nil {
		body = 88
	}
	if problem != a.selectionText {
		view.dialogErrorSelection.Clear()
		a.selectionText = problem
	}
	description := view.displayFilename(a.target)
	dialog := ui.Dialog(ui.DialogSpec{Title: title, Description: description, Width: 620, BodyHeight: body, Layer: dialogLayer, Scope: dialogScope, CloseID: hitSFTPDialogClose, InitialFocusID: focus})
	dialog.Body(func() {
		ui.Column().Fill().Gap(8).Children(func() {
			switch {
			case a.pending != nil:
				message := m.Loading
				if a.revision != "" {
					message = m.Saving
				}
				ui.Text(message).Color(state.pal.muted)
			case a.edit != nil:
				state.declareACEForm(view)
			case len(a.entries) > 0:
				state.declareACLList(view)
			}
			if problem != "" {
				ui.TextSelectionArea(&view.dialogErrorSelection).Children(func() {
					ui.Wrap(problem).FillWidth().Color(state.pal.danger).FontSize(ui.PageTheme().Metrics.FontSizeS).LineHeight(18)
				})
			} else if a.saved {
				ui.Text(m.Saved).FillWidth().Color(state.pal.muted).FontSize(ui.PageTheme().Metrics.FontSizeS)
			}
		})
	})
	dialog.Footer(func() {
		cancel := m.Back
		submit := state.messages.SFTPPermissionsSubmit
		dirty := !slices.Equal(a.entries, a.original)
		if a.edit != nil {
			cancel, submit = state.messages.Cancel, m.Done
		} else if dirty {
			cancel = state.messages.Cancel
		} else if a.applied {
			cancel = m.Done
		}
		action := components.ButtonAction{ID: hitSFTPDialogCancel, Label: cancel, Variant: components.ButtonSecondary, Disabled: a.pending != nil && a.revision != ""}
		if a.revision == "" || a.pending != nil {
			state.dialogActionFooter(action)
			return
		}
		state.dialogActionFooter(action, components.ButtonAction{ID: hitSFTPDialogSubmit, Label: submit, Disabled: a.edit == nil && !dirty})
	})
}

func (state *State) aclPrincipal(who string) string {
	m := &state.messages
	switch who {
	case nfsUser:
		return m.ACL.User
	case nfsGroup:
		return m.ACL.Group
	case "OWNER@":
		return m.SFTPPermissionsOwner
	case "GROUP@":
		return m.SFTPPermissionsGroup
	default:
		return m.ACL.Everyone
	}
}

func (state *State) aclKind(kind string) string {
	if kind == "D" {
		return state.messages.ACL.Deny
	}
	return state.messages.ACL.Allow
}

func (state *State) declareACLList(view *sftpView) {
	a := view.acl
	m := state.messages.ACL
	ui.Row().FillWidth().Height(32).Items(ui.Center).Gap(6).Children(func() {
		i := a.list.Selected()
		none := i < 0 || i >= len(a.entries)
		ui.Button(m.Add).Icon(lucideIcons[iconPlus]).Outline().Hit(hitACLAdd, m.Add)
		ui.Button(m.Edit).Outline().Disabled(none).Hit(hitACLEdit, m.Edit)
		state.declareIconButton(hitACLDelete, iconTrash, m.Delete, none || len(a.entries) == 1, iconButtonDanger).Size(28, 28)
		ui.Spacer().Grow(1)
		state.declareIconButton(hitACLUp, iconChevronUp, m.Up, none || i == 0, iconButtonQuiet).Size(28, 28)
		state.declareIconButton(hitACLDown, iconChevronDown, m.Down, none || i == len(a.entries)-1, iconButtonQuiet).Size(28, 28)
	})
	ui.Row().FillWidth().PadX(8).Gap(8).Items(ui.Center).Height(20).Children(func() {
		ui.Text(m.Effect).Width(92).Color(state.pal.muted).FontSize(ui.PageTheme().Metrics.FontSizeS)
		ui.Text(m.Principal).Grow(1).Color(state.pal.muted).FontSize(ui.PageTheme().Metrics.FontSizeS)
		if a.directory {
			ui.Text(m.Inheritance).Width(160).Color(state.pal.muted).FontSize(ui.PageTheme().Metrics.FontSizeS)
		}
		ui.Text(m.Access).Width(140).Color(state.pal.muted).FontSize(ui.PageTheme().Metrics.FontSizeS)
	})
	ui.List(&a.list, len(a.entries), func(row ui.ListRow) {
		e := a.entries[row.Index]
		name := state.aclPrincipal(e.who)
		if e.who != "OWNER@" && e.who != "GROUP@" && e.who != "EVERYONE@" {
			label := m.User
			if strings.Contains(e.flags, "g") {
				label = m.Group
			}
			name = label + " · " + e.who
		}
		kind := state.aclKind(e.kind)
		var inherited []string
		if strings.Contains(e.flags, "I") {
			inherited = append(inherited, m.Inherited)
		}
		for j, c := range nfsInheritance {
			if strings.ContainsRune(e.flags, c) {
				inherited = append(inherited, m.Scope[j])
			}
		}
		flags := strings.Join(inherited, " · ")
		row.Element.Height(36).PadX(8).Radius(cornerPx(4)).Items(ui.Center).Gap(8).Label(kind + " " + name + " " + flags + " " + e.rights)
		if row.Current() {
			row.Element.Background(state.pal.accentSoft)
		}
		row.Element.Children(func() {
			ink := state.pal.text
			if e.kind == "D" {
				ink = state.pal.danger
			}
			ui.Text(kind).Width(92).Color(ink).Ellipsis()
			ui.Text(name).Grow(1).Color(state.pal.text).Ellipsis().EllipsisTooltip(true)
			if a.directory {
				ui.Text(flags).Width(160).FontSize(ui.PageTheme().Metrics.FontSizeS).Color(state.pal.muted).Ellipsis().EllipsisTooltip(true)
			} else if flags != "" {
				ui.Text(flags).Color(state.pal.muted).Ellipsis()
			}
			ui.Text(e.rights).Width(140).Color(state.pal.text).Ellipsis()
		})
	}).Grow(1).MinHeight(0).FillWidth().Scrollbars().Label("NFSv4 ACL")
	if i, ok := a.list.Submitted(); ok && i >= 0 && i < len(a.entries) {
		state.after(func() {
			if view.acl == a && a.edit == nil && a.pending == nil {
				view.editACE(i)
			}
		})
	}
}

func (state *State) declareACEForm(view *sftpView) {
	a, m := view.acl, state.messages.ACL
	e := a.edit
	ui.Scroll().FillWidth().Grow(1).Clip().Scrollbars().Children(func() {
		ui.Column().FillWidth().Gap(8).PadSides(2, 12, 2, 2).Children(func() {
			ui.Choice(&e.who, []string{nfsUser, nfsGroup, "OWNER@", "GROUP@", "EVERYONE@"}, state.aclPrincipal).FillWidth().Height(32)
			if e.who == nfsUser || e.who == nfsGroup {
				view.bindDialogFields()
				ui.TextField(&view.dialogTexts[1], m.Name, m.Name, ui.WithID(hitSFTPDialogField2)).FillWidth().Height(32)
			}
			ui.Row().FillWidth().Items(ui.Center).Height(32).Gap(12).Children(func() {
				ui.Text(m.Access).Weight(gfx.WeightMedium).Color(state.pal.text)
				ui.Spacer().Grow(1)
				if e.inherited {
					ui.Text(m.Inherited).Color(state.pal.muted)
				}
				ui.Choice(&e.kind, []string{"A", "D"}, state.aclKind).Width(220).Height(32)
			})
			labels := m.Rights
			if a.directory {
				copy(labels[:], m.Directory[:])
			}
			for i := 0; i < len(labels); i += 2 {
				ui.Row().FillWidth().Height(26).Items(ui.Center).Gap(12).Children(func() {
					for j := i; j < i+2; j++ {
						ui.Checkbox(&e.rights[j], labels[j]).Grow(1).Basis(0).Disabled(nfsRights[j] == 'D' && !a.directory)
					}
				})
			}
			if a.directory {
				ui.Text(m.Inheritance).Weight(gfx.WeightMedium).Color(state.pal.text)
				for i := 0; i < len(m.Flags); i += 2 {
					ui.Row().FillWidth().Height(26).Items(ui.Center).Gap(12).Children(func() {
						for j := i; j < i+2; j++ {
							ui.Checkbox(&e.flags[j], m.Flags[j]).Grow(1).Basis(0)
						}
					})
				}
			}
		})
	})
}
