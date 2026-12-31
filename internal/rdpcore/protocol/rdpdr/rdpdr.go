// Package rdpdr implements the MS-RDPEFS (Remote Desktop Protocol: File System
// Virtual Channel Extension) for redirecting local disk drives to an RDP server.
//
// The handler manages the RDPDR static virtual channel initialization sequence
// and dispatches I/O requests to registered disk devices.
package rdpdr

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// Shared header Component values (MS-RDPEFS 2.2.1.1)
const (
	ComponentRDPDR uint16 = 0x4472 // "Dr" — device redirection
)

// Shared header PacketID values (MS-RDPEFS 2.2.1.1)
const (
	PakIDServerAnnounce     uint16 = 0x496E // Server Announce Request
	PakIDClientIDConfirm    uint16 = 0x4343 // Client Announce Reply / Server Client ID Confirm (same ID)
	PakIDClientNameReq      uint16 = 0x434E // Client Name Request
	PakIDServerCoreCap      uint16 = 0x5350 // Server Core Capability Request
	PakIDClientCoreCap      uint16 = 0x4350 // Client Core Capability Response
	PakIDDeviceListAnnounce uint16 = 0x4441 // Client Device List Announce
	PakIDDeviceReply        uint16 = 0x6472 // Server Device Announce Response
	PakIDDeviceIORequest    uint16 = 0x4952 // Server Device I/O Request
	PakIDDeviceIOCompletion uint16 = 0x4943 // Client Device I/O Completion
	PakIDDeviceListRemove   uint16 = 0x444D // Client Device List Remove
	PakIDUserLoggedOn       uint16 = 0x554C // Server User Logged On
)

// Device types (MS-RDPEFS 2.2.1.3)
const (
	DeviceTypeDisk uint32 = 0x00000008
)

// Device is the interface that all redirected devices must implement.
type Device interface {
	ID() uint32
	Type() uint32
	Name() string
	HandleIRP(h *Handler, req *IORequest)
}

// Capability types (MS-RDPEFS 2.2.2.1)
const (
	CapGeneralType uint16 = 0x0001
	CapDriveType   uint16 = 0x0004
)

// General capability version (MS-RDPEFS 2.2.2.7.1)
const (
	GeneralCapVersion1 uint32 = 0x00000001
	GeneralCapVersion2 uint32 = 0x00000002
)

// I/O code 1 flags (MS-RDPEFS 2.2.2.7.1)
const (
	IOCode1FirstRDPDR  uint32 = 0x00000001
	IOCode1ReadWrite   uint32 = 0x00000002
	IOCode1DeviceCtl   uint32 = 0x00000004
	IOCode1QueryVolume uint32 = 0x00000008
	IOCode1QueryInfo   uint32 = 0x00000010
	IOCode1SetInfo     uint32 = 0x00000020
	IOCode1QueryDir    uint32 = 0x00000040
	IOCode1NotifyDir   uint32 = 0x00000080
	IOCode1LockCtl     uint32 = 0x00000100
)

// Extra flags 1 (MS-RDPEFS 2.2.2.7.1)
const (
	ExtraFlags1AllowUsers uint32 = 0x00000001
)

// IRP major function codes (MS-RDPEFS 2.2.1.4)
const (
	IrpCreate        uint32 = 0x00000000 // IRP_MJ_CREATE
	IrpClose         uint32 = 0x00000002 // IRP_MJ_CLOSE
	IrpRead          uint32 = 0x00000003 // IRP_MJ_READ
	IrpWrite         uint32 = 0x00000004 // IRP_MJ_WRITE
	IrpQueryInfo     uint32 = 0x00000005 // IRP_MJ_QUERY_INFORMATION
	IrpSetInfo       uint32 = 0x00000006 // IRP_MJ_SET_INFORMATION
	IrpQueryVolume   uint32 = 0x0000000A // IRP_MJ_QUERY_VOLUME_INFORMATION
	IrpSetVolume     uint32 = 0x0000000B // IRP_MJ_SET_VOLUME_INFORMATION
	IrpDirControl    uint32 = 0x0000000C // IRP_MJ_DIRECTORY_CONTROL
	IrpDeviceControl uint32 = 0x0000000E // IRP_MJ_DEVICE_CONTROL
	IrpLockControl   uint32 = 0x00000011 // IRP_MJ_LOCK_CONTROL
)

// IRP minor function codes
const (
	IrpMnQueryDir  uint32 = 0x00000001
	IrpMnNotifyDir uint32 = 0x00000002
)

