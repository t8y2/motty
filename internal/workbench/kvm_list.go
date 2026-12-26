package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/kvm"
)

type kvmListResources struct {
	cpu, memory, note           ui.Field
	originalCPU, originalMemory string
	originalNote                string
}

func kvmResourceKey(vm kvm.VM) string { return vm.Source + ":" + vm.ID }

func (w *kvmWindow) listResources(vm kvm.VM) *kvmListResources {
	if w.resources == nil {
		w.resources = make(map[string]*kvmListResources)
	}
	key := kvmResourceKey(vm)
	if r := w.resources[key]; r != nil {
		return r
	}
	r := &kvmListResources{
		originalCPU:    w.vmCPU(vm),
		originalMemory: strings.TrimSuffix(w.vmMemory(vm), " MiB"),
	}
	if base := w.info[key].baseline; base.VM.ID != "" {
		r.originalCPU = strconv.Itoa(base.Settings.VCPU)
		if base.Settings.MaxMemoryKiB > 0 {
			r.originalMemory = mib(base.Settings.MaxMemoryKiB)
		}
		r.originalNote = base.Settings.Description
	}
	r.cpu.SetText(r.originalCPU)
	r.memory.SetText(r.originalMemory)
	r.note.SetText(r.originalNote)
	w.resources[key] = r
	return r
}

func (w *kvmWindow) declare() {
	p, m := w.owner.pal, w.owner.messages.KVM
	ui.Column().Fill().Background(p.workspace).Children(func() {
		declareWindowTitlebar(p, m.Title, w.subtitle)
		ui.Column().FillWidth().Grow(1).MinHeight(0).Pad(18).Gap(12).Children(func() {
			if w.pending != nil {
				w.confirmation()
				return
			}
			if w.busy || w.err != nil || w.notice != "" {
				message, color := w.notice, p.success
				if w.err != nil {
					message, color = w.failure(), p.danger
				}
				if w.busy {
					message, color = m.Loading, p.muted
					if w.writing {
						message = m.Saving
					}
				}
				ui.Row().FillWidth().Pad(10).Radius(7).Background(withAlpha(color, 0.09)).Shrink(0).Children(func() {
					ui.Paragraph(message, 3).Color(color).FillWidth()
				})
			}
			w.inventory()
		})
	})
}

func (w *kvmWindow) filterLabel(n int) string {
	m := w.owner.messages.KVM
	return [...]string{m.All, m.Running, m.Stopped, m.Paused}[n]
}

func guestGroup(state string) int {
	switch state {
	case "running":
		return 1
	case "stopped", "shut off":
		return 2
	case "paused", "suspended":
		return 3
	}
	return 0
}

func (w *kvmWindow) filterRows() {
	query := strings.ToLower(strings.TrimSpace(w.search.Text()))
	w.filtered = w.filtered[:0]
	for _, vm := range w.rows {
		if w.filter != 0 && guestGroup(vm.State) != w.filter {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(vm.Name), query) || strings.Contains(strings.ToLower(vm.ID), query) {
			w.filtered = append(w.filtered, vm)
		}
	}
}

func (w *kvmWindow) dirtyVM() *kvm.VM {
	for i := range w.rows {
		vm := w.rows[i]
		if r := w.resources[kvmRowKey(vm)]; r != nil && r.dirty() {
			return &vm
		}
	}
	return nil
}

func (w *kvmWindow) badge(state string) {
	p := w.owner.pal
	color := p.muted
	group := guestGroup(state)
	if group > 0 {
		state = w.filterLabel(group)
	}
	switch group {
	case 1:
		color = p.success
	case 3:
		color = p.warning
	}
	if state == "crashed" || state == "error" {
		color = p.danger
	}
	ui.Row().Height(24).PadX(10).Items(ui.Center).Radius(12).Background(withAlpha(color, 0.12)).Children(func() {
		ui.Text(state).FontSize(12).Weight(gfx.WeightMedium).Color(color).Ellipsis()
	})
}

