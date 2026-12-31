package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
)

type sftpColumnKey uint8

const (
	sftpColumnName sftpColumnKey = iota
	sftpColumnSize
	sftpColumnModified
	sftpColumnOwner
	sftpColumnGroup
	sftpColumnPermissions
	sftpColumnCount
)

type sftpColumnEntry struct {
	Key     sftpColumnKey
	Enabled bool
}

// sftpColumnPreferences keeps the file list's visual column order and
// visibility together. The name column is always first and visible.
type sftpColumnPreferences struct {
	entries    [sftpColumnCount]sftpColumnEntry
	customized bool
}

func defaultSFTPColumnPreferences() sftpColumnPreferences {
	return sftpColumnPreferences{entries: [...]sftpColumnEntry{
		{Key: sftpColumnName, Enabled: true},
		{Key: sftpColumnPermissions},
		{Key: sftpColumnOwner},
		{Key: sftpColumnGroup},
		{Key: sftpColumnSize, Enabled: true},
		{Key: sftpColumnModified, Enabled: true},
	}}
}

func (prefs *sftpColumnPreferences) reset() {
	*prefs = defaultSFTPColumnPreferences()
}

func (prefs sftpColumnPreferences) enabled(key sftpColumnKey) bool {
	if key == sftpColumnName {
		return true
	}
	for _, entry := range prefs.entries {
		if entry.Key == key {
			return entry.Enabled
		}
	}
	return false
}

func (prefs *sftpColumnPreferences) setEnabled(key sftpColumnKey, enabled bool) bool {
	if key == sftpColumnName {
		return false
	}
	for index := range prefs.entries {
		if prefs.entries[index].Key != key {
			continue
		}
		if prefs.entries[index].Enabled == enabled {
			return false
		}
		prefs.entries[index].Enabled = enabled
		prefs.customized = true
		return true
	}
	return false
}

// moveOptional applies a move from the dialog's complete row order. The name
// row is disabled in the UI; clamping a drop above it keeps an optional column
// at the first position available to it.
func (prefs *sftpColumnPreferences) moveOptional(from, to int) bool {
	if to == 0 {
		to = 1
	}
	if from < 1 || from >= int(sftpColumnCount) || to < 1 || to >= int(sftpColumnCount) || from == to {
		return false
	}
	entry := prefs.entries[from]
	if from < to {
		copy(prefs.entries[from:to], prefs.entries[from+1:to+1])
	} else {
		copy(prefs.entries[to+1:from+1], prefs.entries[to:from])
	}
	prefs.entries[to] = entry
	prefs.customized = true
	return true
}

// moveVisibleOptional moves sourceKey before the insertBeforeVisible-th visible
// column (1..visibleCount, where 0 is the fixed name column), preserving the
// relative placement of hidden columns.
func (prefs *sftpColumnPreferences) moveVisibleOptional(sourceKey sftpColumnKey, insertBeforeVisible int) bool {
	if sourceKey == sftpColumnName {
		return false
	}
	keys, count := prefs.visibleKeys()
	if count < 3 {
		return false
	}
	fromVis := -1
	for i := 1; i < count; i++ {
		if keys[i] == sourceKey {
			fromVis = i
			break
		}
	}
	if fromVis < 1 {
		return false
	}
	if insertBeforeVisible < 1 {
		insertBeforeVisible = 1
	}
	if insertBeforeVisible > count {
		insertBeforeVisible = count
	}
	if insertBeforeVisible == fromVis || insertBeforeVisible == fromVis+1 {
		return false
	}
	entryIndex := func(key sftpColumnKey) int {
		for i := range prefs.entries {
			if prefs.entries[i].Key == key {
				return i
			}
		}
		return -1
	}
	fromIdx := entryIndex(sourceKey)
	if fromIdx < 1 {
		return false
	}
	var toIdx int
	if insertBeforeVisible == count {
		toIdx = entryIndex(keys[count-1])
	} else {
		beforeIdx := entryIndex(keys[insertBeforeVisible])
		if fromIdx < beforeIdx {
			toIdx = beforeIdx - 1
		} else {
			toIdx = beforeIdx
		}
	}
	return prefs.moveOptional(fromIdx, toIdx)
}