// NTSTATUS codes (subset used by MS-RDPEFS)
const (
	StatusSuccess               uint32 = 0x00000000
	StatusNoMoreFiles           uint32 = 0x80000006
	StatusInvalidHandle         uint32 = 0xC0000008
	StatusInsufficientResources uint32 = 0xC000009A
	StatusAccessDenied          uint32 = 0xC0000022
	StatusObjectNameInvalid     uint32 = 0xC0000033
	StatusObjectNameNotFound    uint32 = 0xC0000034
	StatusObjectNameCollision   uint32 = 0xC0000035
	StatusNoSuchFile            uint32 = 0xC000000F
	StatusNotADirectory         uint32 = 0xC0000103
	StatusFileIsADirectory      uint32 = 0xC00000BA
	StatusNotSupported          uint32 = 0xC00000BB
	StatusDirectoryNotEmpty     uint32 = 0xC0000101
	StatusInvalidParameter      uint32 = 0xC000000D
	StatusInvalidDeviceRequest  uint32 = 0xC0000010
	StatusNotAReparsePoint      uint32 = 0xC0000275
	StatusObjectPathNotFound    uint32 = 0xC000003A
	StatusDiskFull              uint32 = 0xC000007F
	StatusEndOfFile             uint32 = 0xC0000011
	StatusUnsuccessful          uint32 = 0xC0000001
	StatusTooManyOpenedFiles    uint32 = 0xC000011F
)

// Create disposition values (MS-SMB2 2.2.13)
const (
	FileSupersede   uint32 = 0x00000000
	FileOpen        uint32 = 0x00000001
	FileCreate      uint32 = 0x00000002
	FileOpenIf      uint32 = 0x00000003
	FileOverwrite   uint32 = 0x00000004
	FileOverwriteIf uint32 = 0x00000005
)

// Create options (MS-SMB2 2.2.13)
const (
	FileDirectoryFile    uint32 = 0x00000001
	FileNonDirectoryFile uint32 = 0x00000040
	FileDeleteOnClose    uint32 = 0x00001000
)

// File information classes (MS-FSCC)
const (
	FileDirectoryInformation     uint32 = 1
	FileFullDirectoryInformation uint32 = 2
	FileBothDirectoryInformation uint32 = 3
	FileBasicInformation         uint32 = 4
	FileStandardInformation      uint32 = 5
	FileRenameInformation        uint32 = 10
	FileNamesInformation         uint32 = 12
	FileDispositionInformation   uint32 = 13
	FileAllocationInformation    uint32 = 19
	FileEndOfFileInformation     uint32 = 20
	FileAttributeTagInformation  uint32 = 35
)

// Volume information classes (MS-FSCC)
const (
	FileFsVolumeInformation    uint32 = 1
	FileFsSizeInformation      uint32 = 3
	FileFsAttributeInformation uint32 = 5
	FileFsFullSizeInformation  uint32 = 7
	FileFsDeviceInformation    uint32 = 4
)

// File attributes (MS-FSCC 2.6)
const (
	FileAttrReadOnly  uint32 = 0x00000001
	FileAttrHidden    uint32 = 0x00000002
	FileAttrDirectory uint32 = 0x00000010
	FileAttrNormal    uint32 = 0x00000080
	FileAttrArchive   uint32 = 0x00000020
)

// Create information values returned in IO completion
const (
	FileSuperseded  uint8 = 0x00
	FileOpened      uint8 = 0x01
	FileCreated     uint8 = 0x02
	FileOverwritten uint8 = 0x03
)

// IORequest holds the parsed fields of a DR_DEVICE_IOREQUEST.
type IORequest struct {
	DeviceID     uint32
	FileID       uint32
	CompletionID uint32
	MajorFn      uint32
	MinorFn      uint32
	Payload      []byte // remaining bytes after the 20-byte header
}

