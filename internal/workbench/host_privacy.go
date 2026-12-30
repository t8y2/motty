package workbench

import (
	"math"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hostPrivacyHits = tree.Feature("host-privacy")

var (
	hitHostPrivacy = tree.ID(hostPrivacyHits, "toggle-menu")
)

type hostPrivacyState struct {
	enabled     bool
	maskName    bool
	maskAddress bool
	maskUser    bool
	maskNotes   bool
	menu        bool
	button      gfx.Rect
	blur        hostPrivacyBlurCache
}

type hostPrivacyBlurKey struct {
	value          string
	size           float32
	weight         float32
	italic         bool
	color          gfx.Color
	scale          float32
	width          int
	height         int
	fontGeneration uint32
}

type hostPrivacyBlurCache struct {
	bitmaps map[hostPrivacyBlurKey]gfx.Bitmap
	nextID  uint64
}

func (privacy hostPrivacyState) nameHidden() bool {
	return privacy.enabled && privacy.maskName
}

func (privacy hostPrivacyState) addressHidden() bool {
	return privacy.enabled && privacy.maskAddress
}

func (privacy hostPrivacyState) userHidden() bool {
	return privacy.enabled && privacy.maskUser
}

func (privacy hostPrivacyState) notesHidden() bool {
	return privacy.enabled && privacy.maskNotes
}

// maskAutoHostPath replaces the auto-generated host directory segment (from
// sftpDownloadByHostDate) when host privacy hides host names or addresses.
func (state *State) maskAutoHostPath(location, autoHostDir string) string {
	if state == nil || autoHostDir == "" || !state.hostPrivacy.enabled || (!state.hostPrivacy.maskName && !state.hostPrivacy.maskAddress) {
		return location
	}
	hidden := state.messages.Tools.HostPrivacyHiddenHost
	if hidden == "" {
		hidden = "Hidden host"
	}
	sep := string(filepath.Separator)
	masked := strings.ReplaceAll(location, sep+autoHostDir+sep, sep+hidden+sep)
	if strings.HasSuffix(masked, sep+autoHostDir) {
		masked = strings.TrimSuffix(masked, sep+autoHostDir) + sep + hidden
	}
	if sep != "/" {
		masked = strings.ReplaceAll(masked, "/"+autoHostDir+"/", "/"+hidden+"/")
		if strings.HasSuffix(masked, "/"+autoHostDir) {
			masked = strings.TrimSuffix(masked, "/"+autoHostDir) + "/" + hidden
		}
	}
	return masked
}

func (state *State) hostPrivacySemanticLabel(host Host) string {
	if state.hostPrivacy.nameHidden() {
		return state.messages.Tools.HostPrivacyHiddenHost
	}
	return host.Label
}

// declareHostPrivacyMenu declares the privacy menu under its trigger: the
// switch and the fields it masks, each a checkbox row.
func (state *State) declareHostPrivacyMenu(anchor ui.Box) {
	privacy := &state.hostPrivacy
	if !privacy.menu {
		return
	}
	m := state.messages.Tools
	ui.PopupLayer(dialogLayer)
	ui.Menu(anchor, &privacy.menu, func(menu *ui.MenuItems) {
		menu.WidthRange(220, 220)
		toggle := func(item ui.MenuItem, flag *bool) {
			if item.Checked(*flag).Clicked() {
				ui.After(func() {
					*flag = !*flag
					state.rebuildTransferCenter()
					state.invalidateDetachedSFTPWorkspace()
					state.save()
				})
			}
		}
		toggle(menu.Item(m.HostPrivacy).Icon(lucideIcons[iconEyeOff]), &privacy.enabled)
		menu.Separator()
		menu.Label(m.HostPrivacyFields)
		toggle(menu.Item(m.HostPrivacyName), &privacy.maskName)
		toggle(menu.Item(m.HostPrivacyAddress), &privacy.maskAddress)
		toggle(menu.Item(m.HostPrivacyUser), &privacy.maskUser)
		toggle(menu.Item(m.HostPrivacyNotes), &privacy.maskNotes)
	})
}

func (state *State) clickHostPrivacy(id gfx.ID) bool {
	if id != hitHostPrivacy {
		return false
	}
	state.hostPrivacy.menu = !state.hostPrivacy.menu
	if !state.hostPrivacy.menu {
		return true
	}
	state.hostOrderMenu = false
	state.hostFieldsMenu = false
	state.importMenu = false
	state.hostFilterMenu = false
	state.hostGroupMenu = false
	return true
}

const (
	// Keep slightly more than three sigma of transparent space around the
	// rasterized line so the Gaussian tail reaches zero before the bitmap edge.
	hostPrivacyBlurPadding = float32(10)
	hostPrivacyBlurSigma   = float32(2.9)
	// A mask that gives way to visible text keeps at least this much room, so
	// it still reads as a hidden field rather than vanishing.
	hostPrivacyMinMaskWidth = 3 * hostPrivacyBlurPadding
	// Privacy masks are deliberately low-frequency. Rasterizing them at logical
	// 1x avoids paying Retina pixel cost for detail the Gaussian immediately
	// removes; DrawBitmap scales the cached result to the same logical bounds.
	hostPrivacyRasterScale  = float32(1)
	hostPrivacyBitmapIDBase = uint64(0x6870726976000000)
	hostPrivacyBlurCacheMax = 512
)

func (state *State) paintHostPrivacyMask(canvas *gfx.Canvas, bounds gfx.Rect, value string, style gfx.TextStyle) {
	bitmap, width, height := state.hostPrivacyBlurBitmap(canvas, value, style, bounds)
	if len(bitmap.Pix) == 0 || width <= 0 || height <= 0 {
		return
	}
	// The source text starts exactly at bounds.X/Y inside the padded bitmap.
	// Let the low-alpha Gaussian tail extend naturally instead of clipping it to
	// the text line, which otherwise leaves a visible rectangular cutoff.
	canvas.DrawBitmap(bitmap, gfx.Rect{
		X:      bounds.X - hostPrivacyBlurPadding,
		Y:      bounds.Y - hostPrivacyBlurPadding,
		Width:  width,
		Height: height,
	})
}

func (state *State) hostPrivacyBlurBitmap(canvas *gfx.Canvas, value string, style gfx.TextStyle, bounds gfx.Rect) (gfx.Bitmap, float32, float32) {
	if value == "" || bounds.Width <= 0 || bounds.Height <= 0 {
		return gfx.Bitmap{}, 0, 0
	}
	scale := hostPrivacyRasterScale
	textWidth := min(canvas.TextWidthStyle(value, style)+1, max(bounds.Width-hostPrivacyBlurPadding, 1))
	pixelWidth := max(int(math.Ceil(float64(textWidth*scale))), 1)
	pixelHeight := max(int(math.Ceil(float64(bounds.Height*scale))), 1)
	key := hostPrivacyBlurKey{
		value: value, size: style.Size, weight: style.Weight, italic: style.Italic,
		color: style.Color, scale: scale, width: pixelWidth, height: pixelHeight,
		fontGeneration: canvas.FontGeneration(),
	}

	cache := &state.hostPrivacy.blur
	if cache.bitmaps == nil {
		cache.bitmaps = make(map[hostPrivacyBlurKey]gfx.Bitmap)
	}
	if bitmap, ok := cache.bitmaps[key]; ok {
		return bitmap, float32(bitmap.Width) / scale, float32(bitmap.Height) / scale
	}

	source, err := canvas.RasterizeText(value, style, scale, pixelWidth, pixelHeight)
	if err != nil || len(source.Pix) == 0 {
		return gfx.Bitmap{}, 0, 0
	}

	pad := max(int(math.Ceil(float64(hostPrivacyBlurPadding*scale))), 1)
	paddedWidth := source.Width + 2*pad
	paddedHeight := source.Height + 2*pad
	padded := gfx.Bitmap{
		Pix:   make([]byte, paddedWidth*paddedHeight*4),
		Width: paddedWidth, Height: paddedHeight, Stride: paddedWidth * 4,
	}
	for y := 0; y < source.Height; y++ {
		src := source.Pix[y*source.Stride : y*source.Stride+source.Width*4]
		dst := padded.Pix[(y+pad)*padded.Stride+pad*4:]
		copy(dst, src)
	}

	blurred := gfx.GaussianBlurBitmap(padded, hostPrivacyBlurSigma*scale)
	cache.nextID++
	if cache.nextID == 0 {
		cache.nextID = 1
	}
	blurred.ID = hostPrivacyBitmapIDBase + cache.nextID
	blurred.Version = 1
	if len(cache.bitmaps) >= hostPrivacyBlurCacheMax {
		clear(cache.bitmaps)
	}
	cache.bitmaps[key] = blurred
	return blurred, float32(blurred.Width) / scale, float32(blurred.Height) / scale
}

func hostPrivacyMaskedWidth(canvas *gfx.Canvas, value string, style gfx.TextStyle, available float32) float32 {
	if available <= 0 || value == "" {
		return 0
	}
	// The left blur tail may extend outside this logical slot; reserve the
	// right tail so following visible content does not collide with it.
	return min(canvas.TextWidthStyle(value, style)+1+hostPrivacyBlurPadding, available)
}

// hostPrivacyMaskThenVisibleWidths splits available between a mask and the
// visible text painted after it. The mask stands for text nobody reads, so it
// narrows first, down to hostPrivacyMinMaskWidth, before the text the user
// chose to show is elided.
func hostPrivacyMaskThenVisibleWidths(canvas *gfx.Canvas, hidden, visible string, style gfx.TextStyle, available float32) (float32, float32) {
	maskWidth := hostPrivacyMaskedWidth(canvas, hidden, style, available)
	if overflow := maskWidth + canvas.TextWidthStyle(visible, style) + 1 - available; overflow > 0 {
		maskWidth = max(maskWidth-overflow, min(maskWidth, hostPrivacyMinMaskWidth))
	}
	return maskWidth, hostPrivacyVisibleWidth(canvas, visible, style, max(available-maskWidth, 0))
}

func hostPrivacyVisibleWidth(canvas *gfx.Canvas, value string, style gfx.TextStyle, available float32) float32 {
	if available <= 0 || value == "" {
		return 0
	}
	return min(canvas.TextWidthStyle(value, style)+1, available)
}

// hostPrivacyVNCTargetParts splits the one target that carries an account.
// Direct VNC targets have no account in their address column.
func hostPrivacyVNCTargetParts(host Host) (prefix, account, endpoint string, ok bool) {
	if (host.Protocol != protocolVNC && host.Protocol != protocolSPICE) || !host.ViaSSH || host.User == "" {
		return "", "", "", false
	}
	prefix = "vnc+ssh://"
	if host.Protocol == protocolSPICE {
		prefix = "spice+ssh://"
	}
	account = host.User + "@"
	rest, found := strings.CutPrefix(host.target, prefix)
	if !found {
		return "", "", "", false
	}
	endpoint, found = strings.CutPrefix(rest, account)
	if !found {
		return "", "", "", false
	}
	return prefix, account, endpoint, true
}

func (state *State) hostPrivacyTargetWidth(canvas *gfx.Canvas, host Host, style gfx.TextStyle, available float32) float32 {
	if available <= 0 {
		return 0
	}
	prefix, account, endpoint, split := hostPrivacyVNCTargetParts(host)
	if !split {
		if state.hostPrivacy.addressHidden() && host.Protocol != protocolSerial {
			return hostPrivacyMaskedWidth(canvas, host.target, style, available)
		}
		return hostPrivacyVisibleWidth(canvas, host.target, style, available)
	}

	prefixWidth := hostPrivacyVisibleWidth(canvas, prefix, style, available)
	remaining := max(available-prefixWidth, 0)
	switch {
	case state.hostPrivacy.userHidden() && state.hostPrivacy.addressHidden():
		return min(prefixWidth+hostPrivacyMaskedWidth(canvas, account+endpoint, style, remaining), available)
	case state.hostPrivacy.userHidden():
		accountWidth, endpointWidth := hostPrivacyMaskThenVisibleWidths(canvas, account, endpoint, style, remaining)
		return min(prefixWidth+accountWidth+endpointWidth, available)
	case state.hostPrivacy.addressHidden():
		accountWidth := hostPrivacyVisibleWidth(canvas, account, style, remaining)
		endpointWidth := hostPrivacyMaskedWidth(canvas, endpoint, style, max(remaining-accountWidth, 0))
		return min(prefixWidth+accountWidth+endpointWidth, available)
	default:
		return hostPrivacyVisibleWidth(canvas, host.target, style, available)
	}
}

func (state *State) paintHostPrivacyTarget(canvas *gfx.Canvas, bounds gfx.Rect, host Host, leading float32, style gfx.TextStyle) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	prefix, account, endpoint, split := hostPrivacyVNCTargetParts(host)
	if !split {
		if state.hostPrivacy.addressHidden() && host.Protocol != protocolSerial {
			state.paintHostPrivacyMask(canvas, bounds, host.target, style)
			return
		}
		paintHostGridLine(canvas, host.target, bounds, leading, style)
		return
	}

	prefixWidth := hostPrivacyVisibleWidth(canvas, prefix, style, bounds.Width)
	paintHostGridLine(canvas, prefix, gfx.Rect{X: bounds.X, Y: bounds.Y, Width: prefixWidth, Height: bounds.Height}, leading, style)
	x := bounds.X + prefixWidth
	remaining := max(bounds.X+bounds.Width-x, 0)
	if remaining <= 0 {
		return
	}

	switch {
	case state.hostPrivacy.userHidden() && state.hostPrivacy.addressHidden():
		state.paintHostPrivacyMask(canvas, gfx.Rect{X: x, Y: bounds.Y, Width: remaining, Height: bounds.Height}, account+endpoint, style)
	case state.hostPrivacy.userHidden():
		accountWidth, _ := hostPrivacyMaskThenVisibleWidths(canvas, account, endpoint, style, remaining)
		state.paintHostPrivacyMask(canvas, gfx.Rect{X: x, Y: bounds.Y, Width: accountWidth, Height: bounds.Height}, account, style)
		x += accountWidth
		if x < bounds.X+bounds.Width {
			paintHostGridLine(canvas, endpoint, gfx.Rect{X: x, Y: bounds.Y, Width: bounds.X + bounds.Width - x, Height: bounds.Height}, leading, style)
		}
	case state.hostPrivacy.addressHidden():
		accountWidth := hostPrivacyVisibleWidth(canvas, account, style, remaining)
		paintHostGridLine(canvas, account, gfx.Rect{X: x, Y: bounds.Y, Width: accountWidth, Height: bounds.Height}, leading, style)
		x += accountWidth
		if x < bounds.X+bounds.Width {
			state.paintHostPrivacyMask(canvas, gfx.Rect{X: x, Y: bounds.Y, Width: bounds.X + bounds.Width - x, Height: bounds.Height}, endpoint, style)
		}
	default:
		paintHostGridLine(canvas, account+endpoint, gfx.Rect{X: x, Y: bounds.Y, Width: remaining, Height: bounds.Height}, leading, style)
	}
}

