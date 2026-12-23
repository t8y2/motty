//go:build windows

package remotestats

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processAllGroups      = 0xFFFF
	relationProcessorCore = 0
)

var (
	modKernel32                          = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx             = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64                   = modKernel32.NewProc("GetTickCount64")
	procGetActiveProcessorCount          = modKernel32.NewProc("GetActiveProcessorCount")
	procGetLogicalProcessorInformationEx = modKernel32.NewProc("GetLogicalProcessorInformationEx")
)

// localWindowsRunner keeps a local Windows terminal's monitor in this process
// instead of starting PowerShell. The remote script travels as an encoded,
// compressed command that enterprise EDR/AMSI products flag as fileless code,
// and its GPU probe compiles C# with Add-Type at runtime; an in-process
// collector using Windows APIs has neither signature. Remote Windows hosts
// still use the script because there is no Motty process there to run in.
func localWindowsRunner(runner Runner, seconds int, metrics Metrics) (Runner, bool) {
	if _, ok := runner.(Local); !ok {
		return nil, false
	}
	return &windowsNativeRunner{interval: time.Duration(seconds) * time.Second, metrics: metrics}, true
}

type windowsNativeRunner struct {
	interval time.Duration
	metrics  Metrics
}

// StreamCommand samples this computer in process and hands the worker the same
// protocol line the remote Windows script emits. The command argument is not
// run.
func (runner *windowsNativeRunner) StreamCommand(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	collector := newWindowsNativeCollector(runner.metrics)
	defer collector.close()
	// Performance-counter rates need two collections. Prime them before the
	// first reading rather than showing a zero on every start.
	collector.collect()
	warmup := runner.interval
	if warmup > 500*time.Millisecond {
		warmup = 500 * time.Millisecond
	}
	if !waitWindowsNative(ctx, warmup) {
		return ctx.Err()
	}
	for {
		payload := collector.sample()
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		out := make([]byte, 0, len(data)+20)
		out = append(out, "gop-stats-win-v1 "...)
		out = append(out, data...)
		out = append(out, '\n')
		if !line(out) {
			return nil
		}
		if !waitWindowsNative(ctx, runner.interval) {
			return ctx.Err()
		}
	}
}