// withDetails supplies the remote file list's automatic detail columns.
func (prefs sftpColumnPreferences) withDetails() sftpColumnPreferences {
	if prefs.customized || prefs.detailsEnabled() {
		return prefs
	}
	for i := range prefs.entries {
		if prefs.entries[i].Key >= sftpColumnOwner {
			prefs.entries[i].Enabled = true
		}
	}
	return prefs
}

// detailsEnabled reports whether any ownership or permission column is shown.
func (prefs sftpColumnPreferences) detailsEnabled() bool {
	for _, entry := range prefs.entries {
		if entry.Key >= sftpColumnOwner && entry.Enabled {
			return true
		}
	}
	return false
}

// resizeAvailable reports whether the visible optional columns can be resized.
// Size or date alone uses the file lists' compact layout; ownership and
// permissions can be resized even when they are the only optional column.
func (prefs sftpColumnPreferences) resizeAvailable() bool {
	if prefs.detailsEnabled() {
		return true
	}
	return prefs.visibleOptional() >= 2
}

func (prefs sftpColumnPreferences) visibleOptional() int {
	count := 0
	for _, entry := range prefs.entries {
		if entry.Key != sftpColumnName && entry.Enabled {
			count++
		}
	}
	return count
}

// Older readers ignore this token. Keeping it in the same setting as the
// columns makes the layout and the user's choice travel together during sync.
const sftpColumnCustomizedPrefix = "custom,"

// String is the persisted form: custom,name:1,size:0,modified:1.
func (prefs sftpColumnPreferences) String() string {
	var values [sftpColumnCount]string
	for index, entry := range prefs.entries {
		enabled := "0"
		if entry.Enabled {
			enabled = "1"
		}
		values[index] = sftpColumnKeyName(entry.Key) + ":" + enabled
	}
	value := strings.Join(values[:], ",")
	if prefs.customized {
		return sftpColumnCustomizedPrefix + value
	}
	return value
}

// settingsValue is the form exposed through AI settings. A customized layout
// that differs from the default keeps that fact when restored, so its marker
// is redundant there; a customized default layout needs the marker to keep an
// explicit choice distinct from automatic detail columns.
func (prefs sftpColumnPreferences) settingsValue() string {
	value := prefs.String()
	if prefs.customized && prefs.entries != defaultSFTPColumnPreferences().entries {
		return strings.TrimPrefix(value, sftpColumnCustomizedPrefix)
	}
	return value
}

var sftpColumnNames = [sftpColumnCount]string{"name", "size", "modified", "owner", "group", "permissions"}

func sftpColumnKeyName(key sftpColumnKey) string {
	return sftpColumnNames[key]
}

func sftpColumnKeyFromName(value string) (sftpColumnKey, bool) {
	for key, name := range sftpColumnNames {
		if name == value {
			return sftpColumnKey(key), true
		}
	}
	return 0, false
}

const legacyDefaultSFTPColumns = "name:1,size:1,modified:1,owner:0,group:0,permissions:0"

