package remotestats

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Captured from nvidia-smi 535 on a two-GPU workstation (the second card is
// idle and does not report a fan).
const nvidiaTwoGPUs = `0, GPU-00000000-0000-0000-0000-000000000001, NVIDIA GeForce RTX 4090, 87, 20481, 24564, 71, 312.45, 300, 64
1, GPU-00000000-0000-0000-0000-000000000002, NVIDIA GeForce RTX 3060, 0, 12, 12288, 38, 14.02, 170, [N/A]
`

const nvidiaTwoGPUProcesses = `GPU-00000000-0000-0000-0000-000000000001, 1698741, python, 6260
GPU-00000000-0000-0000-0000-000000000001, 1708478, python, 5730
GPU-00000000-0000-0000-0000-000000000002, 1131263, python, 12104
GPU-FFFFFFFF-0000-0000-0000-000000000000, 999999, ghost, 100
`

// Captured from ixsmi 5.0.0 on an Iluvatar TY1200.
const iluvatarTY1200 = `0, TY1200, 0, 28364, 32768, 31, 23`

// The Processes table of the plain ixsmi output on the same card.
const iluvatarPlainProcesses = `+--------------------------------------------------------------------------------+
| Processes:                                                          GPU Memory |
|  GPU        PID      Process name                                   Usage(MiB) |
|================================================================================|
|    0       9983      VLLM::EngineCore                               28276      |
+--------------------------------------------------------------------------------+`

func nvidiaLines(output string) []byte {
	var lines []byte
	for _, row := range strings.Split(strings.TrimSpace(output), "\n") {
		lines = append(lines, gpuNvidiaPrefix+row+"\n"...)
	}
	return lines
}

func nvidiaProcessLines(output string) []byte {
	var lines []byte
	for _, row := range strings.Split(strings.TrimSpace(output), "\n") {
		lines = append(lines, gpuNvidiaProcessPrefix+row+"\n"...)
	}
	return lines
}

func parseAll(t *testing.T, lines string) []GPU {
	t.Helper()
	var gpus []GPU
	for _, line := range strings.Split(strings.TrimSpace(lines), "\n") {
		gpus = parseGPULine(gpus, []byte(line))
	}
	return gpus
}

func parseProcesses(t *testing.T, lines string) []GPUProcess {
	t.Helper()
	var processes []GPUProcess
	for _, line := range strings.Split(strings.TrimSpace(lines), "\n") {
		text := strings.TrimSpace(line)
		if !strings.HasPrefix(text, gpuNvidiaProcessPrefix) {
			continue
		}
		if process, ok := parseNvidiaProcess(strings.TrimPrefix(text, gpuNvidiaProcessPrefix)); ok {
			processes = append(processes, process)
		}
	}
	return processes
}

func TestNvidiaRowsOfSeveralGPUsWithPlaceholders(t *testing.T) {
	gpus := parseAll(t, string(nvidiaLines(nvidiaTwoGPUs)))
	want := []GPU{
		{Vendor: "NVIDIA", Index: 0, Name: "NVIDIA GeForce RTX 4090", UUID: "GPU-00000000-0000-0000-0000-000000000001", UtilPercent: 87, MemoryUsedBytes: 20481 << 20, MemoryTotalBytes: 24564 << 20, TemperatureC: 71, PowerWatts: 312.45, PowerLimitWatts: 300, FanPercent: 64},
		{Vendor: "NVIDIA", Index: 1, Name: "NVIDIA GeForce RTX 3060", UUID: "GPU-00000000-0000-0000-0000-000000000002", UtilPercent: 0, MemoryUsedBytes: 12 << 20, MemoryTotalBytes: 12288 << 20, TemperatureC: 38, PowerWatts: 14.02, PowerLimitWatts: 170, FanPercent: -1},
	}
	if !reflect.DeepEqual(gpus, want) {
		t.Fatalf("gpus = %+v", gpus)
	}
	gpus = attachNvidiaProcesses(gpus, parseProcesses(t, string(nvidiaProcessLines(nvidiaTwoGPUProcesses))), true)
	if len(gpus[0].Processes) != 2 || gpus[0].Processes[0].PID != 1698741 || gpus[0].Processes[1].MemoryUsedBytes != 5730<<20 {
		t.Fatalf("processes = %+v", gpus[0].Processes)
	}
	if len(gpus[1].Processes) != 1 || gpus[1].Processes[0].Name != "python" {
		t.Fatalf("processes = %+v", gpus[1].Processes)
	}
}

func TestDarwinGPURowsKeepIdentityWithoutInventingMetrics(t *testing.T) {
	gpus := parseAll(t, "gop-gpu-darwin 0\tApple M4 Pro\ngop-gpu-darwin 1\tAMD Radeon Pro 5500M\n")
	want := []GPU{
		{Vendor: "Apple", Index: 0, Name: "Apple M4 Pro", UtilPercent: -1, TemperatureC: -1, PowerWatts: -1, PowerLimitWatts: -1, FanPercent: -1},
		{Vendor: "AMD", Index: 1, Name: "AMD Radeon Pro 5500M", UtilPercent: -1, TemperatureC: -1, PowerWatts: -1, PowerLimitWatts: -1, FanPercent: -1},
	}
	if !reflect.DeepEqual(gpus, want) {
		t.Fatalf("GPUs = %+v, want %+v", gpus, want)
	}
}

func TestNvidiaPlaceholdersAndOddNamesAreTolerated(t *testing.T) {
	// A Jetson reports almost nothing; a name may hold a comma.
	gpus := parseAll(t, string(nvidiaLines("0, GPU-A, Orin (nvgpu), [N/A], [N/A], [N/A], [Not Supported], [N/A], [N/A], [N/A]\n2, GPU-B, Acme, Inc. Tesla, 5, 100, 200, 40, 90.5, 120, 30")))
	if len(gpus) != 2 {
		t.Fatalf("gpus = %+v", gpus)
	}
	if g := gpus[0]; g.Name != "Orin (nvgpu)" || g.UtilPercent != -1 || g.MemoryTotalBytes != 0 || g.TemperatureC != -1 || g.PowerWatts != -1 {
		t.Fatalf("unsupported readings were shown as figures: %+v", g)
	}
	if g := gpus[1]; g.Index != 2 || g.Name != "Acme, Inc. Tesla" || g.FanPercent != 30 {
		t.Fatalf("name with a comma: %+v", g)
	}
}

func TestNvidiaFailureTextProducesNoGPU(t *testing.T) {
	for _, text := range []string{
		"NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running.",
		"Failed to initialize NVML: Driver/library version mismatch",
		"",
		"0, , 1, 2, 3, 4, 5, 6",
		"x, GPU, 1, 2, 3, 4, 5, 6",
	} {
		if gpus := parseGPULine(nil, []byte(gpuNvidiaPrefix+text+"\n")); len(gpus) != 0 {
			t.Errorf("%q produced %+v", text, gpus)
		}
	}
}

func TestNvidiaRowsWithoutUUIDAndPowerLimitStillParse(t *testing.T) {
	gpus := parseAll(t, string(nvidiaLines("0, NVIDIA GeForce RTX 4090, 87, 20481, 24564, 71, 312.45, 64")))
	if len(gpus) != 1 || gpus[0].Name != "NVIDIA GeForce RTX 4090" || gpus[0].UUID != "" || gpus[0].PowerLimitWatts != -1 {
		t.Fatalf("legacy row = %+v", gpus)
	}
}

func TestIluvatarRowKeepsTheFiguresIxsmiReports(t *testing.T) {
	gpus := parseAll(t, gpuIluvatarPrefix+iluvatarTY1200)
	want := []GPU{{
		Vendor: "Iluvatar", Index: 0, Name: "TY1200",
		UtilPercent: 0, MemoryUsedBytes: 28364 << 20, MemoryTotalBytes: 32768 << 20,
		TemperatureC: 31, PowerWatts: 23, PowerLimitWatts: -1, FanPercent: -1,
	}}
	if !reflect.DeepEqual(gpus, want) {
		t.Fatalf("gpus = %+v", gpus)
	}
}

func TestIluvatarPlaceholdersAndFailureTextAreTolerated(t *testing.T) {
	gpus := parseAll(t, gpuIluvatarPrefix+"0, TY1200, [N/A], [N/A], 32768, [N/A], [N/A]")
	if len(gpus) != 1 || gpus[0].UtilPercent != -1 || gpus[0].MemoryUsedBytes != 0 || gpus[0].MemoryTotalBytes != 32768<<20 || gpus[0].TemperatureC != -1 || gpus[0].PowerWatts != -1 {
		t.Fatalf("gpu = %+v", gpus)
	}
	for _, text := range []string{
		`Field "power.draw" is not a valid field to query.`,
		"",
		"0, , 1, 2, 3, 4",
		"x, TY1200, 1, 2, 3, 4, 5",
	} {
		if gpus := parseGPULine(nil, []byte(gpuIluvatarPrefix+text+"\n")); len(gpus) != 0 {
			t.Errorf("%q produced %+v", text, gpus)
		}
	}
}

func TestIluvatarProcessesAttachByGPUIndex(t *testing.T) {
	gpus := parseAll(t, gpuIluvatarPrefix+"0, TY1200, 0, 100, 32768, 31, 23\n"+gpuIluvatarPrefix+"2, TY1200, 50, 200, 32768, 40, 60")
	for _, row := range []string{
		"0 9983 VLLM::EngineCore 28276",
		"2 1200 /usr/bin/python train.py 4096",
		"9 5 ghost 10",
		"2 0 bad 1",
		"2 7 short",
	} {
		if process, ok := parseIluvatarProcess(row); ok {
			addIluvatarProcess(gpus, process)
		}
	}
	finishIluvatarProcesses(gpus, true)
	if !gpus[0].ProcessesKnown || !gpus[1].ProcessesKnown {
		t.Fatalf("answered process table was not recorded: %+v", gpus)
	}
	if len(gpus[0].Processes) != 1 || gpus[0].Processes[0].Name != "VLLM::EngineCore" || gpus[0].Processes[0].PID != 9983 || gpus[0].Processes[0].MemoryUsedBytes != 28276<<20 || !gpus[0].Processes[0].MemoryKnown {
		t.Fatalf("gpu 0 processes = %+v", gpus[0].Processes)
	}
	if len(gpus[1].Processes) != 1 || gpus[1].Processes[0].Name != "python train.py" || gpus[1].Processes[0].PID != 1200 {
		t.Fatalf("gpu 2 processes = %+v", gpus[1].Processes)
	}
	finishIluvatarProcesses(gpus, false)
	if gpus[0].ProcessesKnown || gpus[1].ProcessesKnown || gpus[0].Processes != nil {
		t.Fatalf("unknown process table = %+v", gpus)
	}
}

// ROCm 5.x: a "system" entry beside the cards and a memory percentage field.
const rocmOld = `{"card0": {"GPU use (%)": "35", "GPU memory use (%)": "2", "Temperature (Sensor edge) (C)": "45.0", "Temperature (Sensor junction) (C)": "48.0", "VRAM Total Memory (B)": "17163091968", "VRAM Total Used Memory (B)": "292503552"}, "system": {"Driver version": "5.18.2"}}`

// ROCm 6.x on two MI250 dies, with product names and the other field names,
// printed over several lines after a warning.
const rocmNew = `WARNING: AMD GPU device(s) is/are in a low-power state.
{
"card1": {"Card Series": "AMD Instinct MI250X", "GPU use (%)": "100", "GPU Memory Allocated (VRAM%)": "50", "Temperature (Sensor edge) (C)": "N/A", "Temperature (Sensor junction) (C)": "61.0", "Temperature (Sensor memory) (C)": "58.0", "VRAM Total Memory (B)": 68702699520, "VRAM Total Used Memory (B)": "34351349760"},
"card0": {"Card Series": "AMD Instinct MI250X", "GPU use (%)": "0"}
}`

func TestROCmJSONInTwoShapes(t *testing.T) {
	old := parseROCm(rocmOld)
	wantOld := []GPU{{Vendor: "AMD", Index: 0, Name: "AMD card0", UtilPercent: 35, MemoryUsedBytes: 292503552, MemoryTotalBytes: 17163091968, TemperatureC: 45, PowerWatts: -1, PowerLimitWatts: -1, FanPercent: -1}}
	if !reflect.DeepEqual(old, wantOld) {
		t.Fatalf("old = %+v", old)
	}
	// The monitor joins the lines of the output before sending it.
	current := parseROCm(strings.ReplaceAll(rocmNew, "\n", ""))
	if len(current) != 2 || current[0].Index != 0 || current[1].Index != 1 {
		t.Fatalf("current = %+v", current)
	}
	if g := current[0]; g.Name != "AMD Instinct MI250X" || g.UtilPercent != 0 || g.MemoryTotalBytes != 0 || g.TemperatureC != -1 {
		t.Fatalf("card with only a use figure: %+v", g)
	}
	if g := current[1]; g.UtilPercent != 100 || g.MemoryUsedBytes != 34351349760 || g.MemoryTotalBytes != 68702699520 || g.TemperatureC != 61 {
		t.Fatalf("hottest sensor expected when the edge one is N/A: %+v", g)
	}
	for _, junk := range []string{"", "{", "{}", `{"card0": 5}`, `{"cardX": {"GPU use (%)": "1"}}`, "[1,2]"} {
		if gpus := parseROCm(junk); len(gpus) != 0 {
			t.Errorf("%q produced %+v", junk, gpus)
		}
	}
}

// rocm-smi prints a PCI ID as "Card Model" beside the product name.
func TestROCmNameIsTheCardSeries(t *testing.T) {
	for _, c := range []struct{ fields, want string }{
		{`"Card Series": "AMD Instinct MI250X", "Card Model": "0x7408", "Card Vendor": "Advanced Micro Devices, Inc. [AMD/ATI]", "Card SKU": "D65209"`, "AMD Instinct MI250X"},
		{`"Card series": "Navi 21 [Radeon RX 6800/6800 XT / 6900 XT]", "Card model": "0x0e3a"`, "Navi 21 [Radeon RX 6800/6800 XT / 6900 XT]"},
		{`"Card Series": "N/A", "Card Model": "0x7408"`, "0x7408"},
		{`"Card Model": "0x7408"`, "0x7408"},
		{`"Card Series": "N/A", "Card Model": "N/A"`, "AMD card0"},
	} {
		// The fields come out of a map, so one pass can be right by chance.
		for range 50 {
			gpus := parseROCm(`{"card0": {` + c.fields + `}}`)
			if len(gpus) != 1 || gpus[0].Name != c.want {
				t.Fatalf("%s: gpus = %+v, want the name %q", c.fields, gpus, c.want)
			}
		}
	}
}

func TestSysfsRowsFromTheAmdgpuFiles(t *testing.T) {
	gpus := parseAll(t, "gop-gpu-sysfs card0 35 292503552 17163091968 45000\ngop-gpu-sysfs card1 - - - -\ngop-gpu-sysfs card2 1 2\ngop-gpu-sysfs cardx 1 2 3 4")
	want := []GPU{
		{Vendor: "AMD", Index: 0, Name: "AMD card0", UtilPercent: 35, MemoryUsedBytes: 292503552, MemoryTotalBytes: 17163091968, TemperatureC: 45, PowerWatts: -1, PowerLimitWatts: -1, FanPercent: -1},
		{Vendor: "AMD", Index: 1, Name: "AMD card1", UtilPercent: -1, TemperatureC: -1, PowerWatts: -1, PowerLimitWatts: -1, FanPercent: -1},
	}
	if !reflect.DeepEqual(gpus, want) {
		t.Fatalf("gpus = %+v", gpus)
	}
}

func TestOnlyTheFirstGPUsAreKept(t *testing.T) {
	var gpus []GPU
	for index := range 2 * MaxGPUs {
		gpus = parseGPULine(gpus, []byte("gop-gpu-sysfs card"+itoa(index)+" 1 2 3 4"))
	}
	if len(gpus) != MaxGPUs {
		t.Fatalf("kept %d accelerators", len(gpus))
	}
}

func TestOnlyTheFirstGPUProcessesAreKeptPerCard(t *testing.T) {
	gpus := []GPU{
		{Vendor: "NVIDIA", Index: 0, Name: "Acme", UUID: "GPU-A"},
		{Vendor: "NVIDIA", Index: 1, Name: "Acme", UUID: "GPU-B"},
	}
	processes := make([]GPUProcess, 2*MaxGPUProcesses)
	for index := range processes {
		processes[index] = GPUProcess{UUID: "GPU-A", PID: uint64(index + 1), Name: "worker", MemoryUsedBytes: 1 << 20}
	}
	processes = append(processes, GPUProcess{UUID: "GPU-B", PID: 999, Name: "other", MemoryUsedBytes: 1 << 20})
	gpus = attachNvidiaProcesses(gpus, processes, true)
	if len(gpus[0].Processes) != MaxGPUProcesses || len(gpus[1].Processes) != 1 {
		t.Fatalf("kept %d and %d processes", len(gpus[0].Processes), len(gpus[1].Processes))
	}
}

func TestAnNvidiaProcessWithoutMemoryIsStillListed(t *testing.T) {
	processes := parseProcesses(t, string(nvidiaProcessLines("GPU-A, 1698741, python, [N/A]")))
	if len(processes) != 1 || processes[0].MemoryKnown || processes[0].MemoryUsedBytes != 0 {
		t.Fatalf("processes = %+v", processes)
	}
}

func FuzzParseGPULine(f *testing.F) {
	f.Add(nvidiaLines(nvidiaTwoGPUs))
	f.Add([]byte(gpuIluvatarPrefix + iluvatarTY1200 + "\n"))
	f.Add([]byte(gpuRocmPrefix + rocmOld))
	f.Add([]byte("gop-gpu-sysfs card0 1 2 3 4"))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, gpu := range parseGPULine(nil, data) {
			if gpu.UtilPercent > 100 || gpu.FanPercent > 100 {
				t.Fatalf("percentage out of range: %+v", gpu)
			}
		}
	})
}

