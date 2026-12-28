package workbench

import (
	"encoding/json"
	"slices"
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/configstore"
)

// iconColor is a device preference, independent of the interface's light/dark
// appearance and terminal colors. Stable names keep saved choices portable.
type iconColor uint8

const (
	iconMint iconColor = iota
	iconBlue
	iconRed
	iconViolet
	iconOrange
	iconGraphite
	iconColorCount
)

var iconColorNames = [...]string{"mint", "blue", "red", "violet", "orange", "graphite"}

func iconColorFromString(name string) iconColor {
	// Test builds offered sky blue in this slot before China red replaced it.
	if name == "sky" {
		return iconRed
	}
	for color, candidate := range iconColorNames {
		if name == candidate {
			return iconColor(color)
		}
	}
	return iconMint
}

func (color iconColor) normalized() iconColor {
	if color >= iconColorCount {
		return iconMint
	}
	return color
}

func (color iconColor) saved() string { return iconColorNames[color.normalized()] }

func (state *State) iconColorLabel(color iconColor) string {
	m := state.messages
	return [...]string{m.SettingsIconMint, m.SettingsIconBlue, m.SettingsIconRed,
		m.SettingsIconViolet, m.SettingsIconOrange, m.SettingsIconGraphite}[color.normalized()]
}

// A workbench owns just its current sidebar artwork. A detached window
// or tray that still uses an older image owns its pixels independently.
type iconArtwork struct {
	color  iconColor
	bitmap gfx.Bitmap
	dark   bool
}

// Keep brand variants apart from file icons' sequential IDs under 1<<60.
func (color iconColor) bitmapID(part uint64) uint64 {
	return uint64(1<<60|1<<55) + uint64(color.normalized())*3 + part
}

var iconPreviews [iconColorCount]struct {
	once   sync.Once
	bitmap gfx.Bitmap
}

// previewBitmap keeps opening the picker cheap: only its small thumbnails are
// generated. High-resolution window icons and wordmarks wait until a color is
// actually applied.
func (color iconColor) previewBitmap() gfx.Bitmap {
	color = color.normalized()
	cache := &iconPreviews[color]
	cache.once.Do(func() {
		bitmap := aboutIconTile()
		if color != iconMint {
			bitmap.Pix = slices.Clone(bitmap.Pix)
			color.recolor(bitmap.Pix, true)
			bitmap.ID = color.bitmapID(2)
		}
		cache.bitmap = bitmap
	})
	return cache.bitmap
}

// The startup path and the first window request the same icon. Share
// the last recoloring without keeping every previously selected palette.
var windowArtwork struct {
	sync.Mutex
	color iconColor
	icon  app.WindowIcon
}

func (color iconColor) windowIcon() app.WindowIcon {
	color = color.normalized()
	windowArtwork.Lock()
	defer windowArtwork.Unlock()
	if windowArtwork.color != color || len(windowArtwork.icon.RGBA) == 0 {
		icon := AppIcon()
		if color != iconMint {
			icon.RGBA = slices.Clone(icon.RGBA)
			color.recolor(icon.RGBA, false)
		}
		windowArtwork.color, windowArtwork.icon = color, icon
	}
	return windowArtwork.icon
}

func (state *State) lockupBitmap() gfx.Bitmap {
	color, dark := state.iconColor.normalized(), state.pal.dark
	art := &state.iconArt
	if art.color != color || art.dark != dark || art.bitmap.Pix == nil {
		var bitmap gfx.Bitmap
		part := uint64(0)
		if dark {
			bitmap = lockupDark()
		} else {
			bitmap = lockupLight()
			part = 1
		}
		if color != iconMint {
			bitmap.Pix = slices.Clone(bitmap.Pix)
			color.recolor(bitmap.Pix, true)
			bitmap.ID = color.bitmapID(part)
		}
		*art = iconArtwork{color: color, dark: dark, bitmap: bitmap}
	}
	return art.bitmap
}

// recolor changes only the green mark, preserving its value, alpha, highlights
// and shadows, including premultiplied BGRA. China red increases saturation.
func (color iconColor) recolor(pixels []byte, bgra bool) {
	r, b := 0, 2
	if bgra {
		r, b = b, r
	}
	for offset := 0; offset+4 <= len(pixels); offset += 4 {
		p := pixels[offset : offset+4]
		red, green, blue := float32(p[r]), float32(p[1]), float32(p[b])
		if green <= red || green <= blue || green-min(red, blue) < 4 {
			continue
		}
		low := min(red, blue)
		chroma := green - low
		var nr, ng, nb float32
		switch color {
		case iconBlue: // hue 220
			nr, ng, nb = low, low+chroma/3, green
		case iconRed: // warm, saturated China red, hue about 7
			base := max(0, low-chroma*0.75)
			nr, ng, nb = green, base+(green-base)*0.12, base
		case iconViolet: // hue 265
			nr, ng, nb = low+chroma*5/12, low, green
		case iconOrange: // hue 28
			nr, ng, nb = green, low+chroma*7/15, low
		case iconGraphite:
			nr = red*0.2126 + green*0.7152 + blue*0.0722
			ng, nb = nr, nr
		default:
			continue
		}
		p[r], p[1], p[b] = byte(nr+0.5), byte(ng+0.5), byte(nb+0.5)
	}
}

// WindowIcon is the chosen artwork for a new or running window.
func (state *State) WindowIcon() app.WindowIcon {
	if state == nil {
		return AppIcon()
	}
	return state.iconColor.windowIcon()
}

// StartupIcon returns the logo the saved settings choose for the Dock and
// taskbar, read before any window exists. A store that cannot be read keeps the
// default mark.
func StartupIcon(path string) app.WindowIcon {
	store, err := configstore.OpenShared(path, configFormat)
	if err != nil {
		return AppIcon()
	}
	defer store.Close()
	_, local, err := store.Load()
	if err != nil {
		return AppIcon()
	}
	var saved struct {
		IconColor string `json:"icon_color"`
	}
	if err := json.Unmarshal(local[localKey], &saved); err != nil {
		return AppIcon()
	}
	return iconColorFromString(saved.IconColor).windowIcon()
}

func (state *State) setIconColor(color iconColor) bool {
	color = color.normalized()
	if state.iconColor == color {
		return false
	}
	state.iconColor = color
	if state.options.SetAppIcon != nil {
		state.options.SetAppIcon(state.WindowIcon())
	}
	return true
}
