package spice

// Channel types (spice-protocol enums.h SPICE_CHANNEL_*).
type channelType uint8

const (
	channelMain     channelType = 1
	channelDisplay  channelType = 2
	channelInputs   channelType = 3
	channelCursor   channelType = 4
	channelPlayback channelType = 5
	channelRecord   channelType = 6
	channelTunnel   channelType = 7
	channelSmart    channelType = 8
	channelUSB      channelType = 9
	channelPort     channelType = 10
	channelWebDAV   channelType = 11
)

func (c channelType) String() string {
	switch c {
	case channelMain:
		return "main"
	case channelDisplay:
		return "display"
	case channelInputs:
		return "inputs"
	case channelCursor:
		return "cursor"
	case channelPlayback:
		return "playback"
	case channelRecord:
		return "record"
	case channelSmart:
		return "smartcard"
	case channelUSB:
		return "usbredir"
	case channelPort:
		return "port"
	case channelWebDAV:
		return "webdav"
	default:
		return "channel"
	}
}

const (
	spiceMagic      = "REDQ"
	spiceMajor      = 2
	spiceMinor      = 2
	spiceMaxPassLen = 60
	// ticketPubKeyBytes is SPICE_TICKET_PUBKEY_BYTES: a 1024-bit RSA key in
	// X.509 SubjectPublicKeyInfo form.
	ticketPubKeyBytes = 162
	// ticketBytes is the RSA-encrypted ticket size (1024 / 8).
	ticketBytes = 128
)

// Common capabilities (SPICE_COMMON_CAP_*).
const (
	commonCapAuthSelection = 0
	commonCapAuthSpice     = 1
	commonCapAuthSASL      = 2
	commonCapMiniHeader    = 3
)

// Link errors (SpiceLinkErr in the protocol).
const (
	linkOK                 uint32 = 0
	linkError              uint32 = 1
	linkInvalidMagic       uint32 = 2
	linkInvalidData        uint32 = 3
	linkVersionMismatch    uint32 = 4
	linkNeedSecured        uint32 = 5
	linkNeedUnsecured      uint32 = 6
	linkPermissionDenied   uint32 = 7
	linkBadConnectionID    uint32 = 8
	linkChannelUnavailable uint32 = 9
)

// Common channel messages.
const (
	msgMigrate         uint16 = 1
	msgMigrateData     uint16 = 2
	msgSetAck          uint16 = 3
	msgPing            uint16 = 4
	msgWaitForChannels uint16 = 5
	msgDisconnecting   uint16 = 6
	msgNotify          uint16 = 7
	msgList            uint16 = 8

	msgcAckSync uint16 = 1
	msgcAck     uint16 = 2
	msgcPong    uint16 = 3
)

// Main channel messages.
const (
	msgMainMigrateBegin         uint16 = 101
	msgMainInit                 uint16 = 103
	msgMainChannelsList         uint16 = 104
	msgMainMouseMode            uint16 = 105
	msgMainMultiMediaTime       uint16 = 106
	msgMainAgentConnected       uint16 = 107
	msgMainAgentDisconn         uint16 = 108
	msgMainAgentConnectedTokens uint16 = 115
	msgMainAgentData            uint16 = 109
	msgMainAgentToken           uint16 = 110
	msgMainName                 uint16 = 113
	msgMainUUID                 uint16 = 114

	msgcMainAttachChannels uint16 = 104
	msgcMainMouseModeReq   uint16 = 105
	msgcMainAgentStart     uint16 = 106
	msgcMainAgentData      uint16 = 107
	msgcMainAgentToken     uint16 = 108
)

const (
	mainCapAgentConnectedTokens = 2
	mainCapNameAndUUID          = 1
)

const (
	mouseModeServer = 1
	mouseModeClient = 2
)

