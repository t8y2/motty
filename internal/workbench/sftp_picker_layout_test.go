package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestSFTPHostPickerGroupChipsKeepLabelsWhole drives the inline host picker in
// the narrowest window: its group chips must wrap onto more lines rather than
// squeeze, so every label stays whole and the last group is still reachable.
func TestSFTPHostPickerGroupChipsKeepLabelsWhole(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	groups := []string{"113_43_production", "115_67_staging", "ft_backup_servers", "JS_114_1", "HXD_just_host", "生产环境", "测试环境"}
	for index, group := range groups {
		state.hosts = append(state.hosts, Host{
			ID: uint32(201 + index), CatalogID: group, Label: group,
			Protocol: protocolSSH, Address: "10.0.0.1", Port: 22, User: "root", Group: group,
		})
	}
	state.sftpPinnedTab = true
	state.chrome.geometry.valid = false
	size := gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	state.Click(hitPinnedSFTP)
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("sftp workspace not initialized")
	}
	w.openPaneHostPicker(1)

	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)

	wantLabels := append([]string{state.messages.SFTPWindow.AllGroups, state.messages.SFTPWindow.ConnectedGroup}, groups...)
	for index, label := range wantLabels {
		hit, ok := hitByID(&canvas, sftpPanePickerGroupHits[1].At(index))
		if !ok {
			t.Fatalf("group chip %q has no hit target", label)
		}
		if hit.Bounds.X < 0 || hit.Bounds.X+hit.Bounds.Width > size.Width+0.5 {
			t.Errorf("group chip %q at %+v leaves the window", label, hit.Bounds)
		}
		painted := false
		for _, text := range canvas.Texts() {
			if text.Value != label || text.Bounds.X < hit.Bounds.X-0.5 || text.Bounds.X >= hit.Bounds.X+hit.Bounds.Width {
				continue
			}
			if text.Bounds.Y < hit.Bounds.Y-0.5 || text.Bounds.Y >= hit.Bounds.Y+hit.Bounds.Height {
				continue
			}
			painted = true
			width := canvas.TextWidthWeight(text.Value, text.Style.Size, text.Style.Weight)
			if width > text.Bounds.Width+0.5 || width > hit.Bounds.Width+0.5 {
				t.Errorf("group chip %q is %.1f wide in a %.1f box and a %.1f hit, so its text is cut off", label, width, text.Bounds.Width, hit.Bounds.Width)
			}
		}
		if !painted {
			t.Fatalf("group chip %q is not painted inside its control", label)
		}
	}

	if _, ok := hitByID(&canvas, sftpPanePickerGroupHits[1].At(2+len(groups)-1)); !ok {
		t.Fatal("the last group chip has no hit target")
	}
	w.click(sftpPanePickerGroupHits[1].At(2 + len(groups) - 1))
	if got := w.panes[1].picker.groupFilter; got != groups[len(groups)-1] {
		t.Fatalf("clicking the last group chip filtered by %q, want %q", got, groups[len(groups)-1])
	}
}
