package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseContainerUsagesReadsDockerStatsFigures(t *testing.T) {
	output := "" +
		"0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5\n" +
		"c3c3c3c3c3c3|0.00%|0B / 7.6GiB|0.00%|0B / 0B|0B / 0B|1\n"
	usages, err := ParseContainerUsages([]byte(output))
	if err != nil {
		t.Fatal(err)
	}
	if len(usages) != 2 {
		t.Fatalf("got %d usages, want 2", len(usages))
	}
	first := usages[0]
	if first.ID != "0f1e2d3c4b5a" || first.CPUPercent != 1.25 ||
		first.MemoryUsed != "12.5MiB" || first.MemoryLimit != "7.6GiB" || first.MemoryPercent != 0.16 ||
		first.NetIO != "1.2kB / 648B" || first.BlockIO != "0B / 0B" || first.PIDs != "5" {
		t.Fatalf("usage = %+v", first)
	}
	if usages[1].CPUPercent != 0 || usages[1].MemoryUsed != "0B" {
		t.Fatalf("zero usage = %+v", usages[1])
	}
}

// The first row is what Docker 29.1.3 printed for a container that
// was removed while the sample was taken.
func TestParseContainerUsagesSkipsContainersWithoutAReading(t *testing.T) {
	output := "" +
		"|--|-- / --|--|--|--|--\n" +
		"0f1e2d3c4b5a|--|-- / --|--|--|--|--\n" +
		"c3c3c3c3c3c3|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5\n"
	usages, err := ParseContainerUsages([]byte(output))
	if err != nil {
		t.Fatal(err)
	}
	if len(usages) != 1 || usages[0].ID != "c3c3c3c3c3c3" || usages[0].CPUPercent != 1.25 {
		t.Fatalf("usages = %+v, want only c3c3c3c3c3c3", usages)
	}
}

func TestParseContainerUsagesRejectsMalformedLines(t *testing.T) {
	for _, line := range []string{
		"0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B",      // no PIDs
		"0f1e2d3c4b5a|1.25|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5",     // CPU without its percent sign
		"0f1e2d3c4b5a|1.25%|12.5MiB|0.16%|1.2kB / 648B|0B / 0B|5",             // usage without a limit
		"0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB|0B / 0B|5",           // network I/O without its pair
		"0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|many", // PIDs not a number
		"web|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5",             // not a container ID
	} {
		if _, err := ParseContainerUsages([]byte(line + "\n")); !errors.Is(err, ErrMalformed) {
			t.Errorf("line %q: err = %v, want ErrMalformed", line, err)
		}
	}
}

func TestContainerNetIOBytesSumsBothDirections(t *testing.T) {
	cases := []struct {
		in   string
		want uint64
		ok   bool
	}{
		{"1kB / 648B", 1000 + 648, true},
		{"0B / 0B", 0, true},
		{"999kB / 0B", 999_000, true},
		{"1MB / 0B", 1_000_000, true},
		{"2GB / 1GB", 3_000_000_000, true},
		{"512MiB / 256MiB", (512 + 256) << 20, true},
		{"648B", 0, false},
		{"1.2kB / nope", 0, false},
		{"-1B / 0B", 0, false},
	}
	for _, c := range cases {
		got, ok := ContainerNetIOBytes(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ContainerNetIOBytes(%q) = %d, %t; want %d, %t", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestContainerUsagesReportsAMissingDockerCLI(t *testing.T) {
	runner := &fixedRunner{output: "sh: 1: docker: not found", err: errors.New("exit status 127")}
	if _, err := ContainerUsages(context.Background(), runner); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("err = %v, want ErrNoContainerRuntime", err)
	}
	if !strings.HasPrefix(runner.asked, "docker stats --no-stream ") {
		t.Fatalf("asked %q", runner.asked)
	}
}

func TestContainerUsageOfSamplesOneContainer(t *testing.T) {
	runner := &fixedRunner{output: "0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5\n"}
	usage, known, err := ContainerUsageOf(context.Background(), runner, "0f1e2d3c4b5a")
	if err != nil || !known {
		t.Fatalf("usage = %+v, known = %v, err = %v", usage, known, err)
	}
	if usage.CPUPercent != 1.25 || usage.MemoryUsed != "12.5MiB" || usage.PIDs != "5" {
		t.Fatalf("usage = %+v", usage)
	}
	// The sample is narrowed to the one container the details show.
	if want := "docker stats --no-stream "; !strings.HasPrefix(runner.asked, want) ||
		!strings.HasSuffix(strings.TrimSuffix(runner.asked, " 2>&1"), " 0f1e2d3c4b5a") {
		t.Fatalf("asked %q", runner.asked)
	}
}

func TestContainerUsageOfReportsAStoppedContainerAsAbsent(t *testing.T) {
	// docker stats prints nothing for a container that is not running.
	runner := &fixedRunner{}
	if _, known, err := ContainerUsageOf(context.Background(), runner, "0f1e2d3c4b5a"); known || err != nil {
		t.Fatalf("known = %v, err = %v, want an absent sample", known, err)
	}
}

func TestContainerUsageOfRejectsSomethingThatIsNotAnID(t *testing.T) {
	runner := &fixedRunner{}
	if _, _, err := ContainerUsageOf(context.Background(), runner, "shop-api; rm -rf /"); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
	if runner.asked != "" {
		t.Fatalf("the malformed id still ran %q", runner.asked)
	}
}