// Display channel messages.
const (
	msgDisplayMode             uint16 = 101
	msgDisplayMark             uint16 = 102
	msgDisplayReset            uint16 = 103
	msgDisplayCopyBits         uint16 = 104
	msgDisplayInvalList        uint16 = 105
	msgDisplayInvalAllPixmaps  uint16 = 106
	msgDisplayInvalPalette     uint16 = 107
	msgDisplayInvalAllPalettes uint16 = 108
	msgDisplayStreamCreate     uint16 = 122
	msgDisplayStreamData       uint16 = 123
	msgDisplayStreamClip       uint16 = 124
	msgDisplayStreamDestroy    uint16 = 125
	msgDisplayStreamDestroyAll uint16 = 126

	msgDisplayDrawFill        uint16 = 302
	msgDisplayDrawOpaque      uint16 = 303
	msgDisplayDrawCopy        uint16 = 304
	msgDisplayDrawBlend       uint16 = 305
	msgDisplayDrawBlackness   uint16 = 306
	msgDisplayDrawWhiteness   uint16 = 307
	msgDisplayDrawInvers      uint16 = 308
	msgDisplayDrawRop3        uint16 = 309
	msgDisplayDrawStroke      uint16 = 310
	msgDisplayDrawText        uint16 = 311
	msgDisplayDrawTransparent uint16 = 312
	msgDisplayDrawAlphaBlend  uint16 = 313
	msgDisplaySurfaceCreate   uint16 = 314
	msgDisplaySurfaceDestroy  uint16 = 315
	msgDisplayStreamDataSized uint16 = 316
	msgDisplayMonitorsConfig  uint16 = 317
	msgDisplayDrawComposite   uint16 = 318
	msgDisplayQuality         uint16 = 322

	msgcDisplayInit                 uint16 = 101
	msgcDisplayStreamReport         uint16 = 102
	msgcDisplayPreferredCompression uint16 = 103
	msgcDisplayPreferredVideoCodec  uint16 = 105
	displayCapSizedStream                  = 0
	displayCapMonitorsConfig               = 1
	displayCapComposite                    = 2
	displayCapA8Surface                    = 3
	displayCapStreamReport                 = 4
	displayCapLZ4Compression               = 5
	displayCapPrefCompression              = 6
	displayCapGLScanout                    = 7
	displayCapMultiCodec                   = 8
	displayCapCodecMJPEG                   = 9
	displayCapCodecVP8                     = 10
	displayCapCodecH264                    = 11
	displayCapPrefVideoCodec               = 12
	displayCapCodecVP9                     = 13
	displayCapCodecH265                    = 14
	imageCompressionOff                    = 1
	imageCompressionAutoGLZ                = 2
	imageCompressionAutoLZ                 = 3
	imageCompressionQUIC                   = 4
	imageCompressionGLZ                    = 5
	imageCompressionLZ                     = 6
	imageCompressionLZ4                    = 7
)

// Inputs channel messages.
const (
	msgInputsInit           uint16 = 101
	msgInputsKeyModifiers   uint16 = 102
	msgInputsMouseMotionAck uint16 = 111
	msgcInputsKeyDown       uint16 = 101
	msgcInputsKeyUp         uint16 = 102
	msgcInputsKeyModifiers  uint16 = 103
	msgcInputsKeyScancode   uint16 = 104
	msgcInputsMouseMotion   uint16 = 111
	msgcInputsMousePosition uint16 = 112
	msgcInputsMousePress    uint16 = 113
	msgcInputsMouseRelease  uint16 = 114
	inputsCapKeyScancode           = 0
	mouseButtonLeft                = 1
	mouseButtonMiddle              = 2
	mouseButtonRight               = 3
	mouseButtonUp                  = 4
	mouseButtonDown                = 5
	mouseButtonSide                = 6
	mouseButtonExtra               = 7
	mouseMaskLeft                  = 1 << 0
	mouseMaskMiddle                = 1 << 1
	mouseMaskRight                 = 1 << 2
	mouseMaskUp                    = 1 << 3
	mouseMaskDown                  = 1 << 4
	mouseMaskSide                  = 1 << 5
	mouseMaskExtra                 = 1 << 6
	inputMotionAckBunch            = 4
)

// Cursor channel messages and flags.
const (
	msgCursorInit       uint16 = 101
	msgCursorReset      uint16 = 102
	msgCursorSet        uint16 = 103
	msgCursorMove       uint16 = 104
	msgCursorHide       uint16 = 105
	msgCursorTrail      uint16 = 106
	msgCursorInvalOne   uint16 = 107
	msgCursorInvalAll   uint16 = 108
	cursorFlagNone      uint16 = 1 << 0
	cursorFlagCacheMe   uint16 = 1 << 1
	cursorFlagFromCache uint16 = 1 << 2
	cursorTypeAlpha     uint8  = 0
	cursorTypeMono      uint8  = 1
	cursorTypeColor4    uint8  = 2
	cursorTypeColor8    uint8  = 3
	cursorTypeColor16   uint8  = 4
	cursorTypeColor24   uint8  = 5
	cursorTypeColor32   uint8  = 6
)

