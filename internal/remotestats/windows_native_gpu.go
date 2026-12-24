package remotestats

import (
	"fmt"
	"math"
	"strings"
)

func dxgiAdapterLuid(high, low uint32) string {
	return fmt.Sprintf("luid_0x%08X_0x%08X", high, low)
}

func rateToBytes(value float64) (uint64, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > float64(uint64(1)<<62) {
		return 0, false
	}
	return uint64(value), true
}

// windowsGPURows joins DXGI's hardware adapters with the WDDM performance
// counters by adapter LUID. Memory usage sums the dedicated and shared figures
// for every physical segment of an adapter; utilization takes the busiest
// engine per adapter. Display-class devices that DXGI did not report through
// its counters are appended as controllers, matching the PowerShell probe's
// Win32_VideoController fallback.
func windowsGPURows(devices []dxgiAdapter, controllers []windowsDisplayAdapter, dedicated, shared, engine []pdhReading) []windowsNativeGPU {
	memory := make(map[string]uint64)
	if len(dedicated) > 0 && len(shared) > 0 {
		sharedByName := make(map[string]pdhReading, len(shared))
		for _, item := range shared {
			sharedByName[item.Name] = item
		}
		for _, item := range dedicated {
			if !item.Valid {
				continue
			}
			luid, ok := parseGPUAdapterMemoryInstance(item.Name)
			if !ok {
				continue
			}
			other, ok := sharedByName[item.Name]
			if !ok || !other.Valid {
				continue
			}
			dedicatedBytes, dedicatedOK := rateToBytes(item.Value)
			sharedBytes, sharedOK := rateToBytes(other.Value)
			if !dedicatedOK || !sharedOK {
				continue
			}
			total := dedicatedBytes + sharedBytes
			if total < dedicatedBytes {
				continue
			}
			current := memory[luid]
			if math.MaxUint64-current < total {
				continue
			}
			memory[luid] = current + total
		}
	}
	usage := make(map[string]float64)
	if len(engine) > 0 {
		engines := make(map[string]float64)
		for _, item := range engine {
			if !item.Valid || math.IsNaN(item.Value) || math.IsInf(item.Value, 0) || item.Value < 0 {
				continue
			}
			luid, phys, eng, ok := parseGPUEngineInstance(item.Name)
			if !ok {
				continue
			}
			key := luid + "|" + phys + "|" + eng
			if _, exists := engines[key]; !exists && len(engines) >= 4096 {
				continue
			}
			engines[key] += item.Value
		}
		for key, sum := range engines {
			luid := key[:strings.IndexByte(key, '|')]
			if current, exists := usage[luid]; !exists || sum > current {
				usage[luid] = sum
			}
		}
		for luid, value := range usage {
			if value > 100 {
				value = 100
			}
			if value < 0 || math.IsNaN(value) {
				value = 0
			}
			usage[luid] = value
		}
	}
	rows := []windowsNativeGPU{}
	matched := make(map[string]int)
	for _, device := range devices {
		luid := dxgiAdapterLuid(device.luidHigh, device.luidLow)
		util, hasUtil := usage[luid]
		used, hasMemory := memory[luid]
		if !hasUtil && !hasMemory {
			continue
		}
		if len(rows) >= MaxGPUs {
			break
		}
		row := windowsNativeGPU{Index: len(rows), Name: device.name}
		if hasUtil {
			value := util
			row.Util = &value
		}
		if hasMemory {
			value := used
			row.Memory = &value
		}
		rows = append(rows, row)
		matched[device.deviceKey]++
	}
	for _, controller := range controllers {
		if matched[controller.hardwareID] > 0 {
			matched[controller.hardwareID]--
			continue
		}
		if controller.name == "" {
			continue
		}
		if len(rows) >= MaxGPUs {
			break
		}
		rows = append(rows, windowsNativeGPU{Index: len(rows), Name: controller.name, Vendor: controller.vendor})
	}
	return rows
}