func waitWindowsNative(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type windowsNativePayload struct {
	CPU              *float64            `json:"cpu"`
	Total            uint64              `json:"total"`
	Free             uint64              `json:"free"`
	Uptime           float64             `json:"uptime"`
	Cores            []windowsNativeCore `json:"cores"`
	Net              []windowsNativeNet  `json:"net"`
	NetworkAvailable bool                `json:"networkAvailable"`
	Meta             windowsNativeMeta   `json:"meta"`
	GPUs             []windowsNativeGPU  `json:"gpus"`
}

type windowsNativeCore struct {
	ID      string  `json:"id"`
	Percent float64 `json:"percent"`
}

type windowsNativeNet struct {
	Name string   `json:"name"`
	RX   uint64   `json:"rx"`
	TX   uint64   `json:"tx"`
	Addr []string `json:"addr,omitempty"`
}

type windowsNativeDisk struct {
	Path  string `json:"path"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
	Read  uint64 `json:"read,omitempty"`
	Write uint64 `json:"write,omitempty"`
	IO    bool   `json:"io,omitempty"`
}

type windowsNativeMeta struct {
	Count       int                 `json:"count"`
	Physical    int                 `json:"physical"`
	Kernel      string              `json:"kernel"`
	Disks       []windowsNativeDisk `json:"disks"`
	PrimaryDisk string              `json:"primaryDisk"`
}

type windowsNativeCollector struct {
	metrics      Metrics
	pdh          *pdhQuery
	cpu          uintptr
	cpuFallback  uintptr
	netRX        uintptr
	netTX        uintptr
	diskRead     uintptr
	diskWrite    uintptr
	gpuDedicated uintptr
	gpuShared    uintptr
	gpuEngine    uintptr
}

func newWindowsNativeCollector(metrics Metrics) *windowsNativeCollector {
	c := &windowsNativeCollector{metrics: metrics, pdh: openPDHQuery()}
	if c.pdh == nil {
		return c
	}
	if metrics&CPU != 0 {
		c.cpu = c.pdh.addCounter(`\Processor Information(*)\% Processor Time`)
		c.cpuFallback = c.pdh.addCounter(`\Processor(*)\% Processor Time`)
	}
	if metrics&NetworkIO != 0 {
		c.netRX = c.pdh.addCounter(`\Network Interface(*)\Bytes Received/sec`)
		c.netTX = c.pdh.addCounter(`\Network Interface(*)\Bytes Sent/sec`)
	}
	if metrics&Disks != 0 {
		c.diskRead = c.pdh.addCounter(`\LogicalDisk(*)\Disk Read Bytes/sec`)
		c.diskWrite = c.pdh.addCounter(`\LogicalDisk(*)\Disk Write Bytes/sec`)
	}
	if metrics&GPUs != 0 {
		c.gpuDedicated = c.pdh.addCounter(`\GPU Adapter Memory(*)\Dedicated Usage`)
		c.gpuShared = c.pdh.addCounter(`\GPU Adapter Memory(*)\Shared Usage`)
		c.gpuEngine = c.pdh.addCounter(`\GPU Engine(*)\Utilization Percentage`)
	}
	return c
}

func (c *windowsNativeCollector) close() {
	if c.pdh != nil {
		c.pdh.close()
	}
}

func (c *windowsNativeCollector) collect() {
	if c.pdh != nil {
		c.pdh.collect()
	}
}

func (c *windowsNativeCollector) sample() windowsNativePayload {
	payload := windowsNativePayload{
		Cores: []windowsNativeCore{},
		Net:   []windowsNativeNet{},
		GPUs:  []windowsNativeGPU{},
		Meta: windowsNativeMeta{
			Kernel:      windowsKernelVersion(),
			PrimaryDisk: windowsPrimaryDisk(),
			Disks:       []windowsNativeDisk{},
		},
	}
	var memory windowsMemoryStatus
	memory.Length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memory))); ok != 0 {
		payload.Total = memory.TotalPhys
		payload.Free = memory.AvailPhys
	}
	if ticks, _, _ := procGetTickCount64.Call(); ticks != 0 {
		payload.Uptime = float64(ticks) / 1000
	}
	c.collect()
	if c.metrics&CPU != 0 {
		c.fillCPU(&payload)
		payload.Meta.Count = windowsLogicalProcessorCount()
		payload.Meta.Physical = windowsPhysicalCoreCount()
	}
	if c.metrics&NetworkIO != 0 {
		payload.Net, payload.NetworkAvailable = c.network()
	}
	if c.metrics&Disks != 0 {
		payload.Meta.Disks = c.disks()
	}
	if c.metrics&GPUs != 0 {
		payload.GPUs = c.gpus()
	}
	return payload
}

type windowsMemoryStatus struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func (c *windowsNativeCollector) fillCPU(payload *windowsNativePayload) {
	items := pdhCounterArray(c.cpu)
	if !hasWindowsCPUReading(items) {
		items = pdhCounterArray(c.cpuFallback)
	}
	cores := []windowsNativeCore{}
	for _, item := range items {
		if item.Name == "_Total" {
			if item.Valid && validPercent(item.Value) {
				value := item.Value
				payload.CPU = &value
			}
			continue
		}
		if !validCoreID(item.Name) {
			continue
		}
		if len(cores) < 256 && item.Valid && validPercent(item.Value) {
			cores = append(cores, windowsNativeCore{ID: item.Name, Percent: item.Value})
		}
	}
	if len(cores) > 0 {
		payload.Cores = cores
	}
}

func hasWindowsCPUReading(items []pdhReading) bool {
	for _, item := range items {
		if (item.Name == "_Total" || validCoreID(item.Name)) && item.Valid && validPercent(item.Value) {
			return true
		}
	}
	return false
}

type windowsRateReading struct {
	value float64
	valid bool
}

func (c *windowsNativeCollector) network() ([]windowsNativeNet, bool) {
	addresses := windowsAdapterAddresses()
	tx := make(map[string]windowsRateReading)
	for _, item := range pdhCounterArray(c.netTX) {
		tx[item.Name] = windowsRateReading{value: item.Value, valid: item.Valid}
	}
	rows := []windowsNativeNet{}
	ok := true
	processed := 0
	for _, item := range pdhCounterArray(c.netRX) {
		if processed >= 16 {
			break
		}
		processed++
		if strings.Contains(strings.ToLower(item.Name), "loopback") {
			continue
		}
		if !item.Valid {
			ok = false
			continue
		}
		peer, found := tx[item.Name]
		if !found || !peer.valid {
			ok = false
			continue
		}
		rx, rxOK := rateToBytes(item.Value)
		txBytes, txOK := rateToBytes(peer.value)
		if !rxOK || !txOK {
			ok = false
			continue
		}
		entry := windowsNativeNet{Name: clipRunes(item.Name, 64), RX: rx, TX: txBytes}
		if list, exists := addresses[foldAdapterName(item.Name)]; exists {
			entry.Addr = list
		}
		rows = append(rows, entry)
	}
	if len(rows) == 0 {
		ok = false
	}
	return rows, ok
}

func windowsAdapterAddresses() map[string][]string {
	const flags = windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	size := uint32(16 << 10)
	for attempt := 0; attempt < 3; attempt++ {
		words := make([]uint64, (int(size)+7)/8)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&words[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			continue
		}
		if err != nil {
			return nil
		}
		folded := make(map[string][]string)
		for adapter := first; adapter != nil; adapter = adapter.Next {
			list := make([]string, 0, 4)
			for unicast := adapter.FirstUnicastAddress; unicast != nil; unicast = unicast.Next {
				ip := unicast.Address.IP()
				if ip == nil {
					continue
				}
				text := ip.String()
				if text == "" || len(text) > 64 {
					continue
				}
				list = append(list, text)
				if len(list) == 4 {
					break
				}
			}
			if len(list) == 0 {
				continue
			}
			for _, raw := range []string{windows.UTF16PtrToString(adapter.Description), windows.UTF16PtrToString(adapter.FriendlyName)} {
				if raw == "" {
					continue
				}
				key := foldAdapterName(raw)
				if _, exists := folded[key]; !exists {
					folded[key] = list
				}
			}
		}
		return folded
	}
	return nil
}

func (c *windowsNativeCollector) disks() []windowsNativeDisk {
	readRates := make(map[string]uint64)
	for _, item := range pdhCounterArray(c.diskRead) {
		if item.Name == "_Total" || !item.Valid {
			continue
		}
		if value, ok := rateToBytes(item.Value); ok {
			readRates[item.Name] = value
		}
	}
	writeRates := make(map[string]uint64)
	for _, item := range pdhCounterArray(c.diskWrite) {
		if item.Name == "_Total" || !item.Valid {
			continue
		}
		if value, ok := rateToBytes(item.Value); ok {
			writeRates[item.Name] = value
		}
	}
	rows := []windowsNativeDisk{}
	for _, root := range windowsDriveRoots() {
		if len(rows) >= 32 {
			break
		}
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil || windows.GetDriveType(rootPtr) != windows.DRIVE_FIXED {
			continue
		}
		var freeBytes, totalBytes, totalFree uint64
		if err := windows.GetDiskFreeSpaceEx(rootPtr, &freeBytes, &totalBytes, &totalFree); err != nil || totalBytes == 0 || freeBytes > totalBytes {
			continue
		}
		entry := windowsNativeDisk{Path: root, Total: totalBytes, Free: freeBytes}
		id := strings.TrimSuffix(root, `\`)
		if read, ok := readRates[id]; ok {
			if write, ok := writeRates[id]; ok {
				entry.Read = read
				entry.Write = write
				entry.IO = true
			}
		}
		rows = append(rows, entry)
	}
	return rows
}

func windowsDriveRoots() []string {
	size, _ := windows.GetLogicalDriveStrings(0, nil)
	if size == 0 {
		size = 105
	}
	buffer := make([]uint16, int(size)+1)
	n, err := windows.GetLogicalDriveStrings(uint32(len(buffer)), &buffer[0])
	if err != nil && n == 0 {
		return nil
	}
	if int(n) >= len(buffer) {
		buffer = make([]uint16, int(n)+1)
		n, err = windows.GetLogicalDriveStrings(uint32(len(buffer)), &buffer[0])
		if err != nil && n == 0 {
			return nil
		}
	}
	var roots []string
	for pos := 0; pos < len(buffer); {
		end := pos
		for end < len(buffer) && buffer[end] != 0 {
			end++
		}
		if end == pos {
			break
		}
		roots = append(roots, windows.UTF16ToString(buffer[pos:end]))
		pos = end + 1
	}
	return roots
}

func windowsLogicalProcessorCount() int {
	if procGetActiveProcessorCount.Find() == nil {
		if count, _, _ := procGetActiveProcessorCount.Call(processAllGroups); count > 0 && count <= 1<<20 {
			return int(count)
		}
	}
	return runtime.NumCPU()
}

func windowsPhysicalCoreCount() int {
	if procGetLogicalProcessorInformationEx.Find() != nil {
		return 0
	}
	var length uint32
	ok, _, _ := procGetLogicalProcessorInformationEx.Call(relationProcessorCore, 0, uintptr(unsafe.Pointer(&length)))
	if ok != 0 || length == 0 {
		return 0
	}
	for attempt := 0; attempt < 2; attempt++ {
		buffer := make([]byte, length)
		ok, _, _ = procGetLogicalProcessorInformationEx.Call(relationProcessorCore, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&length)))
		if ok == 0 {
			continue
		}
		cores := 0
		for offset := 0; offset+8 <= len(buffer); {
			relationship := binary.LittleEndian.Uint32(buffer[offset:])
			entrySize := int(binary.LittleEndian.Uint32(buffer[offset+4:]))
			if entrySize < 8 || offset+entrySize > len(buffer) {
				break
			}
			if relationship == relationProcessorCore {
				cores++
				if cores > 1<<20 {
					return 0
				}
			}
			offset += entrySize
		}
		return cores
	}
	return 0
}

func windowsKernelVersion() string {
	version := windows.RtlGetVersion()
	if version == nil {
		return "Windows"
	}
	return fmt.Sprintf("Windows %d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
}

func windowsPrimaryDisk() string {
	drive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if drive == "" {
		return `C:\`
	}
	if !strings.HasSuffix(drive, `\`) {
		drive += `\`
	}
	return drive
}
