package workbench

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// The keychain's Deploy button opens this dialog. It is the one place a key's
// public half leaves Motty for a host: the dialog picks hosts, shows the exact
// key and fingerprint, and reports every host separately. Only supported stored
// keys are offered; a key that is a file path or a security-key handle has no
// private material in the vault to verify with afterwards.

var (
	hitHostKeyDeployClose       = tree.ID(dialogHits, "host-key-deploy-close")
	hitHostKeyDeploySubmit      = tree.ID(dialogHits, "host-key-deploy-submit")
	hitHostKeyDeploySwitch      = tree.ID(dialogHits, "host-key-deploy-switch")
	hitHostKeyDeployStop        = tree.ID(dialogHits, "host-key-deploy-stop")
	hitHostKeyDeployHosts       = tree.Sub(dialogHits, tree.Name("host-key-deploy-host"))
	hitHostKeyDeployStatus      = tree.Sub(dialogHits, tree.Name("host-key-deploy-status"))
	hitHostKeyDeployDescription = tree.ID(dialogHits, "host-key-deploy-description")
)

type hostKeyDeployView struct {
	keyRef      string
	fingerprint string
	selected    map[uint32]bool
	switchAuth  bool
	started     bool
	// collapsed names the groups the dialog has folded. It opens the way the
	// hosts page has its groups, and folding one here leaves the page alone.
	collapsed map[string]bool
	// hosts are the SSH hosts the tree lists, as indexes into the catalog, and
	// rows their places under the groups; both follow the catalog as of the
	// last open or fold.
	hosts   []int
	rows    []hostTreeRow
	results map[uint32]hostKeyDeployResult
	tree    ui.TreeState
	node    func(int) ui.TreeNode
	label   func(int) string
	content func(int)
	// c is the declaration in progress while the Tree asks for its rows.
	c ui.C
}

const (
	hostKeyDeployGroupRow = float32(32)
	hostKeyDeployHostRow  = float32(58)
	hostKeyDeployIndent   = float32(20)
)

func usableDeployIdentity(key identityRecord) bool {
	return key.Stored && key.Path != "" && strings.TrimSpace(key.PublicKey) != "" && key.Error == "" &&
		!key.SecurityKey && !key.Certificate
}

func (state *State) openHostKeyDeployment() {
	if state.activeSection != sectionKeys || state.modal != modalNone {
		return
	}
	key, ok := state.identityByID(state.selectedIdentityID)
	if !ok || !usableDeployIdentity(key) {
		return
	}
	state.hostKeyDeployView = hostKeyDeployView{
		keyRef:      key.Path,
		fingerprint: key.Fingerprint,
		selected:    make(map[uint32]bool),
		collapsed:   make(map[string]bool),
	}
	for _, group := range state.hostGroups {
		if !group.Expanded {
			state.hostKeyDeployView.collapsed[group.Name] = true
		}
	}
	state.rebuildHostKeyDeployRows()
	state.modal = modalHostKeyDeploy
}

