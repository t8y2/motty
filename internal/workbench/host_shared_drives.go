package workbench

import (
	"math/bits"
	"os"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/desktop"
)

var hitSharedDrives = tree.Sub(hostProtocolUiHits, tree.Name("shared-drives"))

const drivesPerRow = 5

// Keep disconnected selections visible so they can be revoked. Never add
// a new drive just because it was plugged in after the editor opened.
func (editor *hostEditor) driveRowsHeight() float32 {
	n := bits.OnesCount32(uint32(editor.availableDrives | editor.sharedDrives))
	if n == 0 {
		return 0
	}
	return 12 + 20 + float32((n+drivesPerRow-1)/drivesPerRow)*(dialogCheckHeight+4)
}

func (state *State) declareSharedDrives() {
	editor := &state.editor
	drives := (editor.availableDrives | editor.sharedDrives).letters()
	if drives == "" {
		return
	}
	ui.Text(state.messages.Desktop.SharedDrives).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text).LineHeight(20).MarginTop(12)
	for start := 0; start < len(drives); start += drivesPerRow {
		ui.Row().FillWidth().Height(dialogCheckHeight + 4).Children(func() {
			for _, letter := range drives[start:min(start+drivesPerRow, len(drives))] {
				i := int(letter - 'A')
				ui.Column().Width(64).Children(func() {
					state.declareDialogCheck(hitSharedDrives.At(i), string(letter)+":", editor.sharedDrives&(1<<i) != 0, 4, 0)
				})
			}
		})
	}
}

func (editor *hostEditor) toggleSharedDrive(id gfx.ID) bool {
	i, ok := id.In(hitSharedDrives)
	if !ok || i < 0 || i >= driveLetterCount || (editor.availableDrives|editor.sharedDrives)&(1<<i) == 0 {
		return false
	}
	editor.sharedDrives ^= 1 << i
	return true
}

// Resolve the selection on the session opener, outside the window thread.
// A missing or empty drive must not prevent the other shares from working.
func sharedFoldersOf(host Host) []desktop.SharedFolder {
	if host.Protocol != protocolRDP {
		return nil
	}
	var drives []desktop.SharedFolder
	if host.SharedDrives != 0 {
		for _, letter := range (host.SharedDrives & localDriveLetters()).letters() {
			root := string(letter) + ":\\"
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				drives = append(drives, desktop.SharedFolder{Name: string(letter), Path: root})
			}
		}
	}
	if folder, ok := sharedFolderOf(host); ok {
		return appendSharedFolder(drives, folder)
	}
	return drives
}

func appendSharedFolder(drives []desktop.SharedFolder, folder desktop.SharedFolder) []desktop.SharedFolder {
	for _, drive := range drives {
		if strings.EqualFold(folder.Path, drive.Path) {
			return drives
		}
		if strings.EqualFold(folder.Name, drive.Name) {
			// Reserve the single letter for the drive in both RDPDR names.
			folder.Name += "-folder"
		}
	}
	return append(drives, folder)
}
