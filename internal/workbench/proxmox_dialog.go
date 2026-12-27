package workbench

import (
	"fmt"
	"strings"

	"motty/internal/proxmox"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var proxmoxProtocols = []string{"auto", "vnc", "spice"}

func (state *State) proxmoxProtocolLabel(mode string) string {
	if mode == "auto" {
		return state.messages.Proxmox.Auto
	}
	return strings.ToUpper(mode)
}

func (state *State) declareProxmoxDialog() {
	if state.modal != modalProxmox {
		return
	}
	p, m := &state.proxmox, state.messages.Proxmox
	spec := ui.DialogSpec{Title: proxmoxTitle, Width: 680, Layer: dialogLayer, Scope: dialogScope, CloseID: hitProxmoxClose}
	if p.editing {
		spec.InitialFocusID = proxmoxFields[0]
	}
	dialog := ui.Dialog(spec)
	dialog.Body(func() {
		switch {
		case p.deleting:
			ui.Text(fmt.Sprintf(m.Confirm, p.draft.Name)).Height(38).Ellipsis()
		case p.editing:
			state.declareProxmoxForm()
		default:
			state.declareProxmoxBrowser()
		}
		if p.message != "" {
			color := state.pal.muted
			if p.failed && p.pendingPin == "" {
				color = state.pal.danger
			}
			ui.TextSelectionArea(&p.messageSelection).Children(func() {
				ui.Paragraph(p.message, 0).FontSize(13).LineHeight(18).Color(color).FillWidth().Shrink(0)
			})
		}
	})
	dialog.Footer(func() {
		if p.pendingPin != "" && p.message != "" {
			label := m.TrustRetry
			if !p.editing {
				label = m.TrustSave
			}
			generation := p.generation
			if ui.Button(label).Primary().Clicked() {
				ui.After(func() { state.trustProxmox(generation) })
			}
		} else if p.editing && ui.Button(m.Test).Outline().Disabled(p.cancel != nil).Clicked() {
			ui.After(func() { state.loadProxmox(p.form(), listProxmoxVMs) })
		}
		if p.editing || p.deleting {
			if ui.Button(state.messages.Cancel).Secondary().Clicked() {
				ui.After(func() {
					if len(state.proxmoxServers) == 0 {
						state.closeModal()
						return
					}
					for _, s := range state.proxmoxServers {
						if s.ID == p.draft.ID {
							state.browseProxmox(s)
							return
						}
					}
					state.openProxmox()
				})
			}
			if p.deleting {
				if ui.Button(m.Remove).DangerOutline().Clicked() {
					ui.After(func() { state.saveProxmox(true) })
				}
			} else if p.pendingPin == "" && ui.Button(state.messages.Credentials.Save).Primary().Disabled(p.cancel != nil).Clicked() {
				ui.After(func() { state.saveProxmox(false) })
			}
		} else if ui.Button(m.Close).Secondary().Clicked() {
			ui.After(state.closeModal)
		}
	})
	if dialog.Dismissed() {
		// Escape dismisses during this paint. Resetting the form fields now
		// nils the state the frame is about to measure.
		ui.After(state.closeModal)
	}
}

func (state *State) declareProxmoxForm() {
	p, m := &state.proxmox, state.messages.Proxmox
	row := dialogRowHeight(ui.PageTheme())
	ui.Scroll().FillWidth().MaxHeight(dialogViewport().Height).Shrink(1).Scrollbars().Children(func() {
		ui.Column().Height(8*row + 4).PadX(4).Children(func() {
			labels := [...]string{state.messages.Credentials.Name, m.Endpoint, m.User, m.Proxy, m.Token, m.Fingerprint}
			hints := [...]string{proxmoxTitle, "https://pve.example.org:443/pve", "root@pam", "proxy.example.org:3128", "motty", "SHA256"}
			for i, label := range labels {
				p.fields[i].declare(state, &p.editors[i], dialogFieldSpec{ID: proxmoxFields[i], Label: label, Placeholder: hints[i], Height: row})
			}
			ids := []string{""}
			for _, c := range state.credentials {
				if !c.usesKey() {
					ids = append(ids, c.ID)
				}
			}
			ui.Column().Height(row).Gap(4).Children(func() {
				ui.Text(m.Credential).Weight(gfx.WeightMedium)
				ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
					ui.Select(&p.draft.Credential, ids, func(id string) string {
						if c, ok := state.credentialByID(id); ok && !c.usesKey() {
							return c.Name
						}
						return m.Credential
					}).Label(m.Credential).Grow(1).MinWidth(0)
					if ui.Button(state.messages.Credentials.Add).Outline().Disabled(p.cancel != nil).Clicked() {
						ui.After(func() { p.message = ""; state.credentialReturn = modalProxmox; state.openCredentialDialog("") })
					}
				})
			})
			ui.Column().Height(row).Gap(4).Children(func() {
				ui.Text(m.Default).Weight(gfx.WeightMedium)
				ui.Select(&p.draft.DefaultProtocol, proxmoxProtocols, state.proxmoxProtocolLabel).Label(m.Default).FillWidth()
			})
		})
	})
	if p.message != "" && p.tested != p.form() {
		if p.cancel != nil {
			p.cancel()
			p.cancel = nil
			p.generation++
		}
		p.pendingPin = ""
		p.message, p.failed = "", false
	}
}

