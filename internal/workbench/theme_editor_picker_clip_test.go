package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

// 左侧色块展开后，整个取色区域都应可见并可以点击。
func TestThemeEditorLeftColorPickersRemainVisible(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openThemeEditor(true, false)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1280, Height: 900, Tree: Tree(), Paint: state.Paint,
		OnPointer: state.Pointer, OnKey: state.Key,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	for _, index := range []int{0, 1, 2} {
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(state.themeColorLabel(index)); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		picker := &state.themeEditor.pickers[index]
		if !picker.Open() {
			t.Fatalf("picker %d did not open", index)
		}
		layout := picker.GetLayout()
		hit, ok := view.Hit(state.messages.ColorPickerSV)
		if !ok || hit.Bounds != layout.Saturation {
			t.Errorf("picker %d plane is clipped: hit=%v want=%v", index, hit.Bounds, layout.Saturation)
		}
		if err := view.Keys("Escape"); err != nil {
			t.Fatal(err)
		}
	}
}
