//go:build windows

package remotestats

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modDXGI                 = windows.NewLazySystemDLL("dxgi.dll")
	procCreateDXGIFactory1  = modDXGI.NewProc("CreateDXGIFactory1")
	iidIDXGIFactory1Windows = windowsGUID{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
)

type windowsGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// dxgiAdapterDesc1 mirrors DXGI_ADAPTER_DESC1.
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuid           struct {
		LowPart  uint32
		HighPart int32
	}
	Flags uint32
}

const (
	dxgiSlotRelease         = 2
	dxgiSlotGetDesc1        = 10
	dxgiSlotEnumAdapters1   = 12
	dxgiAdapterFlagSoftware = 2
)

func dxgiHRESULTFailed(result uintptr) bool {
	return int32(uint32(result)) < 0
}

func comCall(object unsafe.Pointer, slot uintptr, args ...uintptr) (uintptr, uintptr, error) {
	table := *(*unsafe.Pointer)(object)
	method := *(*uintptr)(unsafe.Add(table, slot*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, uintptr(object))
	callArgs = append(callArgs, args...)
	return syscall.SyscallN(method, callArgs...)
}

func comRelease(object unsafe.Pointer) {
	if object != nil {
		_, _, _ = comCall(object, dxgiSlotRelease)
	}
}

// dxgiAdapters lists the hardware adapters DXGI exposes, in DXGI order. Software
// adapters (WARP and the basic render driver) are skipped, as the PowerShell
// probe skipped them.
func dxgiAdapters() []dxgiAdapter {
	if procCreateDXGIFactory1.Find() != nil {
		return nil
	}
	var factory unsafe.Pointer
	status, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1Windows)), uintptr(unsafe.Pointer(&factory)))
	if dxgiHRESULTFailed(status) || factory == nil {
		return nil
	}
	defer comRelease(factory)
	var adapters []dxgiAdapter
	for index := uintptr(0); index < 16; index++ {
		var adapter unsafe.Pointer
		status, _, _ = comCall(factory, dxgiSlotEnumAdapters1, index, uintptr(unsafe.Pointer(&adapter)))
		if dxgiHRESULTFailed(status) || adapter == nil {
			break
		}
		var desc dxgiAdapterDesc1
		status, _, _ = comCall(adapter, dxgiSlotGetDesc1, uintptr(unsafe.Pointer(&desc)))
		if !dxgiHRESULTFailed(status) && desc.Flags&dxgiAdapterFlagSoftware == 0 {
			adapters = append(adapters, dxgiAdapter{
				name:      windows.UTF16ToString(desc.Description[:]),
				luidHigh:  uint32(desc.AdapterLuid.HighPart),
				luidLow:   desc.AdapterLuid.LowPart,
				deviceKey: fmt.Sprintf("PCI\\VEN_%04X&DEV_%04X&SUBSYS_%08X&REV_%02X", desc.VendorID, desc.DeviceID, desc.SubSysID, desc.Revision),
			})
		}
		comRelease(adapter)
	}
	return adapters
}

func (c *windowsNativeCollector) gpus() []windowsNativeGPU {
	var dedicated, shared, engine []pdhReading
	if c.gpuDedicated != 0 && c.gpuShared != 0 {
		dedicated = pdhCounterArray(c.gpuDedicated)
		shared = pdhCounterArray(c.gpuShared)
	}
	if c.gpuEngine != 0 {
		engine = pdhCounterArray(c.gpuEngine)
	}
	return windowsGPURows(dxgiAdapters(), windowsDisplayAdapters(), dedicated, shared, engine)
}
