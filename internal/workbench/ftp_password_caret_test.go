package workbench

import (
	"errors"
	"image"
	"math"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// A one-pixel caret can be present in the scene but entirely outside the
// renderer's clip. Check the rendered insertion point across a blink.
func TestFTPEmptyPasswordCaretAtFractionalScale(t *testing.T) {
	const scale = 1.25
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolFTP)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1402, Height: 900, Tree: Tree(),
		Paint: func(c *gfx.Canvas, size gfx.Size) {
			// A 1752-device-pixel client area has a fractional logical width.
			// The headless window configuration takes only whole logical pixels.
			size.Width = 1752 / scale
			state.Paint(c, size)
		},
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll,
		TextInput: windowTextInput(state),
	}), nil, headless.Options{Scale: scale})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Wait(300 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, view.Driver(), hitDialogPassword)
	editor := view.Snapshot().Editor
	if editor == nil || !editor.Secure || !editor.HideNativeOverlays {
		t.Fatal("password field did not take focus with its own caret")
	}
	capture := func() *image.RGBA {
		t.Helper()
		img, err := view.Image()
		if errors.Is(err, headless.ErrNoRenderer) {
			t.Skip("no offscreen renderer on this platform")
		}
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	lit := capture()
	if err := view.Wait(components.CaretBlinkHalf + time.Millisecond); err != nil {
		t.Fatal(err)
	}
	dark := capture()
	clickPaintedHit(t, view.Driver(), hitDialogPassword)
	restarted := capture()
	x := int(math.Round(float64(gfx.SnapEdge(editor.Bounds.X, scale)) * scale))
	for y := int(editor.Bounds.Y * scale); y < int((editor.Bounds.Y+editor.Bounds.Height)*scale); y++ {
		if p := lit.RGBAAt(x, y); p != dark.RGBAAt(x, y) && p == restarted.RGBAAt(x, y) {
			return
		}
	}
	t.Fatal("empty FTP password caret did not blink and restart at the text origin")
}
