package remotestats

import (
	"fmt"
	"strconv"
	"strings"
)

// foldAdapterName folds the trademark spelling a performance counter's instance
// name uses into the spelling an adapter description uses, so the two can be
// matched by name.
func foldAdapterName(name string) string {
	name = strings.ReplaceAll(name, "[R]", "(R)")
	name = strings.ReplaceAll(name, "[TM]", "(TM)")
	return name
}

// parseGPULuid reads the "luid_0xHIGH_0xLOW" prefix of a GPU under-service
// counter instance and returns it in DXGI's uppercase padded spelling plus the
// rest of the instance name.
func parseGPULuid(name string) (luid, rest string, ok bool) {
	const prefix = "luid_0x"
	if len(name) < len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) {
		return "", "", false
	}
	rest = name[len(prefix):]
	i := strings.IndexByte(rest, '_')
	if i <= 0 {
		return "", "", false
	}
	high, e1 := strconv.ParseUint(rest[:i], 16, 32)
	rest = rest[i:]
	if len(rest) < 4 || !strings.EqualFold(rest[:3], "_0x") {
		return "", "", false
	}
	rest = rest[3:]
	j := strings.IndexByte(rest, '_')
	if j <= 0 {
		return "", "", false
	}
	low, e2 := strconv.ParseUint(rest[:j], 16, 32)
	if e1 != nil || e2 != nil {
		return "", "", false
	}
	return fmt.Sprintf("luid_0x%08X_0x%08X", high, low), rest[j:], true
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// parseGPUAdapterMemoryInstance reads a GPU Adapter Memory counter instance
// such as "luid_0x00000000_0x0000D1A0_phys_0".
func parseGPUAdapterMemoryInstance(name string) (string, bool) {
	luid, rest, ok := parseGPULuid(name)
	if !ok || !strings.HasPrefix(rest, "_phys_") || !allDigits(rest[len("_phys_"):]) {
		return "", false
	}
	return luid, true
}

// parseGPUEngineInstance reads a GPU Engine counter instance such as
// "pid_1234_luid_0x00000000_0x0000D1A0_phys_0_eng_0_engtype_3D" and returns the
// adapter LUID and the physical adapter and engine numbers its owner reports.
func parseGPUEngineInstance(name string) (luid, phys, eng string, ok bool) {
	rest := name
	if strings.HasPrefix(rest, "pid_") {
		after := rest[len("pid_"):]
		i := strings.IndexByte(after, '_')
		if i <= 0 || !allDigits(after[:i]) {
			return "", "", "", false
		}
		rest = after[i+1:]
	}
	luid, rest, ok = parseGPULuid(rest)
	if !ok || !strings.HasPrefix(rest, "_phys_") {
		return "", "", "", false
	}
	rest = rest[len("_phys_"):]
	i := strings.Index(rest, "_eng_")
	if i <= 0 || !allDigits(rest[:i]) {
		return "", "", "", false
	}
	phys = rest[:i]
	rest = rest[i+len("_eng_"):]
	j := strings.Index(rest, "_engtype_")
	if j <= 0 || !allDigits(rest[:j]) {
		return "", "", "", false
	}
	return luid, phys, rest[:j], true
}

func clipRunes(value string, limit int) string {
	r := []rune(value)
	if len(r) <= limit {
		return value
	}
	return string(r[:limit])
}
