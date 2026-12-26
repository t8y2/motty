package workbench

import (
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/kvm"
)

func mib(kib uint64) string {
	return strconv.FormatFloat(float64(kib)/1024, 'f', -1, 64)
}

// diskSize formats a configured disk capacity; zero means unknown.
func diskSize(bytes uint64) string {
	if bytes == 0 {
		return "—"
	}
	units := [...]struct {
		size uint64
		name string
	}{{1 << 40, "TiB"}, {1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}}
	for _, unit := range units {
		if bytes < unit.size {
			continue
		}
		if bytes%unit.size == 0 {
			return strconv.FormatUint(bytes/unit.size, 10) + " " + unit.name
		}
		text := strconv.FormatFloat(float64(bytes)/float64(unit.size), 'f', 1, 64)
		text = strings.TrimSuffix(strings.TrimSuffix(text, "0"), ".")
		return text + " " + unit.name
	}
	return strconv.FormatUint(bytes, 10) + " B"
}

func (w *kvmWindow) askVM(vm kvm.VM, text string, action func()) {
	copy := vm
	w.confirmVM = &copy
	w.confirm, w.pending = text, action
	w.window.Invalidate()
}

func (w *kvmWindow) confirmation() {
	m, p := w.owner.messages.KVM, w.owner.pal
	ui.Column().Fill().Justify(ui.Center).Gap(14).Children(func() {
		name, identity := "", ""
		if w.confirmVM != nil {
			name, identity = w.confirmVM.Name, w.confirmVM.ID+"  ·  "+w.confirmVM.Source
		}
		ui.Text(name).FontSize(19).Weight(gfx.WeightMedium).Color(p.text).Ellipsis()
		ui.Text(identity).Color(p.muted)
		ui.Scroll().FillWidth().MaxHeight(280).Scrollbars().Pad(14).Background(p.surfaceSoft).Radius(8).Gap(8).Children(func() {
			for _, line := range strings.Split(w.confirm, "\n") {
				color := p.text
				if line == m.Risk {
					color = p.danger
				}
				ui.Text(line).Color(color).Ellipsis().Shrink(0)
			}
		})
		ui.Row().FillWidth().Gap(8).Children(func() {
			ui.Spacer()
			if ui.Button(m.Cancel).Outline().Clicked() {
				ui.After(func() { w.pending = nil; w.confirmVM = nil; w.window.Invalidate() })
			}
			btn := ui.Button(m.Confirm)
			if strings.Contains(w.confirm, m.Risk) {
				btn.Danger()
			}
			if btn.Clicked() {
				next := w.pending
				ui.After(func() {
					w.pending = nil
					w.confirmVM = nil
					next()
					if w.ctx.Err() == nil {
						w.window.Invalidate()
					}
				})
			}
		})
	})
}
