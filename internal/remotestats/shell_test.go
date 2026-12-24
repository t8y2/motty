package remotestats

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func TestLinuxDiskCollectionThroughLoginShells(t *testing.T) {
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		dir := t.TempDir()
		for name, contents := range map[string]string{
			"diskstats": "8 1 sda1 1 0 100062690 0 1 0 31164224 0\n8 16 sdb 1 0 107524570 0 1 0 124634976 0\n",
			"mountinfo": "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n2 0 8:16 / /mnt/ssd rw - ext4 /dev/sdb rw\n",
			"df":        "#!/bin/sh\ncat <<'ROWS'\nFilesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 29614060 19273152 8811260 69% /\n/dev/sdb 245024372 125400036 107104700 54% /mnt/ssd\n//nas/Team Share 2024 976762584 488381292 488381292 50% /mnt/team share\nROWS\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0700); err != nil {
				t.Fatal(err)
			}
		}
		// Keep the production awk intact, using deterministic kernel and df input.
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