func (w *kvmWindow) inventory() {
	p, m := w.owner.pal, w.owner.messages.KVM
	w.ensureKVMColumns()
	contentWidth := max(ui.PageBounds().Width-36-28, 0)
	widths := kvmColumnLayout(max(contentWidth-(kvmColumnCount-1)*kvmColumnGap, 0), w.owner.kvmColumnWidths)
	w.columnWidths = widths
	ui.Row().FillWidth().Height(36).Items(ui.Center).Gap(10).Children(func() {
		if ui.Choice(&w.filter, []int{0, 1, 2, 3}, w.filterLabel).Width(330).FillHeight().Changed() {
			w.list.Select(-1)
		}
		ui.TextField(&w.search, m.Search, m.Search).Grow(1).MinWidth(0)
		if w.query != w.search.Text() {
			w.query = w.search.Text()
			w.list.Select(-1)
		}
		if w.search.Text() != "" && ui.Button(w.owner.messages.SearchClear).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Clicked() {
			w.search.SetText("")
			w.list.Select(-1)
		}
		if ui.Button(w.owner.messages.Tools.RemoteRefresh).Icon(lucideIcons[iconRefresh]).Outline().Disabled(w.busy).Clicked() {
			ui.After(func() {
				if vm := w.dirtyVM(); vm != nil {
					w.askVM(*vm, m.Dirty+"\n"+m.Discard, func() {
						w.resources = nil
						w.err, w.notice = nil, ""
						w.refresh()
					})
					return
				}
				w.notice = ""
				w.refresh()
			})
		}
	})
	w.filterRows()
	rows := w.filtered
	ui.Column().Grow(1).FillWidth().MinHeight(0).Radius(9).Background(p.surfaceSoft).Children(func() {
		ui.Stack().FillWidth().Height(36).Children(func() {
			ui.Row().FillWidth().Height(36).PadX(14).Gap(kvmColumnGap).Items(ui.Center).Children(func() {
				ui.Text(m.Name).Width(widths[kvmColumnName]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text("CPU").Width(widths[kvmColumnCPU]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text(m.MemoryLabel).Width(widths[kvmColumnMemory]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text(m.Networks).Width(widths[kvmColumnNetwork]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text(m.Disks).Width(widths[kvmColumnDisk]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text(m.Status).Width(widths[kvmColumnStatus]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text(m.Source).Width(widths[kvmColumnSource]).Color(p.muted).Ellipsis().Shrink(0)
				ui.Text(m.Notes).Width(widths[kvmColumnNote]).Color(p.muted).Ellipsis().Shrink(0)
			})
			control := ui.Control(m.Inventory, &w.columnResize.handlers).Fill().Draw(w.columnResize.draw)
			control.HitWith(control.N().ID, m.Inventory, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
		})
		ui.Divider().Background(p.line)
		if len(rows) == 0 {
			label := m.Empty
			if len(w.rows) > 0 {
				label = w.owner.messages.NoMatches
			} else if w.busy || w.err != nil {
				label = m.Inventory
			}
			ui.Column().Grow(1).FillWidth().Items(ui.Center).Justify(ui.Center).Gap(12).Children(func() {
				ui.Icon(lucideIcons[iconKVM]).Size(36, 36).Color(p.muted)
				ui.Text(label).Color(p.muted)
			})
			return
		}
		ui.List(&w.list, len(rows), func(row ui.ListRow) {
			vm := rows[row.Index]
			el := row.Element.Height(46).FillWidth().PadX(14).Gap(kvmColumnGap).Items(ui.Center).Label(vm.Name).EllipsisTooltip(true).Hover(ui.Look{}.Background(p.workspace))
			if row.Selected() {
				el.Background(withAlpha(w.owner.theme.Primary, 0.16))
			}
			el.Children(func() {
				ui.Text(vm.Name).Width(widths[kvmColumnName]).Weight(gfx.WeightMedium).Ellipsis().Color(p.text)
				r := w.listResources(vm)
				r.syncInvalid()
				ui.TextField(&r.cpu, "CPU", "—").Width(widths[kvmColumnCPU]).Height(32).Disabled(w.busy)
				ui.TextField(&r.memory, m.MemoryLabel, "—").Width(widths[kvmColumnMemory]).Height(32).Disabled(w.busy)
				ui.Text(w.vmNetwork(vm)).Width(widths[kvmColumnNetwork]).Color(p.muted).Ellipsis()
				ui.Text(w.vmDisks(vm)).Width(widths[kvmColumnDisk]).Color(p.muted).Ellipsis()
				ui.Row().Width(widths[kvmColumnStatus]).Children(func() { w.badge(vm.State) })
				ui.Text(vm.Source).Width(widths[kvmColumnSource]).Color(p.muted).Ellipsis()
				ui.TextField(&r.note, m.Notes, "—", ui.MaxLength(kvm.MaxNoteRunes)).Width(widths[kvmColumnNote]).Height(32).Disabled(w.busy)
			})
		}).Grow(1).MinHeight(0).FillWidth().Scrollbars().Label(m.Inventory)
	})
	ui.Flow().FillWidth().Gap(8).LineGap(6).Items(ui.Center).Justify(ui.End).Children(func() {
		ui.Text(fmt.Sprintf("%s   %d / %d", m.Inventory, len(rows), len(w.rows))).Color(p.muted)
		i := w.list.Selected()
		valid := i >= 0 && i < len(rows)
		if valid {
			selected := rows[i]
			w.selected = &selected
			ui.Text(rows[i].Name).Color(p.text).Ellipsis().Shrink(1)
		} else {
			w.selected = nil
		}
		if valid {
			vm := rows[i]
			r := w.listResources(vm)
			r.syncInvalid()
			runnable := r.validate() == nil
			if ui.Button(m.Save).Small().Primary().Disabled(w.busy || !r.dirty() || !runnable).Clicked() {
				ui.After(func() { w.saveListResources(vm, r.cpu.Text(), r.memory.Text(), r.note.Text()) })
			}
			if r.dirty() && ui.Button(m.DiscardEdits).Small().Outline().Disabled(w.busy).Clicked() {
				ui.After(func() {
					r.discard()
					if w.err != nil {
						w.err = nil
					}
					w.window.Invalidate()
				})
			}
			for _, item := range []struct {
				action kvm.Action
				label  string
			}{{kvm.Start, m.Start}, {kvm.Shutdown, m.Shutdown}, {kvm.Reboot, m.Reboot}} {
				available := item.action.Available(vm.State)
				button := ui.Button(item.label).Small().Outline().Disabled(w.busy || !available)
				question := item.label + " · " + vm.Name + "?"
				if item.action == kvm.Reboot {
					button = button.Tooltip(m.RebootDetail)
					question += "\n" + m.RebootDetail
				}
				if button.Clicked() && available {
					ui.After(func() { w.askVM(vm, question, func() { w.powerVM(vm, item.action) }) })
				}
			}
		}
	})
}

func (w *kvmWindow) vmNote(vm kvm.VM) string {
	if base := w.info[kvmRowKey(vm)].baseline; base.VM.ID != "" && base.Settings.Description != "" {
		return base.Settings.Description
	}
	return "—"
}

func (w *kvmWindow) vmCPU(vm kvm.VM) string {
	if vm.VCPU > 0 {
		return strconv.Itoa(vm.VCPU)
	}
	return "—"
}

func (w *kvmWindow) vmMemory(vm kvm.VM) string {
	if vm.MaxMemoryKiB > 0 {
		return mib(vm.MaxMemoryKiB) + " MiB"
	}
	return "—"
}

// vmNetwork shows each attachment's network or bridge, with its IPv4 when
// available. MAC addresses and interface names are never shown.
func (w *kvmWindow) vmNetwork(vm kvm.VM) string {
	networks := w.info[kvmRowKey(vm)].Networks
	if len(networks) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(networks))
	for _, network := range networks {
		source := network.Source
		if source == "" {
			source = "—"
		}
		if len(network.IPs) > 0 {
			source += " " + strings.Join(network.IPs, ",")
		}
		parts = append(parts, source)
	}
	return strings.Join(parts, "; ")
}

// vmDisks shows each disk's target and configured capacity.
func (w *kvmWindow) vmDisks(vm kvm.VM) string {
	disks := w.info[kvmRowKey(vm)].Disks
	if len(disks) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(disks))
	for _, disk := range disks {
		parts = append(parts, disk.Target+" "+diskSize(disk.Size))
	}
	return strings.Join(parts, ", ")
}