// Handler manages the RDPDR static virtual channel.
type Handler struct {
	sendFn       func([]byte) error
	log          *slog.Logger
	clientID     uint32
	computerName string
	// Motty: the version the client announces, negotiated as FreeRDP does
	// (min(1, serverMajor), min(0x000D, serverMinor)) instead of a fixed
	// 1.12, and the version Server Client ID Confirm asks for.
	clientVersionMajor uint16
	clientVersionMinor uint16
	userLoggedOn       bool // true after Server User Logged On received
	gotServerCap       bool // true after Server Core Capability Request received
	gotIDConfirm       bool // true after Server Client ID Confirm received
	// drivesAnnounced: the drives went out in this handshake. Motty.
	drivesAnnounced bool
	serverCapGenVer uint32 // server's general capability version (1 or 2)
	serverIOCode1   uint32 // server's ioCode1 from general capability
	// serverHasDriveCap: the server announced the Drive capability. Motty:
	// a client answers only the capabilities the server announced.
	serverHasDriveCap bool
	mu                sync.Mutex
	devices           map[uint32]Device

	// Motty: I/O requests run on one goroutine of their own, in the order
	// they arrive, so a slow disk never holds up the connection's receive
	// loop and with it the screen. Upstream handled them inline.
	irpMu    sync.Mutex
	irpReady *sync.Cond
	irps     []*IORequest
	irpBytes int  // payload bytes queued
	closed   bool // Close was called: the worker ends, nothing more queues

	// sendMu orders sends against Close: once Close returns nothing more is
	// sent, so a completion still being worked out when the connection ends
	// cannot reach the next connection, where completion IDs start over.
	// Motty.
	sendMu     sync.RWMutex
	sendClosed bool
}

// send writes a PDU to the channel unless the handler is closed.
func (h *Handler) send(pdu []byte) error {
	h.sendMu.RLock()
	defer h.sendMu.RUnlock()
	if h.sendClosed {
		return errHandlerClosed
	}
	return h.sendFn(pdu)
}

var errHandlerClosed = errors.New("rdpdr: handler closed")

// maxQueuedIRPBytes bounds the payload waiting for the worker; beyond it a
// request is failed at once rather than held. Motty.
const maxQueuedIRPBytes = 64 << 20

// maxQueuedIRPs bounds the requests waiting for the worker, whatever their
// size. Motty.
const maxQueuedIRPs = 4096

// emptyResponse is the body of a completion that carries no data for a
// request of the major function: the Length or FileId fields and padding
// MS-RDPEFS 2.2.1.5 gives each response, all zero. Motty: upstream sent no
// body for some of them.
func emptyResponse(major uint32) []byte {
	switch major {
	case IrpCreate, IrpClose, IrpWrite, IrpDirControl, IrpLockControl:
		return make([]byte, 5)
	default:
		return make([]byte, 4)
	}
}

// NewHandler creates an RDPDR handler.
// sendFn writes data to the "rdpdr" static virtual channel.
func NewHandler(sendFn func([]byte) error, log *slog.Logger, computerName string) *Handler {
	h := &Handler{
		sendFn:       sendFn,
		log:          log,
		computerName: computerName,
		devices:      make(map[uint32]Device),
	}
	h.irpReady = sync.NewCond(&h.irpMu)
	go h.runIRPs()
	return h
}

// runIRPs handles queued I/O requests until Close.
func (h *Handler) runIRPs() {
	for {
		h.irpMu.Lock()
		for len(h.irps) == 0 && !h.closed {
			h.irpReady.Wait()
		}
		if h.closed {
			h.irps = nil
			h.irpMu.Unlock()
			return
		}
		req := h.irps[0]
		h.irps[0] = nil
		h.irps = h.irps[1:]
		h.irpBytes -= len(req.Payload)
		h.irpMu.Unlock()
		h.dispatchIRP(req)
	}
}

// AddDrive registers a disk device for redirection.
func (h *Handler) AddDrive(deviceID uint32, name, localPath string, readOnly bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.devices[deviceID] = NewDiskDevice(deviceID, name, localPath, readOnly, h.log)
}

// Close releases what the drives hold: the local files the server left open.
// Motty: upstream closed only smartcard devices here, so files stayed open
// after a disconnect.
func (h *Handler) Close() {
	h.sendMu.Lock()
	h.sendClosed = true
	h.sendMu.Unlock()
	h.irpMu.Lock()
	h.closed = true
	h.irpReady.Broadcast()
	h.irpMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, dev := range h.devices {
		if d, ok := dev.(*DiskDevice); ok {
			d.Close()
		}
	}
}

