//go:build linux || windows

package wol

import "encoding/binary"

// networkOrder is an adapter index as IP_UNICAST_IF takes it, high byte first.
func networkOrder(adapter int) int {
	return int(int32(binary.NativeEndian.Uint32(binary.BigEndian.AppendUint32(nil, uint32(adapter)))))
}
