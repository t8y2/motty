//go:build windows

package remotestats

import "golang.org/x/sys/windows"

var (
	guidDisplayClass                = windows.GUID{Data1: 0x4d36e968, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
	devPropKeyDisplayDriverProvider = windows.DEVPROPKEY{
		FmtID: windows.DEVPROPGUID(windows.GUID{Data1: 0xa45c254e, Data2: 0xdf1c, Data3: 0x4efd, Data4: [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}),
		PID:   10,
	}
)

// windowsDisplayAdapters lists the present display-class devices, the same
// adapters Win32_VideoController returns. The PowerShell probe adds any that
// DXGI did not report through its GPU counters, which covers adapters without
// WDDM performance counters and the basic display adapters of a VM.
func windowsDisplayAdapters() []windowsDisplayAdapter {
	set, err := windows.SetupDiGetClassDevsEx(&guidDisplayClass, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil
	}
	defer set.Close()
	var adapters []windowsDisplayAdapter
	for index := 0; ; index++ {
		info, err := windows.SetupDiEnumDeviceInfo(set, index)
		if err != nil {
			break
		}
		adapter := windowsDisplayAdapter{}
		if value, err := set.DeviceRegistryProperty(info, windows.SPDRP_DEVICEDESC); err == nil {
			if text, ok := value.(string); ok {
				adapter.name = text
			}
		}
		if value, err := set.DeviceRegistryProperty(info, windows.SPDRP_HARDWAREID); err == nil {
			if ids, ok := value.([]string); ok && len(ids) > 0 {
				adapter.hardwareID = ids[0]
			}
		}
		if value, err := windows.SetupDiGetDeviceProperty(set, info, &devPropKeyDisplayDriverProvider); err == nil {
			if text, ok := value.(string); ok {
				adapter.vendor = text
			}
		}
		if adapter.vendor == "" {
			if value, err := set.DeviceRegistryProperty(info, windows.SPDRP_MFG); err == nil {
				if text, ok := value.(string); ok {
					adapter.vendor = text
				}
			}
		}
		adapters = append(adapters, adapter)
	}
	return adapters
}
