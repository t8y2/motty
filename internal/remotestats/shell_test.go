package remotestats

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Execute the SSH command through real login shells, including fish's distinct
// single-quote rules. Missing optional shells do not skip the /bin/sh coverage.
func monitorLoginShells(t *testing.T, check func(*testing.T, string, []string)) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires remote Unix shells")
	}
	for _, name := range []string{"/bin/sh", "bash", "zsh", "fish"} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s unavailable", name)
			}
			var args []string
			switch filepath.Base(name) {
			case "bash":
				args = []string{"--noprofile", "--norc"}
			case "zsh":
				args = []string{"-f", "-o", "nomatch"}
			case "fish":
				args = []string{"--no-config"}
			}
			check(t, shell, args)
		})
	}
}

func TestLinuxShellCommandPreservesScriptBytes(t *testing.T) {
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		for name, payload := range map[string]string{
			"sampler":        command,
			"details":        detailsCommand,
			"metacharacters": "中文 ' \" \\ \\\\ \\\\' $HOME $(exit 9) `exit 8` * ? [abc]\n\\\n",
		} {
			t.Run(name, func(t *testing.T) {
				// The inner POSIX script prints the payload literally. The outer shell
				// must neither expand it nor consume any of its quoting or backslashes.
				script := "printf '%s' '" + strings.ReplaceAll(payload, "'", `'\''`) + "'"
				ctx, cancel := context.WithTimeout(context.Background(), statsWait())
				defer cancel()
				output, err := exec.CommandContext(ctx, shell, append(args, "-c", linuxShellCommand(script))...).CombinedOutput()
				if err != nil {
					t.Fatalf("command failed: %v: %s", err, output)
				}
				if string(output) != payload {
					t.Fatalf("script changed through %s: got %q, want %q", shell, output, payload)
				}
			})
		}
	})
}

// runLinuxDiskCollector runs the production disk collector with fixture
// kernel files and df output, keeping the row parsing and dedupe intact.
func runLinuxDiskCollector(t *testing.T, shell string, args []string, diskstats, mountinfo, df string) string {
	t.Helper()
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"diskstats": diskstats,
		"mountinfo": mountinfo,
		"df":        "#!/bin/sh\ncat <<'ROWS'\n" + df + "ROWS\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	start := strings.Index(detailsCommand, "$df_cmd 2>/dev/null")
	end := strings.Index(detailsCommand, "\nawk 'NR>2")
	if start < 0 || end <= start {
		t.Fatal("disk collector boundaries missing")
	}
	script := "df_cmd='" + filepath.Join(dir, "df") + "'\n" + detailsCommand[start:end]
	script = strings.NewReplacer("/proc/diskstats", filepath.Join(dir, "diskstats"), "/proc/self/mountinfo", filepath.Join(dir, "mountinfo")).Replace(script)
	ctx, cancel := context.WithTimeout(context.Background(), statsWait())
	defer cancel()
	output, err := exec.CommandContext(ctx, shell, append(args, "-c", linuxShellCommand(script))...).CombinedOutput()
	if err != nil {
		t.Fatalf("disk collector failed: %v: %s", err, output)
	}
	return string(output)
}

func TestLinuxDiskCollectionThroughLoginShells(t *testing.T) {
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		output := runLinuxDiskCollector(t, shell, args,
			"8 1 sda1 1 0 100062690 0 1 0 31164224 0\n8 16 sdb 1 0 107524570 0 1 0 124634976 0\n",
			"1 0 8:1 / / rw - ext4 /dev/sda1 rw\n2 0 8:16 / /mnt/ssd rw - ext4 /dev/sdb rw\n",
			"Filesystem 1024-blocks Used Available Capacity Mounted on\n"+
				"/dev/sda1 29614060 19273152 8811260 69% /\n"+
				"/dev/sdb 245024372 125400036 107104700 54% /mnt/ssd\n"+
				"//nas/Team Share 2024 976762584 488381292 488381292 50% /mnt/team share\n")
		details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), output...))
		if err != nil || len(details.Disks) != 3 {
			t.Fatalf("disks missing: %+v, %v; output: %s", details, err, output)
		}
		for i, want := range []struct {
			path    string
			percent float64
			total   uint64
			io      bool
		}{{"/", 69, 29614060 << 10, true}, {"/mnt/ssd", 54, 245024372 << 10, true}, {"/mnt/team share", 50, 976762584 << 10, false}} {
			disk := details.Disks[i]
			if disk.Path != want.path || disk.Percent != want.percent || disk.Total != want.total || disk.Virtual || disk.ioCounters != want.io {
				t.Fatalf("disk %d = %+v, want %+v", i, disk, want)
			}
		}
	})
}

