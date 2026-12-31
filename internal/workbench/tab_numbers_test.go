package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func TestTabHintFollowsTheVisibleNumberAfterReordering(t *testing.T) {
	state, world, _, _ := liveSession(t)
	state.Click(hitHosts)
	state.Click(hitHostList.At(2))
	connect(t, state, world)
	workspace := state.deck.Workspaces(nil)[0]
	session := state.tabSession(workspace)
	check := func(identity string) {
		t.Helper()
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		hit, ok := hitByID(&canvas, hitTabList.At(int(workspace.ID)))
		if detail := state.tabHoverDetail(session, ""); detail != "" {
			identity += "\n" + detail
		}
		if !ok || hit.Hint != identity {
			t.Fatalf("hint = %q, want %q", hit.Hint, identity)
		}
	}
	identity := sessionHandle(session.ID) + ":" + session.Title
	check(identity)
	state.setTabNumbers(true)
	check(fmt.Sprintf("1:%s\nSession ID %d", session.Title, session.ID))
	state.dropTab(tabDrag{workspace: workspace.ID, drop: tabDrop{kind: dropReorder, boundary: 2}})
	for _, orientation := range []tabOrientation{tabsHorizontal, tabsVertical} {
		state.setTabOrientation(orientation)
		check(fmt.Sprintf("2:%s\nSession ID %d", session.Title, session.ID))
	}
	state.setLanguage(i18n.Chinese)
	check(fmt.Sprintf("2:%s\n会话 ID %d", session.Title, session.ID))
	state.setTabNumbers(false)
	check(identity)
}
