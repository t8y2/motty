package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/outputlog"
)

// This object lives only in the device document. Neither a synced preference
// nor a host imported from another machine may opt this computer into capture.
type autoLogSettings struct {
	Enabled    bool   `json:"enabled,omitempty"`
	Directory  string `json:"directory,omitempty"`
	Days       int    `json:"days,omitempty"`
	FileSizeMB int    `json:"file_size_mb,omitempty"`
	KeepFiles  int    `json:"keep_files,omitempty"`
}

// Keep the live path absolute for the writer, picker and Reveal action.
// Only folders inside a portable copy should move with its executable.
func (cfg autoLogSettings) forStorage(portableRoot string) autoLogSettings {
	if portableRoot != "" && cfg.Directory != "" {
		if rel, err := filepath.Rel(portableRoot, cfg.Directory); err == nil && filepath.IsLocal(rel) {
			cfg.Directory = filepath.ToSlash(rel)
		}
	}
	return cfg
}

func (cfg autoLogSettings) resolved(portableRoot string) autoLogSettings {
	dir := filepath.FromSlash(cfg.Directory)
	if portableRoot != "" && filepath.IsLocal(dir) {
		cfg.Directory = filepath.Join(portableRoot, dir)
	}
	return cfg
}

func (cfg autoLogSettings) retention() int {
	switch cfg.Days {
	case 7, 30, 90, -1:
		return cfg.Days
	default:
		return 30
	}
}

func (cfg autoLogSettings) fileSizeMB() int {
	if cfg.FileSizeMB >= outputlog.MinSegmentMiB && cfg.FileSizeMB <= outputlog.MaxSegmentMiB {
		return cfg.FileSizeMB
	}
	return outputlog.DefaultSegmentMiB
}

func (cfg autoLogSettings) keepFiles() int {
	if cfg.KeepFiles >= outputlog.MinMaxFiles && cfg.KeepFiles <= outputlog.MaxMaxFiles {
		return cfg.KeepFiles
	}
	return outputlog.DefaultMaxFiles
}

var (
	hitAutoLog             = tree.ID(settingsHits, "auto-output-log")
	hitAutoLogFolder       = tree.ID(settingsHits, "auto-output-log-folder")
	hitAutoLogReveal       = tree.ID(settingsHits, "auto-output-log-reveal")
	hitAutoLogSegmentMinus = tree.ID(settingsHits, "auto-output-log-segment-minus")
	hitAutoLogSegmentValue = tree.ID(settingsHits, "auto-output-log-segment-value")
	hitAutoLogSegmentPlus  = tree.ID(settingsHits, "auto-output-log-segment-plus")
	hitAutoLogKeepMinus    = tree.ID(settingsHits, "auto-output-log-keep-minus")
	hitAutoLogKeepValue    = tree.ID(settingsHits, "auto-output-log-keep-value")
	hitAutoLogKeepPlus     = tree.ID(settingsHits, "auto-output-log-keep-plus")
	autoLogStepperWidth    = float32(180)
	autoLogValueWidth      = float32(84)
	autoLogFileSizeStep    = 16
	autoLogKeepStep        = 1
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
			t.outputLog.auto.segmentMB.Store(int32(cfg.fileSizeMB()))
			t.outputLog.auto.keepFiles.Store(int32(cfg.keepFiles()))
		}
	}
}

func (state *State) changeAutoLog(toggle bool) bool {
	return changeAutoLogContext(state, toggle, context.Background())
}

// changeAutoLogContext ignores a folder chosen after the requesting call ends.
func changeAutoLogContext(state *State, toggle bool, ctx context.Context) bool {
	if browserPlatform() {
		return false
	}
	cfg := state.autoLog
	if toggle {
		cfg.Enabled = !cfg.Enabled
	}
	if !toggle || cfg.Enabled && cfg.Directory == "" {
		dir, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: state.messages.Tools.AutoLogFolder, InitialDirectory: cfg.Directory})
		if errors.Is(err, app.ErrCanceled) || err == nil && dir == "" {
			return false
		}
		if err != nil || !filepath.IsAbs(dir) {
			state.showActionFailure(state.messages.Tools.AutoLogFolder, err, state.messages.ActionFeedback.FilePickerFailed)
			return false
		}
		cfg.Directory = filepath.Clean(dir)
	}
	if callEnded(ctx) {
		return false
	}
	previous := state.autoLog
	state.autoLog = cfg
	if !state.saveResult() {
		state.autoLog = previous
		return false
	}
	state.autoLog = previous
	state.applyAutoLog(cfg)
	return true
}

// beginAutoLogFileSizeEdit opens the file-size field for typing.
func (state *State) beginAutoLogFileSizeEdit() {
	state.autoLogFileSizeEdit.begin(state.autoLog.fileSizeMB(), 4)
}