func TestWorkerAttachesTheGPULinesBeforeACountersLineToThatSample(t *testing.T) {
	lines := []string{reading(1)}
	lines = append(lines, strings.SplitAfter(strings.TrimSpace(string(nvidiaLines(nvidiaTwoGPUs))), "\n")...)
	lines = append(lines, gpuNvidiaProcessOK+"\n")
	lines = append(lines, strings.SplitAfter(strings.TrimSpace(string(nvidiaProcessLines(nvidiaTwoGPUProcesses))), "\n")...)
	lines = append(lines, "gop-gpu-nvidia NVIDIA-SMI has failed\n", reading(2))
	next := make(chan struct{})
	worker := start(streamFunc(func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
		for _, text := range lines {
			if !line([]byte(text)) {
				return nil
			}
		}
		select {
		case <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
		if !line([]byte(reading(3))) {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}), nil, time.Second, time.Second)
	defer worker.Close()
	first := nextResult(t, worker)
	if first.Err != nil || len(first.Sample.GPUs) != 2 {
		t.Fatalf("first = %+v", first)
	}
	if len(first.Sample.GPUs[0].Processes) != 2 || len(first.Sample.GPUs[1].Processes) != 1 {
		t.Fatalf("GPU processes = %+v", first.Sample.GPUs)
	}
	if !first.Sample.GPUs[0].ProcessesKnown || !first.Sample.GPUs[1].ProcessesKnown {
		t.Fatalf("the answered process query was not recorded: %+v", first.Sample.GPUs)
	}
	close(next)
	if second := nextResult(t, worker); second.Err != nil || len(second.Sample.GPUs) != 0 {
		t.Fatalf("a reading without GPU lines carried %+v", second.Sample.GPUs)
	}
}

func TestWorkerAttachesIluvatarGPULinesAndProcessesToThatSample(t *testing.T) {
	lines := []string{reading(1)}
	lines = append(lines, gpuIluvatarPrefix+iluvatarTY1200+"\n")
	lines = append(lines, gpuIluvatarPrefix+"2, TY1200, 0, 50, 32768, 31, 23\n")
	for range MaxGPUs * MaxGPUProcesses {
		lines = append(lines, gpuIluvatarProcessPrefix+"0 9983 VLLM::EngineCore 28276\n")
	}
	lines = append(lines, gpuIluvatarProcessPrefix+"2 42 python train.py [N/A]\n", gpuIluvatarProcessOK+"\n", reading(2))
	next := make(chan struct{})
	worker := start(streamFunc(func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
		for _, text := range lines {
			if !line([]byte(text)) {
				return nil
			}
		}
		select {
		case <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
		if !line([]byte(reading(3))) {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}), nil, time.Second, time.Second)
	defer worker.Close()
	first := nextResult(t, worker)
	if first.Err != nil || len(first.Sample.GPUs) != 2 {
		t.Fatalf("first = %+v", first)
	}
	gpu := first.Sample.GPUs[0]
	if gpu.Vendor != "Iluvatar" || gpu.Name != "TY1200" || !gpu.ProcessesKnown || len(gpu.Processes) != MaxGPUProcesses || gpu.Processes[0].Name != "VLLM::EngineCore" {
		t.Fatalf("Iluvatar GPU = %+v", gpu)
	}
	if other := first.Sample.GPUs[1]; !other.ProcessesKnown || len(other.Processes) != 1 || other.Processes[0].PID != 42 || other.Processes[0].MemoryKnown {
		t.Fatalf("second GPU = %+v", other)
	}
	close(next)
	if second := nextResult(t, worker); second.Err != nil || len(second.Sample.GPUs) != 0 {
		t.Fatalf("a reading without GPU lines carried %+v", second.Sample.GPUs)
	}
}

// probe runs the shipped GPU section of the monitor under the system shell,
// with the given directory first on the PATH.
func probe(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	begin, end := strings.Index(command, "# gpu-probe-begin"), strings.Index(command, "# gpu-probe-end")
	if begin < 0 || end < begin {
		t.Fatal("the monitor has no GPU section")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, "/bin/sh", "-c", command[begin:end]+"\ngpu_probe")
	process.Env = append(os.Environ(), "PATH="+dir+":/usr/bin:/bin")
	out, err := process.Output()
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	return string(out)
}

func fakeTool(t *testing.T, dir, name, output string) {
	t.Helper()
	script := "#!/bin/sh\ncat <<'EOF'\n" + output + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestProbePrintsWhatTheInstalledToolsReport(t *testing.T) {
	dir := t.TempDir()
	fakeTool(t, dir, "nvidia-smi", strings.TrimSpace(nvidiaTwoGPUs))
	fakeTool(t, dir, "rocm-smi", rocmNew)
	lines := probe(t, dir)
	gpus := parseAll(t, lines)
	if len(gpus) != 4 || gpus[0].Vendor != "NVIDIA" || gpus[2].Name != "AMD Instinct MI250X" {
		t.Fatalf("probe output %q parsed to %+v", lines, gpus)
	}
}

// jetsonOrin is what the probe prints on a Jetson AGX Orin (JetPack 6): its
// nvidia-smi names the integrated GPU and reports every figure as N/A.
const jetsonOrin = `gop-gpu-nvidia 0, GPU-6f1c2a40-0000-4000-8000-0000000000a1, Orin (nvgpu), [N/A], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A]
gop-gpu-nvidia-proc GPU-6f1c2a40-0000-4000-8000-0000000000a1, [N/A], [N/A], [N/A]
gop-gpu-tegra 437 44875 2912 NVIDIA Jetson AGX Orin Developer Kit`

func TestAJetsonGPUTakesItsFiguresFromTheKernel(t *testing.T) {
	gpus := parseAll(t, jetsonOrin)
	if len(gpus) != 1 {
		t.Fatalf("parsed %+v", gpus)
	}
	gpu := gpus[0]
	if gpu.Name != "Orin (nvgpu)" || gpu.UUID != "GPU-6f1c2a40-0000-4000-8000-0000000000a1" || gpu.UtilPercent != 43.7 || gpu.TemperatureC != 44.875 || gpu.PowerWatts != 2.912 {
		t.Fatalf("Jetson GPU = %+v", gpu)
	}
	// The memory is the system's; nothing reports a share of it as the GPU's.
	if gpu.MemoryKnown || gpu.MemoryTotalBytes != 0 || gpu.PowerLimitWatts >= 0 || gpu.FanPercent >= 0 {
		t.Fatalf("Jetson GPU reports figures it does not have: %+v", gpu)
	}
}

func TestAJetsonWithoutNvidiaSMIIsNamedByItsBoard(t *testing.T) {
	gpus := parseAll(t, "gop-gpu-tegra 1000 - - NVIDIA Jetson Xavier NX Developer Kit")
	if len(gpus) != 1 || gpus[0].Vendor != "NVIDIA" || gpus[0].Name != "NVIDIA Jetson Xavier NX Developer Kit" || gpus[0].UtilPercent != 100 || gpus[0].TemperatureC >= 0 || gpus[0].PowerWatts >= 0 {
		t.Fatalf("parsed %+v", gpus)
	}
	if gpus := parseAll(t, "gop-gpu-tegra 0 - -"); len(gpus) != 1 || gpus[0].Name != "NVIDIA Tegra GPU" {
		t.Fatalf("a board without a name parsed to %+v", gpus)
	}
}

func TestATegraRowFillsOnlyTheIntegratedGPU(t *testing.T) {
	// A discrete card listed first, its figures N/A, then the integrated GPU:
	// the row belongs to the integrated one only.
	gpus := parseAll(t, gpuNvidiaPrefix+`0, GPU-1, NVIDIA RTX A2000, [N/A], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A]
`+gpuNvidiaPrefix+`1, GPU-2, Orin (nvgpu), [N/A], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A]
gop-gpu-tegra 437 44875 2912 NVIDIA Jetson AGX Orin Developer Kit`)
	if len(gpus) != 2 {
		t.Fatalf("parsed %+v", gpus)
	}
	if g := gpus[0]; g.UtilPercent >= 0 || g.TemperatureC >= 0 || g.PowerWatts >= 0 {
		t.Fatalf("the discrete card took the integrated GPU's figures: %+v", g)
	}
	if g := gpus[1]; g.UtilPercent != 43.7 || g.TemperatureC != 44.875 || g.PowerWatts != 2.912 {
		t.Fatalf("integrated GPU = %+v", g)
	}
	// A discrete card the driver reports in full keeps its own figures.
	gpus = parseAll(t, gpuNvidiaPrefix+"0, GPU-1, NVIDIA A100, 12, 100, 200, 40, 50, 300, 0\n"+gpuNvidiaPrefix+"1, GPU-2, Orin (nvgpu), [N/A], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A]\ngop-gpu-tegra 990 - -")
	if len(gpus) != 2 || gpus[0].UtilPercent != 12 || gpus[0].TemperatureC != 40 || gpus[1].UtilPercent != 99 {
		t.Fatalf("parsed %+v", gpus)
	}
}

func TestATegraRowIsNotGuessedOntoAnUnknownGPU(t *testing.T) {
	// nvidia-smi lists only a card that is not named as the integrated GPU:
	// the row is neither merged into it nor added as another GPU.
	gpus := parseAll(t, gpuNvidiaPrefix+"0, GPU-1, NVIDIA RTX A2000, [N/A], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A]\ngop-gpu-tegra 437 44875 2912 NVIDIA Jetson AGX Orin Developer Kit")
	if len(gpus) != 1 || gpus[0].UtilPercent >= 0 || gpus[0].TemperatureC >= 0 || gpus[0].PowerWatts >= 0 {
		t.Fatalf("parsed %+v", gpus)
	}
	for _, row := range []string{"gop-gpu-tegra", "gop-gpu-tegra - 1 2", "gop-gpu-tegra x 1 2 board"} {
		if gpus := parseAll(t, row); len(gpus) != 0 {
			t.Fatalf("%q parsed to %+v", row, gpus)
		}
	}
}

func TestAnArmMaliGPUIsFoundByItsDriver(t *testing.T) {
	// An RK3588 under the vendor's mali driver; a board under mainline
	// panthor, whose devfreq offers no load and which has no gpuinfo; and one
	// whose thermal zone is missing.
	gpus := parseAll(t, `gop-gpu-mali fb000000.gpu mali 37 46230 Mali-G610 4 cores r0p0 0xA867
gop-gpu-mali fb000000.gpu panthor - 45000
gop-gpu-mali 13000000.gpu mali 120 - Mali-G57 MC3`)
	if len(gpus) != 3 {
		t.Fatalf("parsed %+v", gpus)
	}
	if g := gpus[0]; g.Vendor != "Arm" || g.Index != 0 || g.Name != "Mali-G610 (4 cores)" || g.UtilPercent != 37 || g.TemperatureC != 46.23 || g.PowerWatts >= 0 || g.MemoryKnown {
		t.Fatalf("vendor driver GPU = %+v", g)
	}
	// The mainline GPU is listed though its load is unknown.
	if g := gpus[1]; g.Vendor != "Arm" || g.Index != 1 || g.Name != "Arm Mali GPU (panthor)" || g.UtilPercent >= 0 || g.TemperatureC != 45 {
		t.Fatalf("panthor GPU = %+v", g)
	}
	if g := gpus[2]; g.Index != 2 || g.Name != "Mali-G57 MC3" || g.UtilPercent != 100 || g.TemperatureC >= 0 {
		t.Fatalf("GPU without the core count = %+v", g)
	}
	for _, row := range []string{"gop-gpu-mali", "gop-gpu-mali fb000000.gpu mali", "gop-gpu-mali fb000000.gpu mali 1", "gop-gpu-mali fb000000.gpu mali x 1 Mali"} {
		if gpus := parseAll(t, row); len(gpus) != 0 {
			t.Fatalf("%q parsed to %+v", row, gpus)
		}
	}
}
func TestGPUProcessesStayUnknownUntilTheQueryAnswers(t *testing.T) {
	gpus := parseAll(t, string(nvidiaLines(nvidiaTwoGPUs)))
	gpus = attachNvidiaProcesses(gpus, nil, false)
	if gpus[0].ProcessesKnown || gpus[1].ProcessesKnown {
		t.Fatalf("a skipped process query was recorded as known: %+v", gpus)
	}
	gpus = attachNvidiaProcesses(gpus, nil, true)
	if !gpus[0].ProcessesKnown || !gpus[1].ProcessesKnown {
		t.Fatalf("an answered query with no processes was not recorded: %+v", gpus)
	}
}

func TestProbeReportsWhetherTheProcessQueryAnswered(t *testing.T) {
	dir := t.TempDir()
	failing := `#!/bin/sh
case "$*" in
*--query-compute-apps*) echo "NVIDIA-SMI has failed" >&2; exit 1 ;;
*) printf '0, GPU-A, NVIDIA RTX 4090, 10, 1, 2, 30, 10, 20, 30\n' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte(failing), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := probe(t, dir)
	if strings.Contains(lines, gpuNvidiaProcessOK) {
		t.Fatalf("a failed process query emitted the answered marker: %q", lines)
	}
	if !strings.Contains(lines, gpuNvidiaPrefix+"0, GPU-A") {
		t.Fatalf("the GPU line was lost when the process query failed: %q", lines)
	}
	answering := strings.Replace(failing, `echo "NVIDIA-SMI has failed" >&2; exit 1`, "exit 0", 1)
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte(answering), 0o755); err != nil {
		t.Fatal(err)
	}
	if lines := probe(t, dir); !strings.Contains(lines, gpuNvidiaProcessOK) {
		t.Fatalf("an answered process query emitted no marker: %q", lines)
	}
}

func writeFakeTool(t *testing.T, dir, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestProbeReadsIxsmiAndItsProcessTable(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "ixsmi", `#!/bin/sh
case "$*" in
*--query-gpu*)
	printf '0, TY1200, 0, 28364, 32768, 31, 23\n' ;;
*)
	cat <<'EOF'
`+iluvatarPlainProcesses+`
EOF
	;;
esac
`)
	lines := probe(t, dir)
	var gpus []GPU
	for _, gpu := range parseAll(t, lines) {
		if gpu.Vendor == "Iluvatar" {
			gpus = append(gpus, gpu)
		}
	}
	if len(gpus) != 1 || gpus[0].Name != "TY1200" || gpus[0].PowerWatts != 23 || gpus[0].MemoryUsedBytes != 28364<<20 || gpus[0].TemperatureC != 31 {
		t.Fatalf("probe output %q parsed to %+v", lines, gpus)
	}
	if !strings.Contains(lines, gpuIluvatarProcessOK) || !strings.Contains(lines, gpuIluvatarProcessPrefix+"0 9983 VLLM::EngineCore 28276") {
		t.Fatalf("process table was not extracted: %q", lines)
	}
}

func TestIxsmiRequiresACompleteProcessTableAndLimitsEachCard(t *testing.T) {
	rows := strings.Split(iluvatarPlainProcesses, "\n")
	header := strings.Join(rows[:4], "\n") + "\n"
	for _, tt := range []struct {
		name, table string
		known       bool
		count       int
	}{
		{"title only", rows[1], false, 0},
		{"truncated", header + rows[4], false, 0},
		{"unknown columns", strings.Replace(iluvatarPlainProcesses, "PID", "Other", 1), false, 0},
		{"malformed", header + "| driver error |\n" + rows[5], false, 0},
		{"empty", header + rows[5], true, 0},
		{"unreported card", header + "| 99 42 ghost 5 |\n" + rows[5], true, 0},
		{"busy first card", header + strings.Repeat(rows[4]+"\n", MaxGPUs*MaxGPUProcesses) + "| 2 42 python train.py N/A |\n" + rows[5], true, MaxGPUProcesses + 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFakeTool(t, dir, "ixsmi", `#!/bin/sh
case "$*" in
*--query-gpu*)
	printf '0, TY1200, 0, 28364, 32768, 31, 23\n2, TY1200, 0, 50, 32768, 31, 23\n' ;;
*)
	cat <<'EOF'