// Docker mounts each container root as an overlay over the host filesystem, so
// every container repeats the disk it lives on. Bind mounts and btrfs
// subvolumes share a device number the same way. A row is dropped only when
// its backing filesystem was already listed: distinct filesystems that happen
// to have identical capacity stay, and a container guest's overlay root, whose
// backing path is outside its mount namespace, remains the primary disk.
func TestLinuxDiskDeduplicatesSharedBackingFilesystems(t *testing.T) {
	const header = "Filesystem 1024-blocks Used Available Capacity Mounted on\n"
	cases := []struct {
		name, diskstats, mountinfo, df string
		want                           map[string]bool // path -> virtual; absent means dropped
		wantIO                         map[string]bool
	}{
		{
			name:      "docker overlays and bind mounts",
			diskstats: "8 1 sda1 1 0 100 0 1 0 31164224 0\n8 16 sdb 1 0 100 0 1 0 124634976 0\n8 32 sdc 1 0 100 0 1 0 10 0\n",
			mountinfo: "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n" +
				"2 1 8:16 / /mnt/ssd rw - ext4 /dev/sdb rw\n" +
				"3 1 8:1 / /mnt/root rw - ext4 /dev/sda1 rw\n" +
				"4 1 8:32 / /var/lib/docker rw - xfs /dev/sdc rw\n" +
				"5 1 0:55 / /var/lib/docker/overlay2/a/merged rw - overlay overlay rw,lowerdir=/var/lib/docker/overlay2/l/A,upperdir=/var/lib/docker/overlay2/a/diff,workdir=/var/lib/docker/overlay2/a/work\n" +
				"6 1 0:56 / /var/lib/docker/overlay2/b/merged rw - overlay overlay rw,lowerdir=/var/lib/docker/overlay2/l/B,upperdir=/var/lib/docker/overlay2/b/diff,workdir=/var/lib/docker/overlay2/b/work\n" +
				"7 1 0:57 / /var/lib/docker/overlay2/x/merged rw - overlay overlay rw,lowerdir=/l/X,upperdir=/var/lib/docker/overlay2/x/diff,workdir=/var/lib/docker/overlay2/x/work\n" +
				"8 1 0:58 / /var/lib/containers/z/merged rw - overlay overlay rw,lowerdir=/var/lib/containers/l/Z,upperdir=/var/lib/containers/z/diff,workdir=/var/lib/containers/z/work\n",
			df: header +
				// Overlay rows arrive first to prove the backing filesystem row
				// replaces them rather than the other way around; z backs onto /.
				"overlay 29614060 19273152 8811260 69% /var/lib/containers/z/merged\n" +
				"overlay 55738368 13000000 42738368 25% /var/lib/docker/overlay2/x/merged\n" +
				"overlay 50000000 10000000 40000000 20% /var/lib/docker/overlay2/a/merged\n" +
				"/dev/sda1 29614060 19273152 8811260 69% /\n" +
				"/dev/sdc 50000000 10000000 40000000 20% /var/lib/docker\n" +
				"/dev/sda1 29614060 19273152 8811260 69% /mnt/root\n" +
				"overlay 50000000 10000000 40000000 20% /var/lib/docker/overlay2/b/merged\n" +
				"//nas/Team Share 2024 976762584 488381292 488381292 50% /mnt/team share\n" +
				"/dev/sdb 245024372 125400036 107104700 54% /mnt/ssd\n",
			want:   map[string]bool{"/": false, "/mnt/ssd": false, "/var/lib/docker": false, "/mnt/team share": false},
			wantIO: map[string]bool{"/": true, "/mnt/ssd": true, "/var/lib/docker": true, "/mnt/team share": false},
		},
		{
			name:      "equal capacity distinct devices",
			diskstats: "8 48 sdd 1 0 100 0 1 0 10 0\n8 64 sde 1 0 100 0 1 0 10 0\n",
			mountinfo: "1 0 8:48 / /data/a rw - ext4 /dev/sdd rw\n2 1 8:64 / /data/b rw - ext4 /dev/sde rw\n",
			df: header +
				"/dev/sdd 1000000 250000 750000 25% /data/a\n" +
				"/dev/sde 1000000 250000 750000 25% /data/b\n",
			want: map[string]bool{"/data/a": false, "/data/b": false},
		},
		{
			name:      "container root overlay",
			diskstats: "8 1 sda1 1 0 100 0 1 0 10 0\n",
			mountinfo: "1 0 0:77 / / rw - overlay overlay rw,lowerdir=/l,upperdir=/host/upper,workdir=/host/work\n" +
				"2 1 8:1 / /etc/hosts rw - ext4 /dev/sda1 rw\n" +
				"3 1 0:78 /app/tool /usr/local/bin/tool ro - overlay overlay rw,lowerdir=/l2,upperdir=/outside/tool,workdir=/outside/toolwork\n" +
				"4 1 0:79 / /mnt/scratch rw - overlay overlay rw,lowerdir=/l3,upperdir=/outside/scratch,workdir=/outside/scratchwork\n",
			df: header +
				// The container's root and a host-mounted tool share the same
				// backing storage; both are outside this namespace and only
				// statfs capacity ties them together.
				"/usr/local/bin/tool 55738368 13000000 42738368 25% /usr/local/bin/tool\n" +
				"overlay 55738368 13000000 42738368 25% /\n" +
				"overlay 100000000 10000000 90000000 10% /mnt/scratch\n" +
				"/dev/sda1 55738368 13000000 42738368 25% /etc/hosts\n",
			want: map[string]bool{"/": false, "/mnt/scratch": false, "/etc/hosts": true},
		},
		{
			name:      "overlay root with visible backing mount",
			diskstats: "8 1 sdb 1 0 100 0 1 0 10 0\n",
			mountinfo: "1 0 0:80 / / rw - overlay overlay rw,lowerdir=/l,upperdir=/host/upper,workdir=/host/work\n" +
				"2 1 8:17 / /host rw - ext4 /dev/sdb rw\n",
			df: header +
				"overlay 55738368 13000000 42738368 25% /\n" +
				"/dev/sdb 55738368 13000000 42738368 25% /host\n",
			want:   map[string]bool{"/": false},
			wantIO: map[string]bool{"/": false},
		},
	}
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				output := runLinuxDiskCollector(t, shell, args, tc.diskstats, tc.mountinfo, tc.df)
				details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), output...))
				if err != nil {
					t.Fatalf("parse failed: %v; output: %s", err, output)
				}
				got := make(map[string]Disk, len(details.Disks))
				for _, disk := range details.Disks {
					got[disk.Path] = disk
				}
				if len(got) != len(tc.want) {
					t.Fatalf("disks = %+v, want %v; output: %s", details.Disks, tc.want, output)
				}
				for path, virtual := range tc.want {
					disk, ok := got[path]
					if !ok {
						t.Errorf("disk %q missing; got %+v", path, details.Disks)
						continue
					}
					if disk.Virtual != virtual {
						t.Errorf("disk %q virtual = %v, want %v", path, disk.Virtual, virtual)
					}
					if wantIO, checked := tc.wantIO[path]; checked && disk.ioCounters != wantIO {
						t.Errorf("disk %q ioCounters = %v, want %v", path, disk.ioCounters, wantIO)
					}
				}
			})
		}
	})
}