// ProcessPDU dispatches an incoming RDPDR PDU based on the shared header.
func (h *Handler) ProcessPDU(data []byte) {
	if len(data) < 4 {
		h.log.LogAttrs(context.Background(), slog.LevelError, "PDU too short", slog.Int("len", len(data)))
		return
	}

	component := binary.LittleEndian.Uint16(data[0:2])
	packetID := binary.LittleEndian.Uint16(data[2:4])
	body := data[4:]

	switch component {
	case ComponentRDPDR:
		switch packetID {
		case PakIDServerAnnounce:
			h.handleServerAnnounce(body)
		case PakIDServerCoreCap:
			h.handleServerCoreCap(body)
		case PakIDClientIDConfirm:
			h.handleClientIDConfirm(body)
		case PakIDDeviceReply:
			h.handleDeviceReply(body)
		case PakIDDeviceIORequest:
			h.handleIORequest(body)
		case PakIDUserLoggedOn:
			h.handleUserLoggedOn()
		default:
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "unhandled packet ID",
				slog.Int("packetID", int(packetID)))
		}
	default:
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "unexpected component",
			slog.Int("component", int(component)))
	}
}

// handleServerAnnounce processes Server Announce Request and sends Client Announce Reply + Client Name.
func (h *Handler) handleServerAnnounce(body []byte) {
	if len(body) < 8 {
		h.log.LogAttrs(context.Background(), slog.LevelError, "Server Announce too short")
		return
	}

	serverVersionMajor := binary.LittleEndian.Uint16(body[0:2])
	serverVersionMinor := binary.LittleEndian.Uint16(body[2:4])
	h.clientID = binary.LittleEndian.Uint32(body[4:8])
	// Motty: the client version is the lower of the client's maximum and the
	// server's version, as FreeRDP does; MS-RDPEFS 2.2.1.1 says the server
	// may refuse a reply that announces a version it does not speak.
	h.clientVersionMajor = min(uint16(1), serverVersionMajor)
	h.clientVersionMinor = min(uint16(0x000D), serverVersionMinor)
	// Motty: a Server Announce starts a handshake, also when the server
	// runs it again in a session: its capability response and device list
	// go out once more, and only once. Whether the user is logged on stays.
	h.gotServerCap, h.gotIDConfirm, h.drivesAnnounced = false, false, false
	h.serverCapGenVer, h.serverIOCode1, h.serverHasDriveCap = 0, 0, false

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "Server Announce",
		slog.Int("versionMajor", int(serverVersionMajor)),
		slog.Int("versionMinor", int(serverVersionMinor)),
		slog.Int("clientVersionMajor", int(h.clientVersionMajor)),
		slog.Int("clientVersionMinor", int(h.clientVersionMinor)),
		slog.Int("clientID", int(h.clientID)))

	// Send Client Announce Reply
	reply := make([]byte, 12)
	binary.LittleEndian.PutUint16(reply[0:2], ComponentRDPDR)
	binary.LittleEndian.PutUint16(reply[2:4], PakIDClientIDConfirm)
	binary.LittleEndian.PutUint16(reply[4:6], h.clientVersionMajor)
	binary.LittleEndian.PutUint16(reply[6:8], h.clientVersionMinor)
	binary.LittleEndian.PutUint32(reply[8:12], h.clientID)

	if err := h.send(reply); err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "send announce reply failed",
			slog.Any("err", err))
		return
	}

	// Send Client Name Request (Unicode)
	h.sendClientName()
}

// sendClientName sends the DR_CORE_CLIENT_NAME_REQ PDU.
func (h *Handler) sendClientName() {
	nameUTF16 := encodeUTF16LE(h.computerName)
	// Add null terminator
	nameUTF16 = append(nameUTF16, 0, 0)

	// SharedHeader(4) + UnicodeFlag(4) + CodePage(4) + ComputerNameLen(4) + ComputerName(variable)
	pdu := make([]byte, 16+len(nameUTF16))
	binary.LittleEndian.PutUint16(pdu[0:2], ComponentRDPDR)
	binary.LittleEndian.PutUint16(pdu[2:4], PakIDClientNameReq)
	binary.LittleEndian.PutUint32(pdu[4:8], 1) // unicodeFlag = 1
	// codePage = 0 (offset 8, already zero)
	binary.LittleEndian.PutUint32(pdu[12:16], uint32(len(nameUTF16)))
	copy(pdu[16:], nameUTF16)

	if err := h.send(pdu); err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "send client name failed",
			slog.Any("err", err))
	}
}