func (state *State) deployTargets() []Host {
	hosts := make([]Host, 0, len(state.hosts))
	for _, host := range state.hosts {
		if host.isSSH() {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// rebuildHostKeyDeployRows lists the SSH hosts under their groups, in the order
// the hosts page uses. Once the deployment has started every group is open, so
// each chosen host's outcome is in view; a catalog without named groups lists
// the hosts alone.
func (state *State) rebuildHostKeyDeployRows() {
	v := &state.hostKeyDeployView
	v.hosts = v.hosts[:0]
	for index, host := range state.hosts {
		if host.isSSH() {
			v.hosts = append(v.hosts, index)
		}
	}
	state.sortHostIndexes(v.hosts)
	v.rows = state.appendHostTreeRows(v.rows[:0], v.hosts, nil, state.namedHostGroups() == 0, false, "", v.groupOpen, true)
}

func (v *hostKeyDeployView) groupOpen(group hostGroup) bool {
	return v.started || !v.collapsed[group.Name]
}

func (state *State) toggleHostKeyDeployGroup(index int) {
	v := &state.hostKeyDeployView
	if v.started || index < 0 || index >= len(state.hostGroups) {
		return
	}
	name := state.hostGroups[index].Name
	if v.collapsed[name] {
		delete(v.collapsed, name)
	} else {
		v.collapsed[name] = true
	}
	state.rebuildHostKeyDeployRows()
}

// hostKeyDeployEntry is row i of the tree, or false for a row the catalog no
// longer has: a paint may come between a change to the hosts and the rebuild.
func (state *State) hostKeyDeployEntry(i int) (hostTreeRow, bool) {
	rows := state.hostKeyDeployView.rows
	if i < 0 || i >= len(rows) {
		return hostTreeRow{}, false
	}
	entry := rows[i]
	if entry.Kind == hostTreeGroup {
		return entry, entry.GroupIndex < len(state.hostGroups)
	}
	return entry, entry.HostIndex < len(state.hosts)
}

// hostKeyDeployFns makes the functions the Tree keeps once: a method value made
// in a paint allocates, and the Tree asks for each row.
func (state *State) hostKeyDeployFns() {
	v := &state.hostKeyDeployView
	if v.node != nil {
		return
	}
	v.node, v.label, v.content = state.hostKeyDeployNode, state.hostKeyDeployLabel, state.hostKeyDeployRow
	v.tree.Node, v.tree.Indent = v.node, hostKeyDeployIndent
}

func (state *State) hostKeyDeployNode(i int) ui.TreeNode {
	entry, ok := state.hostKeyDeployEntry(i)
	switch {
	case !ok:
		return ui.TreeNode{Height: hostKeyDeployHostRow}
	case entry.Kind == hostTreeGroup:
		v := &state.hostKeyDeployView
		return ui.TreeNode{Depth: int(entry.Depth), Branch: true, Expanded: v.groupOpen(state.hostGroups[entry.GroupIndex]), Height: hostKeyDeployGroupRow}
	}
	return ui.TreeNode{Depth: int(entry.Depth), Height: hostKeyDeployHostRow}
}

func (state *State) hostKeyDeployLabel(i int) string {
	entry, ok := state.hostKeyDeployEntry(i)
	switch {
	case !ok:
		return ""
	case entry.Kind == hostTreeGroup:
		return state.hostGroupLabel(state.hostGroups[entry.GroupIndex])
	}
	return state.hosts[entry.HostIndex].Label
}

func deployHostSupported(host Host) bool {
	return host.isSSH() && !host.bootTerminal() && !host.tunnel && !host.interactiveOnly() &&
		host.CatalogID != "" && host.Address != "" && host.System != sshconn.SystemWindows
}

func (state *State) clickHostKeyDeployment(id gfx.ID) bool {
	if state.modal != modalHostKeyDeploy {
		return false
	}
	v := &state.hostKeyDeployView
	switch {
	case id == hitHostKeyDeployClose:
		if !state.hostKeyDeploy.running {
			state.closeModal()
			state.hostKeyDeployView = hostKeyDeployView{}
		}
	case id == hitHostKeyDeployStop:
		if state.hostKeyDeploy.running {
			state.cancelHostKeyDeployment()
		}
	case id == hitHostKeyDeploySwitch:
		if !v.started {
			v.switchAuth = !v.switchAuth
		}
	case id.Scope() == hitHostKeyDeployHosts:
		state.toggleHostKeyDeploySelection(uint32(item(id)))
	case id == hitHostKeyDeploySubmit:
		if v.started || state.hostKeyDeploy.running {
			return true
		}
		ids := make([]uint32, 0, len(v.selected))
		for _, host := range state.deployTargets() {
			if v.selected[host.ID] && deployHostSupported(host) {
				ids = append(ids, host.ID)
			}
		}
		if len(ids) == 0 || v.keyRef == "" {
			return true
		}
		v.started = true
		state.rebuildHostKeyDeployRows()
		state.startHostKeyDeployment(ids, v.keyRef, v.switchAuth)
	}
	return true
}

func (state *State) hostKeyDeployKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalHostKeyDeploy || event.Release || event.Key != gfx.KeyEscape {
		return gfx.EventResult{}
	}
	if state.hostKeyDeploy.running {
		return gfx.EventResult{Handled: true}
	}
	state.closeModal()
	state.hostKeyDeployView = hostKeyDeployView{}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitKeysMore}
}

func (state *State) declareHostKeyDeployment(c ui.C) {
	if state.modal != modalHostKeyDeploy {
		return
	}
	v, m := &state.hostKeyDeployView, state.messages
	key, hasKey := state.identityByID(state.selectedIdentityID)
	if !hasKey || key.Path != v.keyRef {
		hasKey = false
	}
	title := m.KeyDeployTitle
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: title, Width: 720, Height: min(590, max(360, dialogViewport(c).Height-80)),
		Layer: dialogLayer, Scope: dialogScope, NoClose: true, CloseID: hitHostKeyDeployClose,
	})
	dialog.Body(func() {
		body := ui.Column(c).Fill().Gap(8)
		body.Children(func() {
			description := m.KeyDeployDescription
			if hasKey {
				description = fmt.Sprintf(m.KeyDeployDescriptionFmt, key.Name, key.Fingerprint)
			}
			ui.Paragraph(c, description, 4).Color(state.pal.muted).FillWidth().Shrink(0).Hit(hitHostKeyDeployDescription, m.KeyDeployDescriptionHint).Tooltip(m.KeyDeployDescriptionHint)
			if !hasKey {
				ui.Paragraph(c, m.KeyDeployKeyUnavailable, 2).Color(state.pal.danger).FillWidth().Shrink(0)
				return
			}
			if !v.started {
				ui.Checkbox(c, state.pageFlag(v.switchAuth), m.KeyDeploySwitch).Hit(hitHostKeyDeploySwitch, m.KeyDeploySwitch).Shrink(0).Tooltip(m.KeyDeploySwitchDescription)
			}
			if len(v.hosts) == 0 {
				ui.Paragraph(c, m.KeyDeployNoHosts, 2).Color(state.pal.muted).FillWidth().Shrink(0)
				return
			}
			v.results = make(map[uint32]hostKeyDeployResult, len(state.hostKeyDeploy.results))
			for _, result := range state.hostKeyDeploy.results {
				v.results[result.HostID] = result
			}
			state.hostKeyDeployFns()
			v.c = c
			ui.Tree(c, &v.tree, len(v.rows), v.label, v.content).Grow(1).Basis(0).MinHeight(0).Scrollbars().ScrollbarSize(catalogBarGutter).Label(title)
			v.c = nil
			if i, ok := v.tree.Toggled(); ok {
				state.hostKeyDeployChange(c, i, false)
			}
			if i, ok := v.tree.Chosen(); ok {
				state.hostKeyDeployChange(c, i, true)
			}
		})
	})
	dialog.Footer(func() {
		actions := []components.ButtonAction{{ID: hitHostKeyDeployClose, Label: m.KeyDeployClose, Disabled: state.hostKeyDeploy.running, Variant: components.ButtonSecondary}}
		if state.hostKeyDeploy.running {
			actions = append(actions, components.ButtonAction{ID: hitHostKeyDeployStop, Label: m.KeyDeployStop, Disabled: state.hostKeyDeploy.canceled, Variant: components.ButtonSecondary})
		} else if !v.started {
			actions = append(actions, components.ButtonAction{ID: hitHostKeyDeploySubmit, Label: m.KeyDeploySubmit, Disabled: len(v.selected) == 0 || !hasKey, Variant: components.ButtonDefault})
		}
		state.dialogActionFooter(c, actions...)
	})
}

