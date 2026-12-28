// Package x11 implements the server side of the X11 core protocol used by
// Motty's built-in display: SSH X11 channels connect here instead of to an X
// server installed on the computer. Each mapped top-level window is shown in a
// Motty window, drawn into a software surface, and receives pointer, keyboard
// and clipboard input from it.
package x11

import "encoding/binary"

// Core protocol opcodes (X11 protocol reference, appendix B).
const (
	opCreateWindow            = 1
	opChangeWindowAttributes  = 2
	opGetWindowAttributes     = 3
	opDestroyWindow           = 4
	opDestroySubwindows       = 5
	opChangeSaveSet           = 6
	opReparentWindow          = 7
	opMapWindow               = 8
	opMapSubwindows           = 9
	opUnmapWindow             = 10
	opUnmapSubwindows         = 11
	opConfigureWindow         = 12
	opCirculateWindow         = 13
	opGetGeometry             = 14
	opQueryTree               = 15
	opInternAtom              = 16
	opGetAtomName             = 17
	opChangeProperty          = 18
	opDeleteProperty          = 19
	opGetProperty             = 20
	opListProperties          = 21
	opSetSelectionOwner       = 22
	opGetSelectionOwner       = 23
	opConvertSelection        = 24
	opSendEvent               = 25
	opGrabPointer             = 26
	opUngrabPointer           = 27
	opGrabButton              = 28
	opUngrabButton            = 29
	opChangeActivePointerGrab = 30
	opGrabKeyboard            = 31
	opUngrabKeyboard          = 32
	opGrabKey                 = 33
	opUngrabKey               = 34
	opAllowEvents             = 35
	opGrabServer              = 36
	opUngrabServer            = 37
	opQueryPointer            = 38
	opGetMotionEvents         = 39
	opTranslateCoordinates    = 40
	opWarpPointer             = 41
	opSetInputFocus           = 42
	opGetInputFocus           = 43
	opQueryKeymap             = 44
	opOpenFont                = 45
	opCloseFont               = 46
	opQueryFont               = 47
	opQueryTextExtents        = 48
	opListFonts               = 49
	opListFontsWithInfo       = 50
	opSetFontPath             = 51
	opGetFontPath             = 52
	opCreatePixmap            = 53
	opFreePixmap              = 54
	opCreateGC                = 55
	opChangeGC                = 56
	opCopyGC                  = 57
	opSetDashes               = 58
	opSetClipRectangles       = 59
	opFreeGC                  = 60
	opClearArea               = 61
	opCopyArea                = 62
	opCopyPlane               = 63
	opPolyPoint               = 64
	opPolyLine                = 65
	opPolySegment             = 66
	opPolyRectangle           = 67
	opPolyArc                 = 68
	opFillPoly                = 69
	opPolyFillRectangle       = 70
	opPolyFillArc             = 71
	opPutImage                = 72
	opGetImage                = 73
	opPolyText8               = 74
	opPolyText16              = 75
	opImageText8              = 76
	opImageText16             = 77
	opCreateColormap          = 78
	opFreeColormap            = 79
	opCopyColormapAndFree     = 80
	opInstallColormap         = 81
	opUninstallColormap       = 82
	opListInstalledColormaps  = 83
	opAllocColor              = 84
	opAllocNamedColor         = 85
	opAllocColorCells         = 86
	opAllocColorPlanes        = 87
	opFreeColors              = 88
	opStoreColors             = 89
	opStoreNamedColor         = 90
	opQueryColors             = 91
	opLookupColor             = 92
	opCreateCursor            = 93
	opCreateGlyphCursor       = 94
	opFreeCursor              = 95
	opRecolorCursor           = 96
	opQueryBestSize           = 97
	opQueryExtension          = 98
	opListExtensions          = 99
	opChangeKeyboardMapping   = 100
	opGetKeyboardMapping      = 101
	opChangeKeyboardControl   = 102
	opGetKeyboardControl      = 103
	opBell                    = 104
	opChangePointerControl    = 105
	opGetPointerControl       = 106
	opSetScreenSaver          = 107
	opGetScreenSaver          = 108
	opChangeHosts             = 109
	opListHosts               = 110
	opSetAccessControl        = 111
	opSetCloseDownMode        = 112
	opKillClient              = 113
	opRotateProperties        = 114
	opForceScreenSaver        = 115
	opSetPointerMapping       = 116
	opGetPointerMapping       = 117
	opSetModifierMapping      = 118
	opGetModifierMapping      = 119
	opNoOperation             = 127
)

// Error codes.
const (
	errBadRequest        = 1
	errBadValue          = 2
	errBadWindow         = 3
	errBadPixmap         = 4
	errBadAtom           = 5
	errBadCursor         = 6
	errBadFont           = 7
	errBadMatch          = 8
	errBadDrawable       = 9
	errBadAccess         = 10
	errBadAlloc          = 11
	errBadColormap       = 12
	errBadGContext       = 13
	errBadIDChoice       = 14
	errBadName           = 15
	errBadLength         = 16
	errBadImplementation = 17
)