// commitAutoLogFileSizeEdit stores the typed size and applies it live.
func (state *State) commitAutoLogFileSizeEdit() {
	if value, ok := state.autoLogFileSizeEdit.commit(); ok {
		state.setAutoLogFileSizeMB(value)
	}
}

// stepAutoLogFileSize moves the size by delta MiB, settling a typed number first.
func (state *State) stepAutoLogFileSize(delta int) {
	state.commitAutoLogFileSizeEdit()
	state.setAutoLogFileSizeMB(state.autoLog.fileSizeMB() + delta)
}

func (state *State) setAutoLogFileSizeMB(value int) bool {
	value = min(max(value, outputlog.MinSegmentMiB), outputlog.MaxSegmentMiB)
	if state.autoLog.FileSizeMB == value {
		return false
	}
	next := state.autoLog
	next.FileSizeMB = value
	state.applyAutoLog(next)
	state.save()
	return true
}

// beginAutoLogKeepEdit opens the retained-file-count field for typing.
func (state *State) beginAutoLogKeepEdit() {
	state.autoLogKeepEdit.begin(state.autoLog.keepFiles(), 4)
}

// commitAutoLogKeepEdit stores the typed count and applies it live.
func (state *State) commitAutoLogKeepEdit() {
	if value, ok := state.autoLogKeepEdit.commit(); ok {
		state.setAutoLogKeepFiles(value)
	}
}

// stepAutoLogKeepFiles moves the count by delta, settling a typed number first.
func (state *State) stepAutoLogKeepFiles(delta int) {
	state.commitAutoLogKeepEdit()
	state.setAutoLogKeepFiles(state.autoLog.keepFiles() + delta)
}

func (state *State) setAutoLogKeepFiles(value int) bool {
	value = min(max(value, outputlog.MinMaxFiles), outputlog.MaxMaxFiles)
	if state.autoLog.KeepFiles == value {
		return false
	}
	next := state.autoLog
	next.KeepFiles = value
	state.applyAutoLog(next)
	state.save()
	return true
}

func (state *State) paintAutoLog(page *settingsPage) {
	if browserPlatform() {
		return
	}
	m := state.messages.Tools
	cfg := &state.autoLog
	// The switch, the folder and the retention save one record, so each row names
	// its own part of it: turning logging on marks the switch, and a folder chosen
	// for it marks the folder, not the two rows beside it.
	page.editing("auto_output_log.enabled")
	page.toggleRow(m.AutoLogRow, m.AutoLogNotice, cfg.Enabled, hitAutoLog)
	actions := []components.ButtonAction{{ID: hitAutoLogFolder, Label: m.FilesDownloadChoose, Variant: components.ButtonDefault}}
	if cfg.Directory != "" {
		actions = append(actions, components.ButtonAction{ID: hitAutoLogReveal, Label: m.AutoLogReveal, Variant: components.ButtonGhost})
	}
	page.editing("auto_output_log.directory")
	page.actionRow(m.AutoLogFolder, elideMiddleRunes(cfg.Directory, 64), false, actions...)
	days := cfg.retention()
	page.editing("auto_output_log.days")
	settingsSelectRow(page, m.AutoLogRetention, "", &days, []int{7, 30, 90, -1}, func(n int) string {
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
	// The segment size and the number of files kept are parts of the same record,
	// so each stepper marks the row it edits rather than the log's rows.
	page.editing("auto_output_log.file_size_mb")
	state.paintAutoLogStepper(page, m.AutoLogSegment, "", hitAutoLogSegmentMinus, hitAutoLogSegmentValue, hitAutoLogSegmentPlus,
		&state.autoLogFileSizeEdit, cfg.fileSizeMB(), outputlog.MinSegmentMiB, outputlog.MaxSegmentMiB)
	page.editing("auto_output_log.keep_files")
	state.paintAutoLogStepper(page, m.AutoLogKeep, m.AutoLogKeepDescription, hitAutoLogKeepMinus, hitAutoLogKeepValue, hitAutoLogKeepPlus,
		&state.autoLogKeepEdit, cfg.keepFiles(), outputlog.MinMaxFiles, outputlog.MaxMaxFiles)
}

func (state *State) paintAutoLogStepper(page *settingsPage, label, description string, minus, value, plus gfx.ID, edit *numberStepperEdit, current, minValue, maxValue int) {
	page.lineWith(label, description, autoLogStepperWidth, func() {
		ui.Row().Gap(6).Shrink(0).Items(ui.Center).Children(func() {
			page.button(minus, "−", aiButtonOutline, current <= minValue)
			edit.declare(value, label, autoLogValueWidth, current, 4)
			page.button(plus, "+", aiButtonOutline, current >= maxValue)
		})
	})
}