// hostKeyDeployRow declares what is in row i after the Tree's chevron: a
// group's name and count, or a host's checkbox, address and outcome.
func (state *State) hostKeyDeployRow(i int) {
	v := &state.hostKeyDeployView
	c, m := v.c, state.messages
	entry, ok := state.hostKeyDeployEntry(i)
	if c == nil || !ok {
		return
	}
	pal := state.pal
	if entry.Kind == hostTreeGroup {
		group := state.hostGroups[entry.GroupIndex]
		folder := lucideIcons[iconFolderSolid]
		if v.groupOpen(group) {
			folder = lucideIcons[iconFolderSolidOpen]
		}
		label := group.Label
		if group.Name == "" {
			label = m.HostGroupDefault
		}
		ui.Row(c).Fill().Gap(6).Items(ui.Center).Children(func() {
			ui.Icon(c, folder).Size(16, 16).Shrink(0)
			ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Shrink(1)
			ui.Text(c, group.Digits).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).Shrink(0)
		})
		return
	}
	host := state.hosts[entry.HostIndex]
	result, done := v.results[host.ID]
	ui.Row(c).Fill().PadX(3).Items(ui.Center).Gap(8).Children(func() {
		if !v.started {
			ui.Checkbox(c, state.pageFlag(v.selected[host.ID]), "").Hit(hitHostKeyDeployHosts.At(int(host.ID)), host.Label).Disabled(!deployHostSupported(host)).Shrink(0)
		}
		ui.Column(c).Grow(1).Shrink(1).Children(func() {
			ui.Text(c, host.Label).Color(pal.text).Ellipsis()
			detail := host.User + "@" + net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port)))
			if host.Port == 0 {
				detail = host.User + "@" + net.JoinHostPort(host.Address, "22")
			}
			ui.Paragraph(c, detail, 2).FontSize(metrics.FontSizeS).Color(pal.muted).FillWidth()
		})
		status, color := "", pal.muted
		switch {
		case !deployHostSupported(host):
			status = m.KeyDeployHostUnsupported
		case done && result.Error != "":
			status, color = state.hostKeyDeployError(result), pal.danger
		case done && result.Switched:
			status, color = m.KeyDeploySwitched, pal.text
		case done && result.Imported:
			status, color = m.KeyDeployInstalled, pal.text
		case v.started && state.hostKeyDeploy.running:
			status = m.KeyDeployWaiting
		}
		if status != "" {
			ui.Text(c, status).FontSize(metrics.FontSizeS).Color(color).Width(190).Ellipsis().Hit(hitHostKeyDeployStatus.At(int(host.ID)), status).Tooltip(status)
		}
	})
}

