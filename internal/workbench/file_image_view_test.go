//go:build darwin || windows || linux

package workbench

import (
	"math"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/filecontent"
	"motty/internal/sftpclient"
)

func newImageTestDocument(t *testing.T, width, height int) *fileDocument {
	t.Helper()
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	t.Cleanup(state.Close)
	d := &fileDocument{
		owner:     state,
		cacheKey:  "image-test",
		name:      "picture.png",
		location:  "/tmp/picture.png",
		source:    state.messages.FileWindow.Local,
		previewMB: 10,
	}
	d.revision = sftpclient.NewRevision([]byte("image"), "")
	d.image = &filecontent.Image{Pix: make([]byte, width*height*4), Width: width, Height: height}
	d.setText(filecontent.Text{}, nil)
	return d
}

func openImageView(t *testing.T, d *fileDocument, width, height int) *headless.Session {
	t.Helper()
	config := d.config()
	config.Width, config.Height = width, height
	view, err := headless.Open(config, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func paintedDocumentImage(t *testing.T, view *headless.Session) gfx.Rect {
	t.Helper()
	snapshot := view.Snapshot()
	if len(snapshot.Images) != 1 {
		t.Fatalf("painted %d images, want 1", len(snapshot.Images))
	}
	return snapshot.Images[0].Bounds
}

func documentImageViewport(t *testing.T, view *headless.Session, label string) gfx.Rect {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == label && hit.Role == gfx.RoleGroup && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 {
			return hit.Bounds
		}
	}
	t.Fatalf("no image viewport labelled %q", label)
	return gfx.Rect{}
}

func closeDocumentPoint(got, want float32) bool {
	return math.Abs(float64(got-want)) < 0.01
}

// The wheel zooms the image around the pointer without losing the area being
// inspected, and a drag moves the zoomed image inside its viewport.
func TestImageDocumentWheelZoomAndDragPanInWindow(t *testing.T) {
	const width, height = 1000, 800
	d := newImageTestDocument(t, 100, 100)
	view := openImageView(t, d, width, height)
	viewport := documentImageViewport(t, view, d.name)
	before := paintedDocumentImage(t, view)
	if before.Width <= 0 || before.Height <= 0 || before.Width > viewport.Width || before.Height > viewport.Height {
		t.Fatalf("fitted image %+v does not fit viewport %+v", before, viewport)
	}

	anchor := gfx.Point{X: viewport.X + viewport.Width/2, Y: viewport.Y + viewport.Height/2}
	for range 4 {
		if err := view.Scroll(gfx.ScrollEvent{X: anchor.X, Y: anchor.Y, DeltaY: -120}); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	after := paintedDocumentImage(t, view)
	if after.Width <= before.Width*1.5 || after.Height <= before.Height*1.5 {
		t.Fatalf("wheel did not zoom in: %+v -> %+v", before, after)
	}

	center := gfx.Point{X: viewport.X + viewport.Width/2, Y: viewport.Y + viewport.Height/2}
	if err := view.Press(center.X, center.Y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(center.X+24, center.Y+16); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(center.X+24, center.Y+16); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	dragged := paintedDocumentImage(t, view)
	if !closeDocumentPoint(dragged.X-after.X, 24) || !closeDocumentPoint(dragged.Y-after.Y, 16) {
		t.Fatalf("drag moved the image from %+v to %+v, want +24,+16", after, dragged)
	}

	var fitHit gfx.Rect
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == d.owner.messages.FileWindow.Fit && hit.Bounds.Width > 0 {
			fitHit = hit.Bounds
		}
	}
	if fitHit.Width <= 0 {
		t.Fatal("missing Fit button")
	}
	if err := view.Click(fitHit.X+fitHit.Width/2, fitHit.Y+fitHit.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if fitted := paintedDocumentImage(t, view); !closeDocumentPoint(fitted.Width, before.Width) || !closeDocumentPoint(fitted.Height, before.Height) {
		t.Fatalf("Fit showed %+v, want the fitted size %+v", fitted, before)
	}
}