func (state *State) hostPrivacyConnectionWidth(canvas *gfx.Canvas, host Host, available float32) float32 {
	if available <= 0 {
		return 0
	}
	style := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.muted}
	if host.isLocalShell() && host.target == "" {
		return hostPrivacyVisibleWidth(canvas, state.hostSubtitle(host), style, available)
	}
	if host.Protocol == protocolVNC || host.Protocol == protocolSPICE {
		return state.hostPrivacyTargetWidth(canvas, host, style, available)
	}
	if host.Protocol == protocolSerial || host.Protocol == protocolADB || host.Protocol == protocolWeb || (host.Protocol == protocolRDP || host.isWSL() || host.isLocalShell()) && host.User == "" {
		return state.hostPrivacyTargetWidth(canvas, host, style, available)
	}

	user := state.hostSubtitle(host)
	if user == "" {
		return state.hostPrivacyTargetWidth(canvas, host, style, available)
	}
	userHidden := state.hostPrivacy.userHidden()
	addressHidden := state.hostPrivacy.addressHidden()
	switch {
	case userHidden && addressHidden:
		return hostPrivacyMaskedWidth(canvas, user+"@"+host.target, style, available)
	case userHidden:
		hiddenWidth, targetWidth := hostPrivacyMaskThenVisibleWidths(canvas, user+"@", host.target, style, available)
		return min(hiddenWidth+targetWidth, available)
	case addressHidden:
		userWidth := canvas.TextWidthStyle(user, style) + 1
		hiddenWidth := hostPrivacyMaskedWidth(canvas, "@"+host.target, style, max(available-userWidth, 0))
		return min(userWidth+hiddenWidth, available)
	default:
		return min(canvas.TextWidthStyle(user+"@"+host.target, style)+1, available)
	}
}