// Event codes.
const (
	evKeyPress         = 2
	evKeyRelease       = 3
	evButtonPress      = 4
	evButtonRelease    = 5
	evMotionNotify     = 6
	evEnterNotify      = 7
	evLeaveNotify      = 8
	evFocusIn          = 9
	evFocusOut         = 10
	evKeymapNotify     = 11
	evExpose           = 12
	evGraphicsExpose   = 13
	evNoExpose         = 14
	evVisibilityNotify = 15
	evCreateNotify     = 16
	evDestroyNotify    = 17
	evUnmapNotify      = 18
	evMapNotify        = 19
	evMapRequest       = 20
	evReparentNotify   = 21
	evConfigureNotify  = 22
	evConfigureRequest = 23
	evGravityNotify    = 24
	evResizeRequest    = 25
	evCirculateNotify  = 26
	evCirculateRequest = 27
	evPropertyNotify   = 28
	evSelectionClear   = 29
	evSelectionRequest = 30
	evSelectionNotify  = 31
	evColormapNotify   = 32
	evClientMessage    = 33
	evMappingNotify    = 34
	evGenericEvent     = 35
)

// Event masks (Set of events selected on a window).
const (
	maskKeyPress             = 1 << 0
	maskKeyRelease           = 1 << 1
	maskButtonPress          = 1 << 2
	maskButtonRelease        = 1 << 3
	maskEnterWindow          = 1 << 4
	maskLeaveWindow          = 1 << 5
	maskPointerMotion        = 1 << 6
	maskPointerMotionHint    = 1 << 7
	maskButton1Motion        = 1 << 8
	maskButton2Motion        = 1 << 9
	maskButton3Motion        = 1 << 10
	maskButton4Motion        = 1 << 11
	maskButton5Motion        = 1 << 12
	maskButtonMotion         = 1 << 13
	maskKeymapState          = 1 << 14
	maskExposure             = 1 << 15
	maskVisibilityChange     = 1 << 16
	maskStructureNotify      = 1 << 17
	maskResizeRedirect       = 1 << 18
	maskSubstructureNotify   = 1 << 19
	maskSubstructureRedirect = 1 << 20
	maskFocusChange          = 1 << 21
	maskPropertyChange       = 1 << 22
	maskColormapChange       = 1 << 23
	maskOwnerGrabButton      = 1 << 24
)

// Window attribute value-mask bits (CreateWindow, ChangeWindowAttributes).
const (
	cwBackPixmap       = 1 << 0
	cwBackPixel        = 1 << 1
	cwBorderPixmap     = 1 << 2
	cwBorderPixel      = 1 << 3
	cwBitGravity       = 1 << 4
	cwWinGravity       = 1 << 5
	cwBackingStore     = 1 << 6
	cwBackingPlanes    = 1 << 7
	cwBackingPixel     = 1 << 8
	cwOverrideRedirect = 1 << 9
	cwSaveUnder        = 1 << 10
	cwEventMask        = 1 << 11
	cwDontPropagate    = 1 << 12
	cwColormap         = 1 << 13
	cwCursor           = 1 << 14
)

// GC component value-mask bits.
const (
	gcFunction          = 1 << 0
	gcPlaneMask         = 1 << 1
	gcForeground        = 1 << 2
	gcBackground        = 1 << 3
	gcLineWidth         = 1 << 4
	gcLineStyle         = 1 << 5
	gcCapStyle          = 1 << 6
	gcJoinStyle         = 1 << 7
	gcFillStyle         = 1 << 8
	gcFillRule          = 1 << 9
	gcTile              = 1 << 10
	gcStipple           = 1 << 11
	gcTileStipXOrigin   = 1 << 12
	gcTileStipYOrigin   = 1 << 13
	gcFont              = 1 << 14
	gcSubwindowMode     = 1 << 15
	gcGraphicsExposures = 1 << 16
	gcClipXOrigin       = 1 << 17
	gcClipYOrigin       = 1 << 18
	gcClipMask          = 1 << 19
	gcDashOffset        = 1 << 20
	gcDashList          = 1 << 21
	gcArcMode           = 1 << 22
)

// ConfigureWindow value-mask bits.
const (
	configX           = 1 << 0
	configY           = 1 << 1
	configWidth       = 1 << 2
	configHeight      = 1 << 3
	configBorderWidth = 1 << 4
	configSibling     = 1 << 5
	configStackMode   = 1 << 6
)