func TestLinuxMonitorSamplesThroughFishWithoutGPUFiles(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish unavailable")
	}
	checkLinuxMonitorSamples(t, fish, "--no-config")
}

// macOS reports the path of the executable, which is often longer than the
// name a process row may have.
func TestDarwinProcessesAreNamedByTheirExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	ps := `#!/bin/sh
cat <<'ROWS'
  PID  %CPU %MEM    RSS COMM
  612  12.5  1.9 321000 /Applications/Google Chrome.app/Contents/Frameworks/Google Chrome Framework.framework/Versions/143.0.7499.41/Helpers/Google Chrome Helper (Renderer).app/Contents/MacOS/Google Chrome Helper (Renderer)
  700   0.0  0.1   4000 -zsh
ROWS
`
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), statsWait())
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", darwinProcessesCommand)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), output...))
	if err != nil || len(details.Processes) != 2 {
		t.Fatalf("processes = %+v, %v; output: %s", details.Processes, err, output)
	}
	for i, want := range []string{"Google Chrome Helper (Renderer)", "-zsh"} {
		if got := details.Processes[i].Name; got != want {
			t.Errorf("process %d is called %q, want %q", i, got, want)
		}
	}
}

// Kernels before 3.14 have no MemAvailable row. The breakdown then estimates it
// the way the sampler does, rather than reporting no memory at all.
func TestLinuxMemoryBreakdownWithoutMemAvailable(t *testing.T) {
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		const rows = "MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 300 kB\nSwapTotal: 200 kB\nSwapFree: 150 kB\nShmem: 40 kB\nSReclaimable: 30 kB\n"
		for name, test := range map[string]struct {
			meminfo   string
			available uint64
		}{
			"reported":  {rows + "MemAvailable: 600 kB\n", 600 << 10},
			"estimated": {rows, 440 << 10},
			"all shmem": {strings.Replace(rows, "Shmem: 40", "Shmem: 900", 1), 0},
		} {
			t.Run(name, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "meminfo")
				if err := os.WriteFile(file, []byte(test.meminfo), 0o600); err != nil {
					t.Fatal(err)
				}
				start := strings.Index(processesCommand, "awk '\n/MemTotal")
				if start < 0 {
					t.Fatal("memory breakdown not found")
				}
				script := strings.ReplaceAll(processesCommand[start:], "/proc/meminfo", file)
				ctx, cancel := context.WithTimeout(context.Background(), statsWait())
				defer cancel()
				output, err := exec.CommandContext(ctx, shell, append(args, "-c", linuxShellCommand(script))...).CombinedOutput()
				if err != nil {
					t.Fatalf("command failed: %v: %s", err, output)
				}
				details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\t2.6.32\n"), output...))
				if err != nil {
					t.Fatal(err)
				}
				want := MemoryDetail{Total: 1000 << 10, Available: test.available, Free: 100 << 10,
					Buffers: 50 << 10, Cached: 300 << 10, SwapTotal: 200 << 10, SwapFree: 150 << 10}
				if details.Memory != want {
					t.Fatalf("memory = %+v, want %+v (output %q)", details.Memory, want, output)
				}
			})
		}
	})
}

