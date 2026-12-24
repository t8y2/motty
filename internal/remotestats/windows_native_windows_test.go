//go:build windows

package remotestats

import (
	"testing"
	"time"
)

func TestWindowsLocalMonitorSamplesInProcess(t *testing.T) {
	worker := StartWindows(Local{}, nil, 1)
	if _, ok := worker.runner.(*windowsNativeRunner); !ok {
		t.Fatalf("local Windows monitor runs %T instead of sampling in process", worker.runner)
	}
	select {
	case result := <-worker.Results():
		if result.Err != nil {
			t.Fatalf("native sampler failed: %v", result.Err)
		}
		if result.Sample.MemoryTotalBytes == 0 || result.Sample.MemoryUsedBytes > result.Sample.MemoryTotalBytes {
			t.Fatalf("implausible memory reading: %+v", result.Sample)
		}
		if result.Sample.UptimeSeconds <= 0 {
			t.Fatalf("missing uptime: %+v", result.Sample)
		}
		if result.Sample.CPUUnavailable || len(result.Sample.Cores) == 0 {
			t.Fatalf("CPU cores unavailable: %+v", result.Sample)
		}
		if result.Details == nil || result.Details.Kernel == "" || result.Details.CPUCount <= 0 || result.Details.CPUPhysicalCount <= 0 || result.Details.CPUPhysicalCount > result.Details.CPUCount {
			t.Fatalf("implausible computer details: %+v", result.Details)
		}
		if len(result.Details.Disks) == 0 {
			t.Fatal("no fixed disks reported")
		}
		for _, disk := range result.Details.Disks {
			if disk.Total == 0 || disk.Available > disk.Total {
				t.Fatalf("implausible disk reading: %+v", disk)
			}
		}
	case <-time.After(15 * time.Second):
		worker.Close()
		t.Fatal("native Windows sampler produced no reading")
	}
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("native Windows sampler did not stop")
	}
}