// handleServerCoreCap processes Server Core Capability Request. The client
// answers it at once, without waiting for Server Client ID Confirm: Windows
// waits for that answer before it sends Client ID Confirm, so waiting for
// both would leave the handshake stuck. Motty: upstream sent the capability
// response only after both requests had arrived.
func (h *Handler) handleServerCoreCap(body []byte) {
	if len(body) < 4 {
		h.log.LogAttrs(context.Background(), slog.LevelError, "Server Core Caps too short")
		return
	}

	numCaps := binary.LittleEndian.Uint16(body[0:2])
	// padding at body[2:4]

	// Parse individual capability sets to extract versions
	off := 4
	h.serverHasDriveCap = false
	for i := 0; i < int(numCaps) && off+4 <= len(body); i++ {
		capType := binary.LittleEndian.Uint16(body[off : off+2])
		capLen := binary.LittleEndian.Uint16(body[off+2 : off+4])
		if capLen < 4 || off+int(capLen) > len(body) {
			break
		}
		var capVer uint32
		if capLen >= 8 {
			capVer = binary.LittleEndian.Uint32(body[off+4 : off+8])
		}
		switch capType {
		case CapGeneralType:
			h.serverCapGenVer = capVer
			// ioCode1 is at offset 20 within the general capability set
			if capLen >= 24 {
				h.serverIOCode1 = binary.LittleEndian.Uint32(body[off+20 : off+24])
			}
		case CapDriveType:
			h.serverHasDriveCap = true
		}
		h.log.LogAttrs(context.Background(), slog.LevelDebug, "server cap",
			slog.Int("type", int(capType)),
			slog.Int("len", int(capLen)),
			slog.Int("version", int(capVer)))
		off += int(capLen)
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "Server Core Caps",
		slog.Int("numCaps", int(numCaps)),
		slog.Int("generalVersion", int(h.serverCapGenVer)),
		slog.Bool("driveCap", h.serverHasDriveCap))

	h.gotServerCap = true
	h.sendCoreCapResponse()
	h.announceDrivesIfReady()
}

// sendCoreCapResponse sends DR_CORE_CAPABILITY_RSP with the General
// capability set and, when the server announced it and a drive is
// registered, the Drive capability set.
func (h *Handler) sendCoreCapResponse() {
	// General capability set: header(4) + version(4) + osType(4) + osVersion(4) +
	// protocolMajor(2) + protocolMinor(2) + ioCode1(4) + ioCode2(4) +
	// extendedPDU(4) + extraFlags1(4) + extraFlags2(4) + specialTypeDeviceCap(4) = 44 bytes
	const generalCapLen = 44
	const capSetLen = 8 // type(2) + length(2) + version(4)

	h.mu.Lock()
	hasDrives := len(h.devices) > 0
	h.mu.Unlock()
	driveCap := h.serverHasDriveCap && hasDrives

	numCaps := uint16(1) // General
	capsSize := generalCapLen
	if driveCap {
		numCaps++
		capsSize += capSetLen
	}
	pduLen := 4 + 4 + capsSize // header(4) + numCaps(2)+pad(2) + caps
	pdu := make([]byte, pduLen)

	binary.LittleEndian.PutUint16(pdu[0:2], ComponentRDPDR)
	binary.LittleEndian.PutUint16(pdu[2:4], PakIDClientCoreCap)
	binary.LittleEndian.PutUint16(pdu[4:6], numCaps)
	// pdu[6:8] = padding

	off := 8

	// General capability set
	binary.LittleEndian.PutUint16(pdu[off:off+2], CapGeneralType)
	binary.LittleEndian.PutUint16(pdu[off+2:off+4], generalCapLen)
	binary.LittleEndian.PutUint32(pdu[off+4:off+8], GeneralCapVersion2)
	// osType = 0, osVersion = 0 (off+8..off+16)
	binary.LittleEndian.PutUint16(pdu[off+16:off+18], h.clientVersionMajor)
	binary.LittleEndian.PutUint16(pdu[off+18:off+20], h.clientVersionMinor)
	ioCode1 := h.serverIOCode1 & 0x0000FFFF // negotiate: AND of client and server ioCode1
	binary.LittleEndian.PutUint32(pdu[off+20:off+24], ioCode1)
	// ioCode2 = 0 (off+24..off+28)
	binary.LittleEndian.PutUint32(pdu[off+28:off+32], 0x00000007) // extendedPDU: DEVICE_REMOVE | DISPLAY_NAME | USER_LOGGEDON
	binary.LittleEndian.PutUint32(pdu[off+32:off+36], 0x00000001) // extraFlags1: ENABLE_ASYNCIO
	// extraFlags2 = 0 (off+36..off+40)
	// specialTypeDeviceCap = 0: no smartcards (MS-RDPEFS 2.2.2.7.1)
	off += generalCapLen

	if driveCap {
		// Drive capability set
		binary.LittleEndian.PutUint16(pdu[off:off+2], CapDriveType)
		binary.LittleEndian.PutUint16(pdu[off+2:off+4], capSetLen)
		binary.LittleEndian.PutUint32(pdu[off+4:off+8], GeneralCapVersion2)
	}
	if err := h.send(pdu); err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "send core cap response failed",
			slog.Any("err", err))
	}
}