`+tt.table+`
EOF
	;;
esac
`)
			lines := probe(t, dir)
			if known, count := strings.Contains(lines, gpuIluvatarProcessOK), strings.Count(lines, gpuIluvatarProcessPrefix); known != tt.known || count != tt.count {
				t.Fatalf("known = %v, emitted %d rows", known, count)
			}
			if tt.count > 0 && !strings.Contains(lines, gpuIluvatarProcessPrefix+"2 42 python train.py N/A") {
				t.Fatal("missing process with unknown memory on GPU 2")
			}
		})
	}
}

func TestProbeFallsBackToTheOlderIxsmiPowerField(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "ixsmi", `#!/bin/sh
case "$*" in
*--query-gpu=*gpu.power.draw*)
	echo 'Field "gpu.power.draw" is not a valid field to query.' >&2
	exit 1 ;;
*--query-gpu=*power.draw*)
	printf '0, TY1200, 7, 100, 32768, 31, 23\n' ;;
esac
`)
	lines := probe(t, dir)
	if !strings.Contains(lines, gpuIluvatarPrefix+"0, TY1200, 7, 100, 32768, 31, 23") {
		t.Fatalf("the fallback query lost the GPU line: %q", lines)
	}
}

func TestProbeLeavesIluvatarProcessesUnknownWhenIxsmiFails(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "ixsmi", `#!/bin/sh
case "$*" in
*--query-gpu*)
	printf '0, TY1200, 0, 28364, 32768, 31, 23\n' ;;
