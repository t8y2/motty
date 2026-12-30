package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/ui"
	"motty/internal/slurm"
)

type slurmPreferences struct {
	PortRange string `json:"port_range,omitempty"`
	Collector string `json:"collector,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Python    string `json:"python,omitempty"`
}

var slurmModes = []string{"basic", "tcp", "slurm", "hybrid"}
var slurmHostModes = append([]string{""}, slurmModes...)

func slurmHostMode(m string) string {
	if m == "ssh" {
		return "tcp"
	}
	if slices.Contains(slurmModes, m) {
		return m
	}
	return ""
}

func (p slurmPreferences) effective(host Host) slurmPreferences {
	if m := slurmHostMode(host.SlurmMode); m != "" {
		p.Mode = m
	}
	p.Mode = slurmHostMode(p.Mode)
	if p.Mode == "" {
		p.Mode = "hybrid"
	}
	if p.Mode != "tcp" {
		p.PortRange = ""
	}
	if p.Mode == "tcp" || p.Collector != "shell" {
		p.Collector = "python"
	} else {
		p.Python = ""
	}
	return p
}

func (s *State) slurmModeLabel(mode string) string {
	if i := slices.Index(slurmModes, mode); i >= 0 {
		return s.slurmText().Modes[i]
	}
	return s.slurmText().Inherit
}

func (s *State) paintSlurmSettings(page *settingsPage) {
	m := s.slurmText()
	page.group("Slurm", func() {
		opt := s.slurmPrefs.effective(Host{})
		changed := func() { s.save(); s.invalidateRemoteToolsWindows() }
		// Keep the selected mode visible and let users compare the others before switching.
		describe := func(b ui.Box) ui.Box {
			var lines [len(m.Modes)]string
			for i, label := range m.Modes {
				lines[i] = label + "  " + m.Descriptions[i]
			}
			return b.OverflowTooltip(strings.Join(lines[:], "\n"))
		}
		settingsSelectRow(page, m.Mode, m.Descriptions[slices.Index(slurmModes, opt.Mode)], &opt.Mode, slurmModes, s.slurmModeLabel, describe, func() {
			s.slurmPrefs.Mode = opt.Mode
			changed()
		})
		if opt.Mode != "tcp" {
			settingsSelectRow(page, m.Collector, "", &opt.Collector, []string{"shell", "python"}, func(value string) string {
				if value == "shell" {
					return m.Shell
				}
				return "Python 3"
			}, nil, func() {
				s.slurmPrefs.Collector = opt.Collector
				changed()
			})
		}
		if opt.Collector == "shell" {
			return
		}
		field := func(label, hint string, editor *ui.Field, value *string, valid bool) {
			path := strings.TrimSpace(editor.Text())
			page.lineWith(label, hint, 235, func() {
				ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
					ui.TextField(editor, label, m.Auto).Grow(1).MinWidth(0).Height(32)
					if path != *value && ui.Button(s.messages.SettingsLocalStartupSave).Small().Disabled(!valid).Clicked() {
						ui.After(func() { *value = path; changed() })
					}
				})
			})
		}
		path := strings.TrimSpace(s.slurmPython.Text())
		hint := ""
		valid := slurm.ValidPython(path)
		if !valid {
			hint = m.BadPython
		}
		field(m.Python, hint, &s.slurmPython, &s.slurmPrefs.Python, valid)
		if opt.Mode == "tcp" {
			valid = slurm.ValidPortRange(strings.TrimSpace(s.slurmPorts.Text()))
			hint = ""
			if !valid {
				hint = m.BadPorts
			}
			field(m.Ports, hint, &s.slurmPorts, &s.slurmPrefs.PortRange, valid)
		}
	})
}

func (s *State) slurmConfig() slurmPreferences {
	if w := s.remoteWindow; w != nil && w.owner != nil {
		h := w.session.host
		if h.CatalogID != "" {
			if saved, ok := w.owner.hostByCatalogID(h.CatalogID); ok {
				h.SlurmMode = saved.SlurmMode
			}
		}
		return w.owner.slurmPrefs.effective(h)
	}
	return s.slurmPrefs.effective(Host{})
}

func (s *State) openSlurmSettings() {
	if w := s.remoteWindow; w != nil && w.owner != nil {
		owner := w.owner
		owner.openSettingsCategory(settingsConnection)
		owner.settings.jump, owner.settings.locate = "Slurm", "Slurm"
		owner.invalidateWindow()
	}
}