// handleClientIDConfirm processes Server Client ID Confirm.
func (h *Handler) handleClientIDConfirm(body []byte) {
	if len(body) < 8 {
		h.log.LogAttrs(context.Background(), slog.LevelError, "Client ID Confirm too short")
		return
	}

	versionMajor := binary.LittleEndian.Uint16(body[0:2])
	versionMinor := binary.LittleEndian.Uint16(body[2:4])
	h.clientID = binary.LittleEndian.Uint32(body[4:8])
	if versionMajor != h.clientVersionMajor || versionMinor != h.clientVersionMinor {
		// Motty: as FreeRDP, follow the version the server confirmed.
		h.clientVersionMajor, h.clientVersionMinor = versionMajor, versionMinor
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "Client ID Confirm",
		slog.Int("clientID", int(h.clientID)),
		slog.Int("versionMajor", int(versionMajor)),
		slog.Int("versionMinor", int(versionMinor)))

	h.gotIDConfirm = true
	h.announceDrivesIfReady()
}

// announceDrivesIfReady sends the device list when Server Core Capability
// Request and Server Client ID Confirm have both arrived and either Server
// User Logged On has been seen (or the handshake runs again in a logged-on
// session) or the server speaks RDP 5.1 (minor 0x0005), which sends no User
// Logged On. An empty list is never sent (MS-RDPEFS 2.2.1.3, as FreeRDP).
func (h *Handler) announceDrivesIfReady() {
	if h.drivesAnnounced || !h.gotServerCap || !h.gotIDConfirm {
		return
	}
	if !h.userLoggedOn && h.clientVersionMinor != 0x0005 {
		return
	}
	h.drivesAnnounced = true
	h.sendDeviceList()
}

// handleUserLoggedOn processes Server User Logged On and announces disk
// devices. Windows may send it before Server Core Capability Request when it
// runs the handshake again after logon; the drives are then announced once
// the capability request arrives.
func (h *Handler) handleUserLoggedOn() {
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "user logged on, announcing drives")
	h.userLoggedOn = true
	if !h.gotServerCap || h.drivesAnnounced {
		return
	}
	h.drivesAnnounced = true
	h.sendDeviceList()
}

// sendDeviceList sends DR_CORE_DEVICELIST_ANNOUNCE_REQ for every registered
// drive (post User Logged On, MS-RDPEFS 3.2.5.1.4). With no devices there is
// nothing to announce and no PDU goes out, as FreeRDP does.
func (h *Handler) sendDeviceList() {
	h.mu.Lock()
	defer h.mu.Unlock()

	type devEntry struct {
		devType uint32
		id      uint32
		dosName string
		devData []byte
	}

	var entries []devEntry
	// Motty: in device ID order. The first device keeps its short name.
	// A folder such as D資料 can otherwise hide drive D on older servers.
	used := make(map[string]bool, len(h.devices))
	for _, id := range slices.Sorted(maps.Keys(h.devices)) {
		dev := h.devices[id]
		name := dev.Name()
		base := preferredDosName(name)
		short := base
		for n := 1; used[strings.ToUpper(short)]; n++ {
			// Even a 32-bit device number fits in seven base-36 digits.
			suffix := strconv.FormatUint(uint64(n), 36)
			if len(suffix) < 7 {
				suffix = "-" + suffix
			}
			short = base[:min(len(base), 7-len(suffix))] + suffix
		}
		used[strings.ToUpper(short)] = true
		entries = append(entries, devEntry{devType: dev.Type(), id: dev.ID(), dosName: short, devData: driveDeviceData(name)})
	}
	if len(entries) == 0 {
		return
	}

	// header(4) + deviceCount(4) + per-device(20 + devDataLen)
	numDevices := uint32(len(entries))
	totalLen := 8
	for _, e := range entries {
		totalLen += 20 + len(e.devData)
	}
	pdu := make([]byte, totalLen)
	binary.LittleEndian.PutUint16(pdu[0:2], ComponentRDPDR)
	binary.LittleEndian.PutUint16(pdu[2:4], PakIDDeviceListAnnounce)
	binary.LittleEndian.PutUint32(pdu[4:8], numDevices)

	off := 8
	for _, e := range entries {
		binary.LittleEndian.PutUint32(pdu[off:off+4], e.devType)
		binary.LittleEndian.PutUint32(pdu[off+4:off+8], e.id)
		copy(pdu[off+8:off+16], e.dosName)
		binary.LittleEndian.PutUint32(pdu[off+16:off+20], uint32(len(e.devData)))
		copy(pdu[off+20:], e.devData)
		off += 20 + len(e.devData)
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "device list PDU",
		slog.String("hex", fmt.Sprintf("%x", pdu)))

	if err := h.send(pdu); err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "send device list failed",
			slog.Any("err", err))
	}

	h.log.LogAttrs(context.Background(), slog.LevelInfo, "device list announced",
		slog.Int("devices", int(numDevices)))
}