// Display image types, flags and formats.
const (
	imageTypeBitmap            = 0
	imageTypeQUIC              = 1
	imageTypeLZPLT             = 100
	imageTypeLZRGB             = 101
	imageTypeGLZRGB            = 102
	imageTypeFromCache         = 103
	imageTypeSurface           = 104
	imageTypeJPEG              = 105
	imageTypeFromCacheLossless = 106
	imageTypeZlibGLZ           = 107
	imageTypeJPEGAlpha         = 108
	imageTypeLZ4               = 109

	imageFlagCacheMe        = 1 << 0
	imageFlagHighBitsSet    = 1 << 1
	imageFlagCacheReplaceMe = 1 << 2

	bitmapFormatInvalid = 0
	bitmapFormat1BitLE  = 1
	bitmapFormat1BitBE  = 2
	bitmapFormat4BitLE  = 3
	bitmapFormat4BitBE  = 4
	bitmapFormat8Bit    = 5
	bitmapFormat16Bit   = 6
	bitmapFormat24Bit   = 7
	bitmapFormat32Bit   = 8
	bitmapFormatRGBA    = 9
	bitmapFormat8BitA   = 10

	bitmapFlagPalCacheMe   = 1 << 0
	bitmapFlagPalFromCache = 1 << 1
	bitmapFlagTopDown      = 1 << 2

	surfaceFmt1A       = 1
	surfaceFmt8A       = 8
	surfaceFmt16_555   = 16
	surfaceFmt16_565   = 80
	surfaceFmt32xRGB   = 32
	surfaceFmt32ARGB   = 96
	surfaceFlagPrimary = 1 << 0

	brushTypeNone    = 0
	brushTypeSolid   = 1
	brushTypePattern = 2

	clipTypeNone  = 0
	clipTypeRects = 1

	maskFlagInvers = 1 << 0

	ropdInversSrc   = 1 << 0
	ropdInversBrush = 1 << 1
	ropdInversDest  = 1 << 2
	ropdOpPut       = 1 << 3
	ropdOpOr        = 1 << 4
	ropdOpAnd       = 1 << 5
	ropdOpXor       = 1 << 6
	ropdOpBlackness = 1 << 7
	ropdOpWhiteness = 1 << 8
	ropdOpInvers    = 1 << 9
	ropdInversRes   = 1 << 10

	lzImageTypeInvalid = 0
	lzImageTypePLT1LE  = 1
	lzImageTypePLT1BE  = 2
	lzImageTypePLT4LE  = 3
	lzImageTypePLT4BE  = 4
	lzImageTypePLT8    = 5
	lzImageTypeRGB16   = 6
	lzImageTypeRGB24   = 7
	lzImageTypeRGB32   = 8
	lzImageTypeRGBA    = 9
	lzImageTypeXXXA    = 10
	lzImageTypeA8      = 11
	lzMagic            = 0x20205a4c // "  ZL" in big-endian field order
	lzVersion          = (1 << 16) | 1
)

// vdagent protocol.
const (
	vdAgentProtocol       = 1
	vdAgentMaxDataSize    = 2048
	vdAgentMessageHeader  = 20 // protocol, type, opaque, size
	vdAgentServerTokens   = 10
	vdAgentMouseState     = 1
	vdAgentMonitorsConfig = 2
	vdAgentReply          = 3
	vdAgentClipboard      = 4
	vdAgentDisplayConfig  = 5
	vdAgentAnnounceCaps   = 6
	vdAgentClipboardGrab  = 7
	vdAgentClipboardReq   = 8
	vdAgentClipboardRel   = 9
	vdAgentMaxClipboard   = 14

	vdAgentClipboardNone     = 0
	vdAgentClipboardUTF8Text = 1

	vdAgentCapMonitorsConfig      = 1
	vdAgentCapReply               = 2
	vdAgentCapClipboardByDemand   = 5
	vdAgentCapClipboardSelection  = 6
	vdAgentCapSparseMonitors      = 7
	vdAgentCapMaxClipboard        = 10
	vdAgentCapMonitorsPosition    = 12
	vdAgentCapClipboardGrabSerial = 17

	vdAgentSelectionClipboard = 0

	vdAgentMonitorsFlagUsePos = 1 << 0

	vdAgentSuccess = 1
	vdAgentError   = 2
)