func (state *State) declareProxmoxBrowser() {
	p, m := &state.proxmox, state.messages.Proxmox
	ui.Column().Height(min(float32(450), max(180, dialogViewport().Height-230))).FillWidth().Gap(8).Children(func() {
		ui.Row().Height(36).Gap(8).Items(ui.Center).FillWidth().Children(func() {
			selected := p.draft
			if ui.Select(&selected, state.proxmoxServers, func(s proxmoxServer) string { return s.Name + " · " + s.URL }).Label(m.Server).Grow(1).MinWidth(0).Changed() {
				ui.After(func() { state.browseProxmox(selected) })
			}
			if ui.Button(m.Add).Outline().Clicked() {
				ui.After(func() { p.edit(proxmoxServer{}) })
			}
			if ui.Button(m.Edit).Secondary().Clicked() {
				ui.After(func() { p.edit(p.draft) })
			}
			if ui.Button(m.Remove).DangerOutline().Clicked() {
				ui.After(func() { s := p.draft; p.reset(); p.deleting, p.draft = true, s })
			}
		})
		ui.Row().Height(34).Items(ui.Center).FillWidth().Children(func() {
			ui.Text(p.draft.User + " · " + m.Default + " · " + state.proxmoxProtocolLabel(p.draft.DefaultProtocol)).Color(state.pal.muted).Grow(1).Ellipsis()
			if ui.Button(m.Refresh).Small().Outline().Disabled(p.cancel != nil).Clicked() {
				ui.After(func() { state.loadProxmox(p.draft, listProxmoxVMs) })
			}
		})
		if len(p.rows) == 0 {
			if p.cancel == nil && !p.failed {
				ui.Text(m.Empty).Color(state.pal.muted).Ellipsis()
			}
			return
		}
		p.list.Header = func(index int) bool { return index >= 0 && index < len(p.rows) && p.rows[index].header != "" }
		ui.List(&p.list, len(p.rows), state.declareProxmoxRow).Grow(1).Basis(0).MinHeight(0).Scrollbars().Label(proxmoxTitle)
	})
}

func (state *State) proxmoxStatus(vm proxmox.VM) string {
	m := state.messages.Proxmox
	switch {
	case vm.Template:
		return m.Template
	case vm.Status == "running":
		return m.Running
	case vm.Status == "stopped":
		return m.Stopped
	default:
		return vm.Status
	}
}

func (state *State) declareProxmoxRow(row ui.ListRow) {
	p, m := &state.proxmox, state.messages.Proxmox
	if row.Index < 0 || row.Index >= len(p.rows) {
		return
	}
	r := &p.rows[row.Index]
	if r.header != "" {
		row.Element.Height(30).PadSides(0, 22, 0, 8).Items(ui.Center).Background(ui.PageTheme().Popover).Children(func() { ui.Text(r.header).Weight(gfx.WeightMedium).Ellipsis() })
		return
	}
	// The scrollbar is drawn over the row, so the right inset keeps the
	// connect button clear of it.
	row.Element.Height(44).PadSides(0, 22, 0, 8).Gap(10).Items(ui.Center).Children(func() {
		ui.Text(fmt.Sprintf("%d  %s", r.vm.ID, r.vm.Name)).Grow(1).MinWidth(0).Ellipsis()
		ui.Text(state.proxmoxStatus(r.vm)).Color(state.pal.muted).Width(86).Ellipsis()
		ui.Select(&r.protocol, proxmoxProtocols, state.proxmoxProtocolLabel).Label(m.Protocol).Width(106).Disabled(!r.canConnect())
		if ui.Button(state.messages.Connect).Small().Primary().Disabled(!r.canConnect() || p.cancel != nil || p.failed).Clicked() {
			selected := *r
			ui.After(func() { state.startProxmox(selected) })
		}
	})
}
