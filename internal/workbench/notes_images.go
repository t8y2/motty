package workbench

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/markdown"
)

var hitNoteLoadImages = tree.ID(notesHits, "load-images")

type noteImage struct {
	url    string
	bitmap gfx.Bitmap
}

// A local destination keeps its Markdown spelling for inline layout. Open it
// relative to the linked folder, or the file's directory for a single link.
type noteImageRef struct {
	destination string
	root, name  string
}

func resolveNoteImage(dest string, link *noteLink) (noteImageRef, bool) {
	ref := noteImageRef{destination: dest}
	if strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "http://") {
		return ref, true
	}
	if link == nil || !filepath.IsAbs(link.Path) {
		return ref, false
	}
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" || strings.ContainsAny(u.Path, ":\x00") {
		return ref, false
	}
	path := strings.ReplaceAll(u.Path, `\`, "/")
	if strings.HasPrefix(path, "/") {
		return ref, false
	}
	dir := filepath.Dir(link.Path)
	ref.root = link.Tree
	if ref.root == "" {
		ref.root = dir
	}
	ref.name, err = filepath.Rel(ref.root, filepath.Join(dir, filepath.FromSlash(path)))
	return ref, err == nil && filepath.IsLocal(ref.name)
}

// Use the same destinations as the preview, including table cells and linked
// images. A ninth distinct image is enough to show the loading limit.
func (n *notesUI) noteImageRefs() []noteImageRef {
	source := n.body.String()
	if n.sourceLanguage() != "markdown" || !strings.Contains(source, "![") {
		return nil
	}
	if n.doc.Source() != source {
		n.doc.Parse(source)
	}
	var refs []noteImageRef
	seen := make(map[string]bool)
	collect := func(spans []markdown.Span) {
		for _, span := range spans {
			if len(refs) > 8 {
				return
			}
			if span.Image == "" || seen[span.Image] {
				continue
			}
			seen[span.Image] = true
			if ref, ok := resolveNoteImage(span.Image, n.draft.Link); ok {
				refs = append(refs, ref)
			}
		}
	}
	for i := range n.doc.Blocks {
		block := &n.doc.Blocks[i]
		collect(n.doc.Spans(block))
		for _, cell := range n.doc.Cells(block) {
			collect(n.doc.CellSpans(cell))
		}
	}
	return refs
}

func (n *notesUI) clearNoteImages() {
	n.imageToken++
	if n.imageCancel != nil {
		n.imageCancel()
		n.imageCancel = nil
	}
	n.images = nil
	if len(n.assets) != 0 {
		n.assetVersion++
		n.assets = nil
	}
	n.imageSource = ""
	n.imagePath = ""
}

func (s *State) loadNoteImages() {
	s.loadNoteImagesContent(&s.notes, false)
}
func (s *State) loadNoteImagesContent(n *notesUI, side bool) {
	workspaceID := s.deck.ActiveWorkspace()
	sidebar := s.noteSidebars[workspaceID]
	s.loadNoteImagesTarget(n, func(owner *State) *notesUI {
		if side {
			if sidebar == nil || owner.noteSidebars[workspaceID] != sidebar {
				return nil
			}
			owner.syncNoteSidebarContent(&sidebar.content)
			return &sidebar.content
		}
		return &owner.notes
	}, s.options.Invalidate)
}

func (s *State) loadNoteImagesTarget(n *notesUI, resolve func(*State) *notesUI, invalidate func()) {
	n.clearNoteImages()
	token := n.imageToken
	path := s.noteLinkPath(n.selected)
	source := n.body.String()
	refs := n.noteImageRefs()
	if len(refs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	n.imageCancel = cancel
	n.imageSource = source
	n.imagePath = path
	if len(refs) > 8 {
		n.error = s.noteText("Loading the first eight images.", "加载前八张图片。", "Загружаются первые восемь изображений.")
		refs = refs[:8]
	}
	go func() {
		defer cancel()
		for _, ref := range refs {
			bitmap, err := fetchNoteImage(ctx, ref)
			if ctx.Err() != nil {
				return
			}
			s.aiPostWithInvalidator(func(owner *State) {
				current := resolve(owner)
				if current == nil {
					return
				}
				if owner.closed || current.imageToken != token || current.imageSource != source || current.body.String() != source || owner.noteLinkPath(current.selected) != path {
					return
				}
				if err != nil {
					current.error = err.Error()
					return
				}
				if ref.root == "" {
					current.images = append(current.images, noteImage{ref.destination, bitmap})
					return
				}
				if current.assets == nil {
					current.assets = make(map[string]gfx.Bitmap)
				}
				current.assets[ref.destination] = bitmap
				current.assetVersion++
			}, invalidate)
		}
	}()
}

func fetchNoteImage(ctx context.Context, ref noteImageRef) (gfx.Bitmap, error) {
	if ref.root != "" {
		root, err := os.OpenRoot(ref.root)
		if err != nil {
			return gfx.Bitmap{}, err
		}
		defer root.Close()
		info, err := root.Stat(ref.name)
		if err != nil {
			return gfx.Bitmap{}, err
		}
		if !info.Mode().IsRegular() {
			return gfx.Bitmap{}, fmt.Errorf("image: %s is not a regular file", ref.name)
		}
		file, err := root.Open(ref.name)
		if err != nil {
			return gfx.Bitmap{}, err
		}
		defer file.Close()
		return decodeNoteImage(file, ref.destination)
	}
	url := ref.destination
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return gfx.Bitmap{}, fmt.Errorf("image: HTTP %d", resp.StatusCode)
	}
	return decodeNoteImage(resp.Body, url)
}

func decodeNoteImage(reader io.Reader, url string) (gfx.Bitmap, error) {
	data, err := io.ReadAll(io.LimitReader(reader, (8<<20)+1))
	if err != nil {
		return gfx.Bitmap{}, err
	}
	if len(data) > 8<<20 {
		return gfx.Bitmap{}, fmt.Errorf("image exceeds 8 MiB")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return gfx.Bitmap{}, err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 16<<20 {
		return gfx.Bitmap{}, fmt.Errorf("image dimensions exceed limit")
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return gfx.Bitmap{}, err
	}
	rgba := image.NewRGBA(image.Rect(0, 0, config.Width, config.Height))
	draw.Draw(rgba, rgba.Bounds(), im, im.Bounds().Min, draw.Src)
	hash := noteHash(url + string(data))
	id := binary.LittleEndian.Uint64([]byte(hash)[:8])
	return gfx.Bitmap{Pix: rgba.Pix, Width: config.Width, Height: config.Height, Stride: rgba.Stride, ID: id, Version: 1}, nil
}
func (s *State) paintNoteImagesContent(c *gfx.Canvas, b gfx.Rect, y float32, n *notesUI) float32 {
	if n.imageSource != n.body.String() {
		return y
	}
	for _, im := range n.images {
		height := min(float32(320), b.Width*float32(im.bitmap.Height)/float32(im.bitmap.Width))
		components.PaintImageView(c, s.Theme(), gfx.Rect{X: b.X, Y: y, Width: b.Width, Height: height}, components.ImageViewOptions{Bitmap: im.bitmap})
		y += height + 12
	}
	return y
}
