package workbench

import (
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"motty/internal/richtext"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Limits for a Markdown-referenced local image.
const (
	maxRichImageFileBytes    = 16 << 20
	maxRichImageDecodePixels = 20 << 20
)

var (
	errRichImageUnsupported = errors.New("markdown image: only local image files are supported")
	errRichImageNoDirectory = errors.New("markdown image: no local working directory to resolve a relative path")
)

// resolveRichImage turns a Markdown image destination into a local file path.
// Only local files (absolute, relative to the shell's working directory, ~/,
// or file:// URLs on this machine) are accepted; http/data URLs fall back to
// the source text.
func (t *terminal) resolveRichImage(dest string) (string, error) {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", errors.New("markdown image: empty path")
	}
	if t.remoteSession {
		// Output from an SSH/telnet program describes paths on that host;
		// resolving absolute paths or ~ against this machine would read local
		// files on request of the remote side.
		return "", errRichImageUnsupported
	}
	lower := strings.ToLower(dest)
	if strings.HasPrefix(lower, "file://") {
		parsed, err := url.Parse(dest)
		if err != nil {
			return "", err
		}
		if parsed.Host != "" && !localDirectoryHost(parsed.Host) {
			return "", errRichImageUnsupported
		}
		path, err := url.PathUnescape(parsed.Path)
		if err != nil || path == "" {
			return "", errRichImageUnsupported
		}
		// file:///C:/... is a Windows drive path; url.Parse keeps the leading
		// slash, which filepath.Clean would turn into an invalid \C:\... path.
		if len(path) >= 3 && path[0] == '/' && isASCIIAlpha(path[1]) && path[2] == ':' {
			path = path[1:]
		}
		return filepath.Clean(filepath.FromSlash(path)), nil
	}
	if strings.Contains(dest, "://") || strings.HasPrefix(lower, "data:") {
		return "", errRichImageUnsupported
	}
	if strings.HasPrefix(dest, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if dest == "~" {
			return home, nil
		}
		if strings.HasPrefix(dest, "~/") || strings.HasPrefix(dest, "~"+string(filepath.Separator)) {
			return filepath.Join(home, dest[2:]), nil
		}
		return "", errRichImageUnsupported
	}
	if filepath.IsAbs(dest) {
		return filepath.Clean(dest), nil
	}
	base, ok := t.richImageBase()
	if !ok {
		return "", errRichImageNoDirectory
	}
	return filepath.Join(base, dest), nil
}

// richImageBase is the shell's local working directory, used for relative
// image paths; remote/unknown directories are not trusted for local reads.
func (t *terminal) richImageBase() (string, bool) {
	if cwd, ok := t.screen.WorkingDirectory(); ok && localDirectoryHost(cwd.Host) && validLocalDirectory(cwd.Path) {
		return cwd.Path, true
	}
	if cwd := t.reportedDirectory; cwd.Path != "" && localDirectoryHost(cwd.Host) && validLocalDirectory(cwd.Path) {
		return cwd.Path, true
	}
	return "", false
}

// renderRichImage decodes one local image file into a premultiplied BGRA
// bitmap, downscaling pictures above the bitmap pixel budget.
func renderRichImage(path string) (richtext.Bitmap, error) {
	// Stat before opening: opening a FIFO blocks until a writer appears, which
	// would leak a render goroutine per repeated image line.
	info, err := os.Stat(path)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: %w", err)
	}
	if info.IsDir() {
		return richtext.Bitmap{}, errors.New("markdown image: path is a directory")
	}
	if !info.Mode().IsRegular() {
		return richtext.Bitmap{}, errors.New("markdown image: path is not a regular file")
	}
	if info.Size() <= 0 || info.Size() > maxRichImageFileBytes {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: file size %d is out of range", info.Size())
	}
	file, err := os.Open(path)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: %w", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: %w", err)
	}
	if !opened.Mode().IsRegular() {
		return richtext.Bitmap{}, errors.New("markdown image: path is not a regular file")
	}
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: %w", err)
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > maxRichImageDecodePixels/config.Height {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: dimensions %dx%d exceed limits", config.Width, config.Height)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: %w", err)
	}
	decoded, _, err := image.Decode(file)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("markdown image: %w", err)
	}
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width*height > richtext.MaxBitmapPixels {
		ratio := math.Sqrt(float64(richtext.MaxBitmapPixels) / float64(width*height))
		targetWidth := max(1, int(float64(width)*ratio))
		targetHeight := max(1, int(float64(height)*ratio))
		scaled := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
		xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), decoded, bounds, xdraw.Src, nil)
		decoded = scaled
	}
	return richtext.BitmapFromImage(decoded)
}

func isASCIIAlpha(b byte) bool { return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' }