// The ps of BusyBox rejects the columns and --sort, and some builds ignore the
// arguments and print their own table. Only a procps header selects its table.
func TestLinuxProcessTableFormats(t *testing.T) {
	proc := t.TempDir()
	stat := func(pid, name string, user, system, start, pages int) string {
		return fmt.Sprintf("%s (%s) S 1 1 1 0 -1 4194560 9 0 0 0 %d %d 0 0 20 0 1 0 %d 2000000 %d 18446744073709551615 1 1\n", pid, name, user, system, start, pages)
	}
	for file, text := range map[string]string{
		"uptime":     "1000.00 900.00\n",
		"meminfo":    "MemTotal: 1000000 kB\nMemFree: 100000 kB\nMemAvailable: 600000 kB\nBuffers: 0 kB\nCached: 0 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n",
		"self/smaps": "00400000-00401000 r-xp 00000000 00:00 0\nRss: 4 kB\nKernelPageSize:       16 kB\n",
		"1/stat":     stat("1", "init", 100, 100, 0, 100),
		"20/stat":    stat("20", "a (b) c", 30000, 10000, 20000, 6250),
		"30/stat":    stat("30", "started now", 50, 0, 99990, 10),
	} {
		path := filepath.Join(proc, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fallback := []Process{
		{PID: 20, Name: "a (b) c", CPUPercent: 50, MemoryPercent: 10, MemoryBytes: 100000 << 10},
		{PID: 1, Name: "init", CPUPercent: 0.2, MemoryPercent: 0.2, MemoryBytes: 1600 << 10},
		{PID: 30, Name: "started now", MemoryBytes: 160 << 10},
	}
	for _, test := range []struct {
		name string
		ps   string
		want []Process
	}{
		{
			name: "procps",
			ps:   "echo '  PID %CPU %MEM   RSS COMMAND'; echo '   40 65.0  1.6 16000 worker pool'",
			want: []Process{{PID: 40, Name: "worker pool", CPUPercent: 65, MemoryPercent: 1.6, MemoryBytes: 16000 << 10}},
		},
		{
			name: "busybox-rejected",
			ps:   "echo 'ps: unrecognized option: sort=-pcpu' >&2; exit 1",
			want: fallback,
		},
		{
			name: "busybox-ignored",
			ps:   "echo '  PID USER       VSZ STAT COMMAND'; echo '    1 root      1160 S    init --format=%CPU'",
			want: fallback,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
				bin := t.TempDir()
				if err := os.WriteFile(filepath.Join(bin, "ps"), []byte("#!/bin/sh\n"+test.ps+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), statsWait())
				defer cancel()
				script := strings.ReplaceAll(processesCommand, "/proc/", proc+"/")
				cmd := exec.CommandContext(ctx, shell, append(args, "-c", linuxShellCommand(script))...)
				cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("command failed: %v: %s", err, output)
				}
				details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), output...))
				if err != nil || !slices.Equal(details.Processes, test.want) {
					t.Fatalf("processes = %+v, %v, want %+v; output: %s", details.Processes, err, test.want, output)
				}
			})
		})
	}
}
