//go:build windows

package remotestats

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modPdh                        = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW             = modPdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW     = modPdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData       = modPdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArr = modPdh.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery             = modPdh.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble = 0x00000200
	pdhMoreData  = 0x800007D2
	pdhValidData = 0
	pdhNewData   = 1
)

// pdhQuery owns one performance-counter query for the local monitor. Counters
// whose performance objects are absent (GPUs before Windows 10 1709, for
// example) are left unbound rather than failing the whole monitor.
type pdhQuery struct {
	handle   uintptr
	counters int
}

func openPDHQuery() *pdhQuery {
	if procPdhOpenQueryW.Find() != nil {
		return nil
	}
	var handle uintptr
	status, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&handle)))
	if uint32(status) != 0 || handle == 0 {
		return nil
	}
	return &pdhQuery{handle: handle}
}

func (q *pdhQuery) addCounter(path string) uintptr {
	if q == nil {
		return 0
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	var counter uintptr
	status, _, _ := procPdhAddEnglishCounterW.Call(q.handle, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&counter)))
	if uint32(status) != 0 || counter == 0 {
		return 0
	}
	q.counters++
	return counter
}

func (q *pdhQuery) collect() {
	if q != nil && q.counters > 0 {
		procPdhCollectQueryData.Call(q.handle)
	}
}

func (q *pdhQuery) close() {
	if q != nil && q.handle != 0 {
		procPdhCloseQuery.Call(q.handle)
		q.handle = 0
	}
}

// pdhFormatValue mirrors PDH_FMT_COUNTERVALUE: a status followed by, on 64-bit
// Windows, the double at an eight-byte offset.
type pdhFormatValue struct {
	Status uint32
	_      uint32
	Value  float64
}

// pdhItem mirrors PDH_FMT_COUNTERVALUE_ITEM_W.
type pdhItem struct {
	Name  *uint16
	Value pdhFormatValue
}

// pdhCounterArray returns every instance of a wildcard counter. The buffer is
// sized by PDH itself and holds both the items and their name strings, so the
// strings are copied out before it can be released.
func pdhCounterArray(counter uintptr) []pdhReading {
	if counter == 0 || procPdhGetFormattedCounterArr.Find() != nil {
		return nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		var size, count uint32
		status, _, _ := procPdhGetFormattedCounterArr.Call(counter, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
		if uint32(status) != pdhMoreData || size == 0 || count == 0 {
			return nil
		}
		words := make([]uintptr, (int(size)+int(unsafe.Sizeof(uintptr(0)))-1)/int(unsafe.Sizeof(uintptr(0))))
		status, _, _ = procPdhGetFormattedCounterArr.Call(counter, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&words[0])))
		if uint32(status) == pdhMoreData {
			continue // the counter set grew between the two calls; ask again with the new size
		}
		if uint32(status) != 0 && uint32(status) != pdhNewData {
			return nil
		}
		base := unsafe.Pointer(&words[0])
		stride := unsafe.Sizeof(pdhItem{})
		readings := make([]pdhReading, 0, count)
		for i := 0; i < int(count); i++ {
			if uintptr(i+1)*stride > uintptr(size) {
				break
			}
			item := (*pdhItem)(unsafe.Add(base, uintptr(i)*stride))
			name := ""
			if item.Name != nil {
				name = windows.UTF16PtrToString(item.Name)
			}
			valid := item.Value.Status == pdhValidData || item.Value.Status == pdhNewData
			readings = append(readings, pdhReading{Name: name, Value: item.Value.Value, Valid: valid})
		}
		return readings
	}
	return nil
}