// hostKeyDeployChange applies a press the Tree reported in this declaration: a
// group's chevron or row folds or opens it, and a host's row, like its
// checkbox, chooses it. The change runs after the paint that declared the rows.
func (state *State) hostKeyDeployChange(c ui.C, i int, chosen bool) {
	entry, ok := state.hostKeyDeployEntry(i)
	if !ok {
		return
	}
	if entry.Kind == hostTreeGroup {
		group := entry.GroupIndex
		c.After(func() { state.toggleHostKeyDeployGroup(group) })
		return
	}
	if chosen && !state.hostKeyDeployView.started {
		hostID := state.hosts[entry.HostIndex].ID
		c.After(func() { state.toggleHostKeyDeploySelection(hostID) })
	}
}

func (state *State) toggleHostKeyDeploySelection(hostID uint32) {
	v := &state.hostKeyDeployView
	if host, ok := state.hostByID(hostID); !ok || !deployHostSupported(host) || v.started {
		return
	}
	if v.selected[hostID] {
		delete(v.selected, hostID)
	} else {
		v.selected[hostID] = true
	}
}

func (state *State) hostKeyDeployError(result hostKeyDeployResult) string {
	m := state.messages
	if result.Imported {
		// Each message states once that the key is on the server.
		switch result.Error {
		case hostKeyDeployErrorCertificate:
			return m.KeyDeployCertUnsupported
		case hostKeyDeployErrorNotVerified:
			return m.KeyDeployNotVerified
		case hostKeyDeployErrorCanceled:
			return m.KeyDeployKeptCanceled
		case hostKeyDeployErrorHostChanged, hostKeyDeployErrorRouteChanged:
			return m.KeyDeployChanged
		case hostKeyDeployErrorSave:
			return m.KeyDeploySaveFailed
		case hostKeyDeployErrorHostKey:
			return m.KeyDeployVerifyHostKey
		case hostKeyDeployErrorTimeout:
			return m.KeyDeployVerifyTimeout
		}
		return m.KeyDeployVerifyFailed
	}
	switch result.Error {
	case hostKeyDeployErrorCanceled:
		return m.KeyDeployCanceled
	case hostKeyDeployErrorKeyUnavailable:
		return m.KeyDeployKeyUnavailable
	case hostKeyDeployErrorUnsupportedHost:
		return m.KeyDeployHostUnsupported
	case hostKeyDeployErrorRoute:
		return m.KeyDeployRouteUnsupported
	case hostKeyDeployErrorNotConfirmed:
		return m.KeyDeployNotConfirmed
	case hostKeyDeployErrorRemoteAccount:
		return m.KeyDeployRemoteUnsupported
	case hostKeyDeployErrorNotRegular:
		return m.KeyDeployNotRegular
	case hostKeyDeployErrorUnwritable:
		return m.KeyDeployUnwritable
	case hostKeyDeployErrorHostKey:
		return m.KeyDeployHostKey
	case hostKeyDeployErrorAuth:
		return m.KeyDeployAuthFailed
	case hostKeyDeployErrorNoPassword:
		return m.KeyDeployNoPassword
	case hostKeyDeployErrorTimeout:
		return m.KeyDeployTimeout
	}
	return m.KeyDeployFailed
}
