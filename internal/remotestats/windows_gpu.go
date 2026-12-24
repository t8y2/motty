package remotestats

// The WDDM performance counters name adapters by canonical LUID. The display
// controller's PnpDevice property carries the same LUID, so the script can
// join them without compiling C# against DXGI or guessing from device names.
const windowsGPUProbe = `
function Format-GPULuid($value) {
    if ($null -eq $value) { return $null }
    $raw=[uint64]0
    if ($value -is [System.Array]) {
        try {
            $bytes=[byte[]]$value
            if ($bytes.Length -lt 8) { return $null }
            $raw=[BitConverter]::ToUInt64($bytes,0)
        } catch { return $null }
    } else {
        try { $raw=[Convert]::ToUInt64($value,[Globalization.CultureInfo]::InvariantCulture) } catch { return $null }
    }
    $high=[uint32](($raw -shr 32) -band [uint64]4294967295)
    $low=[uint32]($raw -band [uint64]4294967295)
    return ('luid_0x{0:X8}_0x{1:X8}' -f $high,$low)
}
function Get-GPUControllers {
    $controllers=@()
    try { $controllers=@(Query 'Win32_VideoController' | Select-Object -First 16) } catch { }
    $rows=@()
    foreach ($controller in $controllers) {
        if (!$controller.Name) { continue }
        $row=@{name=[string]$controller.Name;vendor=[string]$controller.AdapterCompatibility;luid=''}
        if ($controller.PNPDeviceID) {
            try {
                $property=Get-PnpDeviceProperty -InstanceId ([string]$controller.PNPDeviceID) -KeyName 'DEVPKEY_Gpu_Luid' -ErrorAction Stop
                $luid=Format-GPULuid $property.Data
                if ($luid) { $row['luid']=$luid }
            } catch { }
        }
        $rows+=$row
    }
    return $rows
}
function Read-GPUs($controllers) {
    $ids=@{}
    foreach ($controller in $controllers) {
        if ($controller.luid) { $ids[$controller.luid]=$true }
    }
    $memory=@{}
    $engines=@{}
    if ($ids.Count -gt 0) {
        try {
            foreach ($counter in (Query 'Win32_PerfFormattedData_GPUPerformanceCounters_GPUAdapterMemory')) {
                if ($counter.Name -notmatch '^(luid_0x[0-9A-F]+_0x[0-9A-F]+)_phys_[0-9]+$') { continue }
                $luid=$Matches[1]
                if ($ids.ContainsKey($luid) -and $null -ne $counter.DedicatedUsage -and $null -ne $counter.SharedUsage) {
                    $memory[$luid]+=[uint64]$counter.DedicatedUsage+[uint64]$counter.SharedUsage
                }
            }
        } catch { }
        try {
            foreach ($counter in (Query 'Win32_PerfFormattedData_GPUPerformanceCounters_GPUEngine')) {
                if ($counter.Name -notmatch '^(?:pid_[0-9]+_)?(luid_0x[0-9A-F]+_0x[0-9A-F]+)_phys_([0-9]+)_eng_([0-9]+)_engtype_') { continue }
                $luid=$Matches[1]
                if (!$ids.ContainsKey($luid) -or $null -eq $counter.UtilizationPercentage) { continue }
                $key=$luid+'|'+$Matches[2]+'|'+$Matches[3]
                if ($engines.ContainsKey($key) -or $engines.Count -lt 4096) {
                    $engines[$key]+=[double]$counter.UtilizationPercentage
                }
            }
        } catch { }
    }
    $usage=@{}
    foreach ($key in $engines.Keys) {
        $luid=$key.Split('|')[0]
        $usage[$luid]=[math]::Min(100,[math]::Max([double]$usage[$luid],[double]$engines[$key]))
    }
    $rows=@()
    foreach ($controller in $controllers) {
        $luid=[string]$controller.luid
        if ($luid -and ($memory.ContainsKey($luid) -or $usage.ContainsKey($luid))) {
            $rows+=@{index=$rows.Count;name=$controller.name;util=$usage[$luid];memory=$memory[$luid]}
            continue
        }
        if ($rows.Count -ge 16) { continue }
        $rows+=@{index=$rows.Count;name=$controller.name;vendor=$controller.vendor}
    }
    return $rows
}
`

type windowsGPUReading struct {
	Index  int
	Name   string
	Vendor string
	Util   *float64
	Memory *uint64
}

func windowsGPUs(cards []windowsGPUReading) []GPU {
	var gpus []GPU
	seen := make(map[int]bool, len(cards))
	for _, card := range cards {
		name := detailText(card.Name, 128)
		if name == "" || card.Index < 0 || card.Index >= MaxGPUs || seen[card.Index] {
			continue
		}
		seen[card.Index] = true
		vendor := detailText(card.Vendor, 64)
		if vendor == "" {
			vendor = gpuVendor(name)
		}
		gpu := GPU{
			Index: card.Index, Name: name, Vendor: vendor,
			UtilPercent: -1, TemperatureC: -1, PowerWatts: -1, PowerLimitWatts: -1, FanPercent: -1,
		}
		if card.Util != nil && validPercent(*card.Util) {
			gpu.UtilPercent = *card.Util
		}
		if card.Memory != nil {
			gpu.MemoryUsedBytes = *card.Memory
			gpu.MemoryKnown = true
		}
		gpus = append(gpus, gpu)
	}
	return gpus
}
