package rdp

import (
	"encoding/binary"
	"time"

	"golang.org/x/sys/windows"
)

func socketRTT(fd uintptr) time.Duration {
	const sioTCPInfo = windows.IOC_INOUT | windows.IOC_VENDOR | 39
	var version [4]byte
	var info [88]byte // TCP_INFO_v0, mstcpip.h
	var size uint32
	err := windows.WSAIoctl(windows.Handle(fd), sioTCPInfo, &version[0], uint32(len(version)), &info[0], uint32(len(info)), &size, nil, 0)
	if err != nil || size < 24 {
		return 0
	}
	return time.Duration(binary.LittleEndian.Uint32(info[20:24])) * time.Microsecond // RttUs
}