// preferredDosName is the text of a drive's PreferredDosName (MS-RDPEFS 2.2.1.3):
// up to 7 ASCII characters followed by a NUL. Windows takes the full drive
// name from DeviceData instead; a server that names the drive from this field
// alone (xrdp, or Windows without Drive capability version 2) shows it. The
// name is the drive's leading ASCII letters, digits, spaces, '_', '-' and '.',
// avoiding the characters the field forbids, and "motty" when there are none.
// Motty: upstream kept the first 7 bytes, which could be non-ASCII or a
// character Windows refuses, making it refuse the drive.
func preferredDosName(name string) string {
	n := 0
	for _, r := range name {
		allowed := r == ' ' || r == '_' || r == '-' || r == '.' ||
			(r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
		if !allowed {
			break
		}
		n++
		if n == 7 {
			break
		}
	}
	if n == 0 {
		return "motty"
	}
	return name[:n]
}

// driveDeviceData is the DeviceData of a filesystem device (MS-RDPEFS
// 2.2.3.1): the drive's full name followed by a NUL. Windows reads the field
// as 8-bit characters, not as the UTF-16 the specification says — a UTF-16
// name shows as its first letter — and shows the UTF-8 bytes of the name in
// full, as FreeRDP and the reference client do. Windows refuses a drive whose
// name holds '<', '>', '"', '/', '\', '|', a NUL, or a colon before the end;
// those become '_'. Motty: upstream sent ASCII only and the workbench
// replaced a non-ASCII directory name with "motty"; the full name now goes as
// UTF-8.
func driveDeviceData(name string) []byte {
	data := make([]byte, 0, len(name)+1)
	for i, r := range name {
		switch r {
		case '<', '>', '"', '/', '\\', '|', 0:
			r = '_'
		case ':':
			// A colon is allowed only at the end, and a name of just ":" is
			// refused by Windows.
			if i+utf8.RuneLen(r) != len(name) || len(name) == 1 {
				r = '_'
			}
		}
		data = utf8.AppendRune(data, r)
	}
	return append(data, 0)
}

// handleDeviceReply processes Server Device Announce Response.
func (h *Handler) handleDeviceReply(body []byte) {
	if len(body) < 8 {
		return
	}
	deviceID := binary.LittleEndian.Uint32(body[0:4])
	resultCode := binary.LittleEndian.Uint32(body[4:8])

	if resultCode == StatusSuccess {
		h.log.LogAttrs(context.Background(), slog.LevelInfo, "device accepted",
			slog.Int("deviceID", int(deviceID)))
	} else {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "device rejected",
			slog.Int("deviceID", int(deviceID)),
			slog.String("status", fmt.Sprintf("0x%08X", resultCode)))
	}
}

// handleIORequest parses DR_DEVICE_IOREQUEST and dispatches to the appropriate device.
func (h *Handler) handleIORequest(body []byte) {
	if len(body) < 20 {
		h.log.LogAttrs(context.Background(), slog.LevelError, "IO request too short")
		return
	}

	req := &IORequest{
		DeviceID:     binary.LittleEndian.Uint32(body[0:4]),
		FileID:       binary.LittleEndian.Uint32(body[4:8]),
		CompletionID: binary.LittleEndian.Uint32(body[8:12]),
		MajorFn:      binary.LittleEndian.Uint32(body[12:16]),
		MinorFn:      binary.LittleEndian.Uint32(body[16:20]),
		Payload:      body[20:],
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "IO request",
		slog.Int("deviceID", int(req.DeviceID)),
		slog.Int("fileID", int(req.FileID)),
		slog.Int("completionID", int(req.CompletionID)),
		slog.String("majorFn", irpMajorName(req.MajorFn)),
		slog.Int("minorFn", int(req.MinorFn)),
		slog.Int("payloadLen", len(req.Payload)))

	// The payload may share the caller's receive buffer; the queued request
	// keeps a copy of its own.
	req.Payload = append([]byte(nil), req.Payload...)
	h.irpMu.Lock()
	if h.closed {
		h.irpMu.Unlock()
		return
	}
	if h.irpBytes+len(req.Payload) > maxQueuedIRPBytes || len(h.irps) >= maxQueuedIRPs {
		h.irpMu.Unlock()
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "IO request queue full")
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInsufficientResources, emptyResponse(req.MajorFn))
		return
	}
	h.irps = append(h.irps, req)
	h.irpBytes += len(req.Payload)
	h.irpReady.Signal()
	h.irpMu.Unlock()
}