// restoreSFTPColumnPreferences upgrades the previous comma-separated form.
// Tokens without an explicit state were visible. Unknown, duplicate and missing
// optional columns are normalized without ever changing the name column.
func restoreSFTPColumnPreferences(value string) sftpColumnPreferences {
	if value == "" || strings.TrimSpace(value) == legacyDefaultSFTPColumns {
		return defaultSFTPColumnPreferences()
	}
	value, customized := strings.CutPrefix(value, sftpColumnCustomizedPrefix)
	result := sftpColumnPreferences{customized: customized}
	seen := [sftpColumnCount]bool{}
	recognized := 0
	result.entries[0] = sftpColumnEntry{Key: sftpColumnName, Enabled: true}
	count := 1
	for _, token := range strings.Split(value, ",") {
		name, state, hasState := strings.Cut(strings.TrimSpace(token), ":")
		key, ok := sftpColumnKeyFromName(name)
		if ok {
			recognized++
		}
		if !ok || seen[key] {
			continue
		}
		if key == sftpColumnName {
			seen[key] = true
			continue
		}
		enabled := true
		if hasState {
			parsed, err := strconv.ParseBool(strings.TrimSpace(state))
			if err != nil {
				continue
			}
			enabled = parsed
		}
		seen[key] = true
		result.entries[count] = sftpColumnEntry{Key: key, Enabled: enabled}
		count++
	}
	// A value with no recognizable token at all is damaged rather than an empty
	// choice; restoring the default columns reads better than hiding every
	// optional column.
	if recognized == 0 {
		return defaultSFTPColumnPreferences()
	}
	defaults := defaultSFTPColumnPreferences()
	for _, entry := range defaults.entries[1:] {
		if seen[entry.Key] {
			continue
		}
		result.entries[count] = sftpColumnEntry{Key: entry.Key}
		count++
	}
	// Legacy saves include the default layout in the old order. Earlier
	// versions saved name, size and modified as the default layout; treat that
	// layout as automatic defaults so remote panels fill the detail columns
	// and pick up the current default order.
	if !customized && !result.detailsEnabled() {
		legacyKeys := [...]sftpColumnKey{sftpColumnName, sftpColumnSize, sftpColumnModified}
		visible := 0
		for _, entry := range result.entries {
			if !entry.Enabled {
				continue
			}
			if visible >= len(legacyKeys) || entry.Key != legacyKeys[visible] {
				visible = -1
				break
			}
			visible++
		}
		if visible == len(legacyKeys) {
			return defaults
		}
	}
	// Only a layout that differs from the default visibility and order is
	// evidence that the user customized the columns.
	result.customized = customized || result.entries != defaults.entries
	return result
}

// sftpFilesSettingsCache keeps descriptions and button actions stable across
// settings repaints. The settings page has a zero-allocation contract once its
// slices and text caches are warm.
type sftpFilesSettingsCache struct {
	columnsFormat       string
	columnsVisible      int
	columnsTotal        int
	columnsSummary      string
	downloadDirectory   string
	downloadCurrentFmt  string
	downloadAskDesc     string
	downloadChooseLabel string
	downloadAskLabel    string
	downloadDescription string
	downloadActions     [2]components.ButtonAction
	downloadActionCount int
}

func (state *State) sftpFilesColumnsSummary() string {
	prefs, cache, m := state.sftpColumns.withDetails(), &state.sftpFilesSettings, state.messages.Tools
	visible, total := prefs.visibleOptional(), int(sftpColumnCount)-1
	if cache.columnsFormat != m.FilesColumnsEnabledFmt || cache.columnsVisible != visible || cache.columnsTotal != total {
		cache.columnsFormat = m.FilesColumnsEnabledFmt
		cache.columnsVisible, cache.columnsTotal = visible, total
		cache.columnsSummary = fmt.Sprintf(m.FilesColumnsEnabledFmt, visible, total)
	}
	return cache.columnsSummary
}

func (state *State) sftpFilesDownloadSetting() (string, []components.ButtonAction) {
	cache, m := &state.sftpFilesSettings, state.messages.Tools
	directory := state.sftpDownloadDirectory
	if cache.downloadDirectory != directory ||
		cache.downloadCurrentFmt != m.FilesDownloadCurrentFmt ||
		cache.downloadAskDesc != m.FilesDownloadAskDescription ||
		cache.downloadChooseLabel != m.FilesDownloadChoose ||
		cache.downloadAskLabel != m.FilesDownloadAsk {
		cache.downloadDirectory = directory
		cache.downloadCurrentFmt = m.FilesDownloadCurrentFmt
		cache.downloadAskDesc = m.FilesDownloadAskDescription
		cache.downloadChooseLabel = m.FilesDownloadChoose
		cache.downloadAskLabel = m.FilesDownloadAsk
		cache.downloadDescription = m.FilesDownloadAskDescription
		cache.downloadActions[0] = components.ButtonAction{
			ID: hitSettingsDownloadDirectory, Label: m.FilesDownloadChoose, Variant: components.ButtonDefault,
		}
		cache.downloadActionCount = 1
		if directory != "" {
			cache.downloadDescription = fmt.Sprintf(m.FilesDownloadCurrentFmt, directory)
			cache.downloadActions[1] = components.ButtonAction{
				ID: hitSettingsDownloadAsk, Label: m.FilesDownloadAsk, Variant: components.ButtonGhost,
			}
			cache.downloadActionCount = 2
		}
	}
	return cache.downloadDescription, cache.downloadActions[:cache.downloadActionCount]
}
