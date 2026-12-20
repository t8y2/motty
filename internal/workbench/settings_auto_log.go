package workbench

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
)

// This object lives only in the device document. Neither a synced preference
// nor a host imported from another machine may opt this computer into capture.
type autoLogSettings struct {
	Enabled   bool   `json:"enabled,omitempty"`
	Directory string `json:"directory,omitempty"`
	Days      int    `json:"days,omitempty"`
}

func (cfg autoLogSettings) retention() int {
	switch cfg.Days {
	case 7, 30, 90, -1:
		return cfg.Days
	default:
		return 30
	}
}

var (
	hitAutoLog       = tree.ID(settingsHits, "auto-output-log")
	hitAutoLogFolder = tree.ID(settingsHits, "auto-output-log-folder")
	hitAutoLogReveal = tree.ID(settingsHits, "auto-output-log-reveal")
)

func (state *State) applyAutoLog(cfg autoLogSettings) {
	if browserPlatform() || cfg.Directory != "" && !filepath.IsAbs(cfg.Directory) {
		cfg = autoLogSettings{}
	}
	if cfg.Directory == "" {
		cfg.Enabled = false
	}
	previous := state.autoLog
	state.autoLog = cfg
	if !previous.Enabled || cfg == previous {
		return
	}
	for i := range state.sessions {
		session := &state.sessions[i]
		t := session.term
		if t == nil || t.outputLog.auto == nil {
			continue
		}
		switch {
		case !cfg.Enabled:
			state.stopTerminalOutputLog(t)
		case cfg.Directory != previous.Directory:
			// Redirect only running logs. Do not resume a tab stopped by the user
			// or start logging an older connection without its consent.
			strip := t.outputLog.strip
			state.stopTerminalOutputLog(t)
			state.startAutoOutputLog(session)
			t.outputLog.strip = strip
		default:
			t.outputLog.auto.days.Store(int32(cfg.retention()))
		}
	}
}

func (state *State) changeAutoLog(toggle bool) {
	if browserPlatform() {
		return
	}
	cfg := state.autoLog
	if toggle {
		cfg.Enabled = !cfg.Enabled
	}
	if !toggle || cfg.Enabled && cfg.Directory == "" {
		dir, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: state.messages.Tools.AutoLogFolder, InitialDirectory: cfg.Directory})
		if errors.Is(err, app.ErrCanceled) || err == nil && dir == "" {
			return
		}
		if err != nil || !filepath.IsAbs(dir) {
			state.showActionFailure(state.messages.Tools.AutoLogFolder, err, state.messages.ActionFeedback.FilePickerFailed)
			return
		}
		cfg.Directory = filepath.Clean(dir)
	}
	state.applyAutoLog(cfg)
	state.save()
}

func (state *State) paintAutoLog(page *settingsPage) {
	if browserPlatform() {
		return
	}
	m := state.messages.Tools
	cfg := &state.autoLog
	page.toggleRow(m.AutoLogRow, m.AutoLogNotice, cfg.Enabled, hitAutoLog)
	actions := []components.ButtonAction{{ID: hitAutoLogFolder, Label: m.FilesDownloadChoose, Variant: components.ButtonDefault}}
	if cfg.Directory != "" {
		actions = append(actions, components.ButtonAction{ID: hitAutoLogReveal, Label: m.AutoLogReveal, Variant: components.ButtonGhost})
	}
	page.actionRow(m.AutoLogFolder, elideMiddleRunes(cfg.Directory, 64), false, actions...)
	days := cfg.retention()
	settingsSelectRow(page, m.AutoLogRetention, m.AutoLogLimit, &days, []int{7, 30, 90, -1}, func(n int) string {
		if n < 0 {
			return m.AutoLogForever
		}
		return fmt.Sprintf(m.AutoLogDaysFmt, n)
	}, nil, func() {
		next := state.autoLog
		next.Days = days
		state.applyAutoLog(next)
		state.save()
	})
}