// dispatchIRP hands an I/O request to its device.
func (h *Handler) dispatchIRP(req *IORequest) {
	h.mu.Lock()
	dev, ok := h.devices[req.DeviceID]
	h.mu.Unlock()

	if !ok {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "IO request for unknown device",
			slog.Int("deviceID", int(req.DeviceID)))
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNoSuchFile, emptyResponse(req.MajorFn))
		return
	}

	dev.HandleIRP(h, req)
}

// sendIOCompletion sends a DR_DEVICE_IOCOMPLETION PDU.
// Safe to call from multiple goroutines.
func (h *Handler) sendIOCompletion(deviceID, completionID, ioStatus uint32, outputData []byte) {
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "IO completion",
		slog.Int("deviceID", int(deviceID)),
		slog.Int("completionID", int(completionID)),
		slog.String("ioStatus", fmt.Sprintf("0x%08X", ioStatus)),
		slog.Int("outputLen", len(outputData)))
	const hdr = 16 // shared header(4) + deviceID(4) + completionID(4) + ioStatus(4)
	need := hdr + len(outputData)
	pdu := make([]byte, need)
	binary.LittleEndian.PutUint16(pdu[0:2], ComponentRDPDR)
	binary.LittleEndian.PutUint16(pdu[2:4], PakIDDeviceIOCompletion)
	binary.LittleEndian.PutUint32(pdu[4:8], deviceID)
	binary.LittleEndian.PutUint32(pdu[8:12], completionID)
	binary.LittleEndian.PutUint32(pdu[12:16], ioStatus)
	if len(outputData) > 0 {
		copy(pdu[hdr:], outputData)
	}
	if err := h.send(pdu); err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "send IO completion failed",
			slog.Any("err", err))
	}
}

// irpMajorName returns a human-readable name for an IRP major function code.
func irpMajorName(fn uint32) string {
	switch fn {
	case IrpCreate:
		return "CREATE"
	case IrpClose:
		return "CLOSE"
	case IrpRead:
		return "READ"
	case IrpWrite:
		return "WRITE"
	case IrpDeviceControl:
		return "DEVICE_CONTROL"
	case IrpQueryVolume:
		return "QUERY_VOLUME"
	case IrpSetVolume:
		return "SET_VOLUME"
	case IrpQueryInfo:
		return "QUERY_INFO"
	case IrpSetInfo:
		return "SET_INFO"
	case IrpDirControl:
		return "DIRECTORY_CONTROL"
	case IrpLockControl:
		return "LOCK_CONTROL"
	default:
		return fmt.Sprintf("0x%X", fn)
	}
}

// encodeUTF16LE encodes a Go string as UTF-16LE bytes (no BOM, no null terminator).
func encodeUTF16LE(s string) []byte {
	runes := utf16.Encode([]rune(s))
	buf := make([]byte, len(runes)*2)
	for i, r := range runes {
		binary.LittleEndian.PutUint16(buf[i*2:], r)
	}
	return buf
}

// decodeUTF16LE decodes UTF-16LE bytes to a Go string, stripping any null terminator.
func decodeUTF16LE(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	n := len(b) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	// Strip trailing null
	for len(u16) > 0 && u16[len(u16)-1] == 0 {
		u16 = u16[:len(u16)-1]
	}
	return string(utf16.Decode(u16))
}

// EncodeSharedHeader writes a 4-byte RDPDR shared header.
func EncodeSharedHeader(component, packetID uint16) []byte {
	var buf [4]byte
	binary.LittleEndian.PutUint16(buf[0:2], component)
	binary.LittleEndian.PutUint16(buf[2:4], packetID)
	return buf[:]
}
