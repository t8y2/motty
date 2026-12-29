package x11

import "testing"

type discardPresenter struct {
	updates int
	bytes   int
}

func (p *discardPresenter) Resize(width, height int) {}

func (p *discardPresenter) Update(x, y, width, height int, pix []byte, stride int) {
	p.updates++
	p.bytes += width * height * 4
}

// BenchmarkPresentWindow measures a full-frame commit, staging copy, color
// conversion and presenter update loop, reusing one PresentBuffer.
func BenchmarkPresentWindow(b *testing.B) {
	const w, h = 640, 480
	server := NewServer(Options{})
	defer server.Close()
	surf := newSurface(w, h, 0)
	for i := range surf.pix {
		surf.pix[i] = 0xff336699
	}
	top := &window{
		id: 0x4000001, parent: server.root, width: w, height: h,
		depth: defaultDepth, class: 1, visual: rootVisualID, colormap: defaultColormapID,
		mapped: true, surf: surf,
		eventMasks: make(map[*client]uint32), props: make(map[uint32]property),
	}
	server.mu.Lock()
	server.windows[top.id] = top
	server.root.children = append(server.root.children, top)
	server.ensureTopSurfaceLocked(top)
	server.commitTopLocked(top)
	server.mu.Unlock()

	dst := &discardPresenter{}
	var buf *PresentBuffer
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		server.mu.Lock()
		server.markPendingDirtyLocked(top, rect{0, 0, w, h})
		server.commitTopLocked(top)
		server.mu.Unlock()
		buf, _ = server.PresentWindow(top.id, dst, buf)
	}
	b.StopTimer()
	if dst.updates == 0 || dst.bytes == 0 {
		b.Fatal("presenter received no pixels")
	}
}

func BenchmarkFillSolidRect(b *testing.B) {
	const w, h = 640, 480
	surf := newSurface(w, h, 0)
	r := rect{8, 8, w - 16, h - 16}
	b.ReportAllocs()
	b.SetBytes(int64(r.W * r.H * 4))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fillSolidRect(surf, r, 0xff336699, pictOpOver)
	}
}
