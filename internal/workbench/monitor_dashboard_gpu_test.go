package workbench

import (
	"testing"

	"motty/internal/monitoring"
	"motty/internal/remotestats"
)

func TestDashboardGPUSingleCardIgnoresRememberedMultiView(t *testing.T) {
	first := remotestats.GPU{Vendor: "NVIDIA", Index: 0, UUID: "GPU-A"}
	r := &dashboardRow{
		gpuAll: true,
		snapshot: monitoring.Snapshot{
			GPUs:   []monitoring.GPUHistory{{Device: first, Present: true}},
			Sample: remotestats.Sample{GPUs: []remotestats.GPU{first}},
		},
	}
	if dashboardGPUAllActive(r) {
		t.Fatal("one card painted the stacked multi-GPU view")
	}
	r.snapshot.GPUs = append(r.snapshot.GPUs, monitoring.GPUHistory{Device: remotestats.GPU{Vendor: "NVIDIA", Index: 1, UUID: "GPU-B"}})
	if !dashboardGPUAllActive(r) {
		t.Fatal("two cards did not keep the multi-GPU view")
	}
}

func TestDashboardGPUProcessesUnknownWhenProbeDidNotAnswer(t *testing.T) {
	gpu := remotestats.GPU{Vendor: "NVIDIA", Index: 0, UUID: "GPU-A"}
	r := &dashboardRow{snapshot: monitoring.Snapshot{Sample: remotestats.Sample{GPUs: []remotestats.GPU{gpu}}}}
	if _, known := dashboardGPUProcesses(r, gpu); known {
		t.Fatal("a skipped process query was reported as known with no processes")
	}
	gpu.ProcessesKnown = true
	r.snapshot.Sample.GPUs[0] = gpu
	if _, known := dashboardGPUProcesses(r, gpu); !known {
		t.Fatal("an answered process query was reported as unknown")
	}
}
