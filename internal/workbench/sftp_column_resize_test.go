package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPColumnResizeNameWhenHorizontalScrollActive(t *testing.T) {
	t.Run("overflowing wide pane widens and narrows name without crushing size", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
		area := gfx.Rect{X: 10, Width: 400}
		gap := sftpColumnNameGap
		before := state.sftpColumnMetrics(area.Width, gap)
		if before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, gap) <= area.Width {
			t.Fatalf("precondition failed: before=%+v total=%v area=%v", before, state.sftpColumnTotalWidth(before, gap), area.Width)
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+240, area, gap) {
			t.Fatal("widening name while overflowing was refused")
		}
		widened := state.sftpColumnMetrics(area.Width, gap)
		if widened[sftpColumnName] != 240 {
			t.Fatalf("name after widening = %v, want 240", widened[sftpColumnName])
		}
		if widened[sftpColumnSize] != before[sftpColumnSize] {
			t.Fatalf("size changed while widening name in overflow: got %v, want %v", widened[sftpColumnSize], before[sftpColumnSize])
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+160, area, gap) {
			t.Fatal("narrowing name while overflowing was refused")
		}
		narrowed := state.sftpColumnMetrics(area.Width, gap)
		if narrowed[sftpColumnName] != 160 || narrowed[sftpColumnSize] != before[sftpColumnSize] {
			t.Fatalf("after narrowing = %+v, want name=160 size=%v", narrowed, before[sftpColumnSize])
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+40, area, gap) {
			t.Fatal("clamping name to minimum was refused")
		}
		clamped := state.sftpColumnMetrics(area.Width, gap)
		if clamped[sftpColumnName] != sftpColumnMinName || clamped[sftpColumnSize] != before[sftpColumnSize] {
			t.Fatalf("after clamping = %+v, want name=%v size=%v", clamped, sftpColumnMinName, before[sftpColumnSize])
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+200, area, gap) {
			t.Fatal("re-widening name after clamping was refused")
		}
		rewidened := state.sftpColumnMetrics(area.Width, gap)
		if rewidened[sftpColumnName] != 200 {
			t.Fatalf("name after re-widening = %v, want 200", rewidened[sftpColumnName])
		}
	})

	t.Run("narrow pane at minimum size still widens name", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		area := gfx.Rect{X: 10, Width: 240}
		before := state.sftpColumnMetrics(area.Width, 0)
		if before[sftpColumnSize] != sftpColumnMinSize || before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, 0) <= area.Width {
			t.Fatalf("precondition failed: before=%+v total=%v", before, state.sftpColumnTotalWidth(before, 0))
		}

		if !state.resizeSFTPColumns(0, area.X+210, area, 0) {
			t.Fatal("widening name in narrow pane was refused")
		}
		after := state.sftpColumnMetrics(area.Width, 0)
		if after[sftpColumnName] != 210 || after[sftpColumnSize] != sftpColumnMinSize {
			t.Fatalf("after narrow widen = %+v, want name=210 size=%v", after, sftpColumnMinSize)
		}

		// Widening the viewport lets Name fill the extra space; narrowing it
		// slightly keeps the chosen Name floor; dragging back below the natural
		// fitting width exits overflow cleanly into the neighbor.
		if wide := state.sftpColumnMetrics(500, 0); wide[sftpColumnName] <= 210 {
			t.Fatalf("widened viewport did not grow name: %+v", wide)
		}
		medium := gfx.Rect{X: 10, Width: 320}
		if stillOverflow := state.sftpColumnMetrics(medium.Width, 0); stillOverflow[sftpColumnName] != 210 {
			t.Fatalf("medium viewport lost chosen name width: %+v", stillOverflow)
		}
		if !state.resizeSFTPColumns(0, medium.X+150, medium, 0) {
			t.Fatal("dragging back below natural fit was refused")
		}
		exited := state.sftpColumnMetrics(medium.Width, 0)
		if exited[sftpColumnName] != 150 || state.sftpColumnTotalWidth(exited, 0) != medium.Width {
			t.Fatalf("exiting overflow = %+v (total=%v), want name=150 total=%v", exited, state.sftpColumnTotalWidth(exited, 0), medium.Width)
		}
	})

	t.Run("reordered column next to name stays intact when overflowing", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.sftpColumns = restoreSFTPColumnPreferences("name,permissions,owner,modified")
		area := gfx.Rect{X: 10, Width: 260}
		before := state.sftpColumnMetrics(area.Width, 0)
		if before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, 0) <= area.Width {
			t.Fatalf("precondition failed: before=%+v", before)
		}
		if !state.resizeSFTPColumns(0, area.X+220, area, 0) {
			t.Fatal("widening name next to permissions was refused")
		}
		after := state.sftpColumnMetrics(area.Width, 0)
		if after[sftpColumnName] != 220 || after[sftpColumnPermissions] != before[sftpColumnPermissions] {
			t.Fatalf("after reordered widen = %+v, want name=220 permissions=%v", after, before[sftpColumnPermissions])
		}
	})

	t.Run("hiding columns after widening name resets floor to natural width", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
		area := gfx.Rect{X: 0, Width: 300}
		before := state.sftpColumnMetrics(area.Width, 0)
		if before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, 0) <= area.Width {
			t.Fatalf("precondition failed: before=%+v", before)
		}
		if !state.resizeSFTPColumns(0, area.X+500, area, 0) {
			t.Fatal("widening name to 500 was refused")
		}
		if widened := state.sftpColumnMetrics(area.Width, 0); widened[sftpColumnName] != 500 {
			t.Fatalf("name after widening = %v, want 500", widened[sftpColumnName])
		}

		// Hide optional columns via settings toggles until only name,size remain.
		for _, key := range []sftpColumnKey{sftpColumnModified, sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
			state.clickSFTPColumnSettings(hitSFTPColumnSettingsToggles.At(int(key)))
		}
		withSize := state.sftpColumnMetrics(area.Width, 0)
		wantName := area.Width - withSize[sftpColumnSize]
		if withSize[sftpColumnName] != wantName || state.sftpColumnTotalWidth(withSize, 0) != area.Width {
			t.Fatalf("after hiding to name,size = %+v (total=%v), want name=%v total=%v",
				withSize, state.sftpColumnTotalWidth(withSize, 0), wantName, area.Width)
		}

		// Hide Size too, leaving only Name.
		state.clickSFTPColumnSettings(hitSFTPColumnSettingsToggles.At(int(sftpColumnSize)))
		onlyName := state.sftpColumnMetrics(area.Width, 0)
		if onlyName[sftpColumnName] != area.Width || state.sftpColumnTotalWidth(onlyName, 0) != area.Width {
			t.Fatalf("after hiding to name only = %+v (total=%v), want name=%v total=%v",
				onlyName, state.sftpColumnTotalWidth(onlyName, 0), area.Width, area.Width)
		}
	})
}