*)
	echo "failed" >&2
	exit 1 ;;
esac
`)
	lines := probe(t, dir)
	if strings.Contains(lines, gpuIluvatarProcessOK) || strings.Contains(lines, gpuIluvatarProcessPrefix) {
		t.Fatalf("a failed plain query emitted process lines: %q", lines)
	}
	if !strings.Contains(lines, gpuIluvatarPrefix+"0, TY1200") {
		t.Fatalf("the GPU line was lost when the process table failed: %q", lines)
	}
}

func TestProbeDoesNotClaimIluvatarProcessesWithoutTheTable(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "ixsmi", `#!/bin/sh
case "$*" in
*--query-gpu*)
	printf '0, TY1200, 0, 28364, 32768, 31, 23\n' ;;
*)
	printf 'driver output changed\n' ;;
esac
`)
	lines := probe(t, dir)
	if strings.Contains(lines, gpuIluvatarProcessOK) || strings.Contains(lines, gpuIluvatarProcessPrefix) {
		t.Fatalf("output without a Processes table emitted process lines: %q", lines)
	}
	if !strings.Contains(lines, gpuIluvatarPrefix+"0, TY1200") {
		t.Fatalf("the GPU line was lost: %q", lines)
	}
}

func TestProbeSkipsTheIluvatarProcessTableWhenTheQueryFails(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "ixsmi", `#!/bin/sh
case "$*" in
*--query-gpu*)
	exit 1 ;;
*)
	cat <<'EOF'
`+iluvatarPlainProcesses+`
EOF
	;;
esac
`)
	lines := probe(t, dir)
	if strings.Contains(lines, gpuIluvatarProcessOK) || strings.Contains(lines, gpuIluvatarProcessPrefix) {
		t.Fatalf("a failed GPU query still read the process table: %q", lines)
	}
}