// Predefined atoms (X11 protocol reference, appendix A).
var predefinedAtoms = []string{
	"PRIMARY", "SECONDARY", "ARC", "ATOM", "BITMAP", "CARDINAL", "COLORMAP", "CURSOR",
	"CUT_BUFFER0", "CUT_BUFFER1", "CUT_BUFFER2", "CUT_BUFFER3", "CUT_BUFFER4", "CUT_BUFFER5",
	"CUT_BUFFER6", "CUT_BUFFER7", "DRAWABLE", "FONT", "INTEGER", "PIXMAP", "POINT",
	"RECTANGLE", "RESOURCE_MANAGER", "RGB_COLOR_MAP", "RGB_BEST_MAP", "RGB_BLUE_MAP",
	"RGB_DEFAULT_MAP", "RGB_GRAY_MAP", "RGB_GREEN_MAP", "RGB_RED_MAP", "STRING", "VISUALID",
	"WINDOW", "WM_COMMAND", "WM_HINTS", "WM_CLIENT_MACHINE", "WM_ICON_NAME", "WM_ICON_SIZE",
	"WM_NAME", "WM_NORMAL_HINTS", "WM_SIZE_HINTS", "WM_ZOOM_HINTS", "MIN_SPACE", "NORM_SPACE",
	"MAX_SPACE", "END_SPACE", "SUPERSCRIPT_X", "SUPERSCRIPT_Y", "SUBSCRIPT_X", "SUBSCRIPT_Y",
	"UNDERLINE_POSITION", "UNDERLINE_THICKNESS", "STRIKEOUT_ASCENT", "STRIKEOUT_DESCENT",
	"ITALIC_ANGLE", "X_HEIGHT", "QUAD_WIDTH", "WEIGHT", "POINT_SIZE", "RESOLUTION",
	"COPYRIGHT", "NOTICE", "FONT_NAME", "FAMILY_NAME", "FULL_NAME", "CAP_HEIGHT", "WM_CLASS",
	"WM_TRANSIENT_FOR",
}

const (
	atomPrimary  = 1
	atomAtom     = 4
	atomCardinal = 6
	atomString   = 31
	atomWindow   = 33
	atomWMHints  = 35
	atomWMName   = 39
	atomWMClass  = 67
)

// requestReader reads a request body in the client's byte order, returning
// zero values past the end so a malformed request cannot make a handler panic
// on a slice operation.
type requestReader struct {
	data     []byte
	order    binary.ByteOrder
	pos      int
	dataByte byte
}

func (r *requestReader) u8() byte {
	if r.pos >= len(r.data) {
		return 0
	}
	value := r.data[r.pos]
	r.pos++
	return value
}

func (r *requestReader) u16() uint16 {
	if r.pos+2 > len(r.data) {
		r.pos = len(r.data)
		return 0
	}
	value := r.order.Uint16(r.data[r.pos:])
	r.pos += 2
	return value
}

func (r *requestReader) i16() int16 { return int16(r.u16()) }

func (r *requestReader) u32() uint32 {
	if r.pos+4 > len(r.data) {
		r.pos = len(r.data)
		return 0
	}
	value := r.order.Uint32(r.data[r.pos:])
	r.pos += 4
	return value
}

func (r *requestReader) i32() int32 { return int32(r.u32()) }

func (r *requestReader) take(n int) []byte {
	if n < 0 {
		return nil
	}
	if r.pos+n > len(r.data) {
		r.pos = len(r.data)
		return nil
	}
	value := r.data[r.pos : r.pos+n]
	r.pos += n
	return value
}

func (r *requestReader) remaining() int { return len(r.data) - r.pos }

// replyWriter builds a reply in the client's byte order.
type replyWriter struct {
	buf   []byte
	order binary.ByteOrder
}

func newReply(order binary.ByteOrder, extra int) *replyWriter {
	if extra < 0 {
		extra = 0
	}
	return &replyWriter{buf: make([]byte, 32+pad4(extra)), order: order}
}

func (w *replyWriter) setType(value byte)           { w.buf[0] = value }
func (w *replyWriter) setData(value byte)           { w.buf[1] = value }
func (w *replyWriter) setSeq(value uint16)          { w.order.PutUint16(w.buf[2:], value) }
func (w *replyWriter) setU32(off int, value uint32) { w.order.PutUint32(w.buf[off:], value) }
func (w *replyWriter) setU16(off int, value uint16) { w.order.PutUint16(w.buf[off:], value) }
func (w *replyWriter) setU8(off int, value byte)    { w.buf[off] = value }
func (w *replyWriter) extra() []byte                { return w.buf[32:] }
func (w *replyWriter) bytes() []byte                { return w.buf }

// writeEvent builds a 32-byte event packet.
func eventPacket(order binary.ByteOrder, code byte, seq uint16) []byte {
	buf := make([]byte, 32)
	buf[0] = code
	order.PutUint16(buf[2:], seq)
	return buf
}

func pad4(n int) int { return (n + 3) &^ 3 }