func (state *State) paintHostPrivacyConnection(canvas *gfx.Canvas, bounds gfx.Rect, host Host) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	style := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.muted}
	if host.isLocalShell() && host.target == "" {
		paintHostGridLine(canvas, state.hostSubtitle(host), bounds, 19, style)
		return
	}
	if host.Protocol == protocolVNC || host.Protocol == protocolSPICE {
		state.paintHostPrivacyTarget(canvas, bounds, host, 19, style)
		return
	}
	if host.Protocol == protocolSerial || host.Protocol == protocolADB || host.Protocol == protocolWeb || (host.Protocol == protocolRDP || host.isWSL() || host.isLocalShell()) && host.User == "" {
		state.paintHostPrivacyTarget(canvas, bounds, host, 19, style)
		return
	}

	user := state.hostSubtitle(host)
	if user == "" {
		state.paintHostPrivacyTarget(canvas, bounds, host, 19, style)
		return
	}
	userHidden := state.hostPrivacy.userHidden()
	addressHidden := state.hostPrivacy.addressHidden()
	switch {
	case userHidden && addressHidden:
		state.paintHostPrivacyMask(canvas, bounds, user+"@"+host.target, style)
		return
	case userHidden:
		hidden := user + "@"
		hiddenWidth, _ := hostPrivacyMaskThenVisibleWidths(canvas, hidden, host.target, style, bounds.Width)
		state.paintHostPrivacyMask(canvas, gfx.Rect{X: bounds.X, Y: bounds.Y, Width: hiddenWidth, Height: bounds.Height}, hidden, style)
		x := bounds.X + hiddenWidth
		if x < bounds.X+bounds.Width {
			paintHostGridLine(canvas, host.target, gfx.Rect{X: x, Y: bounds.Y, Width: bounds.X + bounds.Width - x, Height: bounds.Height}, 19, style)
		}
		return
	case addressHidden:
		userWidth := hostPrivacyVisibleWidth(canvas, user, style, bounds.Width)
		paintHostGridLine(canvas, user, gfx.Rect{X: bounds.X, Y: bounds.Y, Width: userWidth, Height: bounds.Height}, 19, style)
		x := bounds.X + userWidth
		if x < bounds.X+bounds.Width {
			state.paintHostPrivacyMask(canvas, gfx.Rect{X: x, Y: bounds.Y, Width: bounds.X + bounds.Width - x, Height: bounds.Height}, "@"+host.target, style)
		}
		return
	default:
		paintHostGridLine(canvas, user+"@"+host.target, bounds, 19, style)
	}
}
