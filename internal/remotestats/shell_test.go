package remotestats

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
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

// diskCollectorOptions drives the production Linux disk section between
// `df_cmd=` and the network awk with fake df (and optionally timeout) tools on
// PATH. Fake df bodies run under /bin/sh and log each invocation's arguments to
// df-calls.log so tests can prove local -l and network probes really ran.
type diskCollectorOptions struct {
	diskstats     string
	mountinfo     string
	dfScript      string
	timeoutScript string
	// isolatedPath restricts PATH inside the script to its bin dir, which holds
	// wrappers for the non-timeout core tools plus fake df and fake timeout (if
	// set) but no system timeout. The original PATH is in MOTTY_TEST_REAL_PATH.
	isolatedPath bool
}

func runDiskCollector(t *testing.T, shell string, args []string, opts diskCollectorOptions) (string, time.Duration, string) {
	t.Helper()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	for _, d := range []string{binDir, filepath.Join(dir, "tmp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"diskstats":                opts.diskstats,
		"mountinfo":                opts.mountinfo,
		filepath.Join("bin", "df"): "#!/bin/sh\nprintf '%s|' \"$@\" >> df-calls.log\n" + opts.dfScript + "\n",
	}
	if opts.timeoutScript != "" {
		files[filepath.Join("bin", "timeout")] = "#!/bin/sh\nprintf '%s|' \"$@\" >> timeout-calls.log\n" + opts.timeoutScript + "\n"
	}
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if opts.isolatedPath {
		// Real tools are reached through wrappers that restore the original
		// PATH; timeout deliberately gets no wrapper.
		for _, tool := range []string{"awk", "cat", "rm", "mktemp", "date", "sleep"} {
			body := "#!/bin/sh\nPATH=\"$MOTTY_TEST_REAL_PATH\"\nexport PATH\nexec " + tool + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(binDir, tool), []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	start := strings.Index(detailsCommand, "df_cmd=")
	end := strings.Index(detailsCommand, "\nawk 'NR>2")
	if start < 0 || end <= start {
		t.Fatal("disk collector boundaries missing")
	}
	script := "TMPDIR=$(pwd)/tmp\nexport TMPDIR\n"
	if opts.isolatedPath {
		script += "MOTTY_TEST_REAL_PATH=$PATH\nexport MOTTY_TEST_REAL_PATH\nPATH=bin\nexport PATH\n"
	}
	script += strings.NewReplacer("/proc/diskstats", "diskstats", "/proc/self/mountinfo", "mountinfo").Replace(detailsCommand[start:end])
	ctx, cancel := context.WithTimeout(context.Background(), statsWait())
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, append(args, "-c", linuxShellCommand(script))...)
	cmd.Dir = dir
	pathEnv := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	if opts.isolatedPath {
		pathEnv = os.Getenv("PATH")
	}
	cmd.Env = append(os.Environ(), "PATH="+pathEnv)
	// Shell job-control messages ("Killed") go to stderr, not into the protocol.
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 15 * time.Second
	started := time.Now()
	err := cmd.Run()
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("disk collector failed: %v: %s (stdout %s)", err, stderr.String(), stdout.String())
	}
	return stdout.String(), elapsed, dir
}

func runLinuxDiskCollector(t *testing.T, shell string, args []string, diskstats, mountinfo, df string) string {
	t.Helper()
	out, _, _ := runDiskCollector(t, shell, args, diskCollectorOptions{
		diskstats: diskstats,
		mountinfo: mountinfo,
		dfScript:  "cat <<'ROWS'\n" + df + "ROWS",
	})
	return out
}

func parseDiskOutput(t *testing.T, output string) map[string]Disk {
	t.Helper()
	details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), output...))
	if err != nil {
		t.Fatalf("parseDetails failed: %v; output: %s", err, output)
	}
	got := make(map[string]Disk, len(details.Disks))
	for _, disk := range details.Disks {
		got[disk.Path] = disk
	}
	return got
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

func requireGNUKillTimeout(t *testing.T) {
	t.Helper()
	timeoutPath, err := exec.LookPath("timeout")
	if err != nil {
		t.Skipf("timeout unavailable: %v", err)
	}
	if err := exec.Command(timeoutPath, "-k", "1", "1", "true").Run(); err != nil {
		t.Skipf("timeout has no -k support: %v", err)
	}
}

// A hung network mount must not take / and the other local disks down with it,
// nor hide another healthy network mount. Exercises the real shell collector,
// timeout and awk with a fake df that only answers local -l calls immediately.
func TestLinuxDiskCollectorKeepsLocalDisksWhenNetworkMountsHang(t *testing.T) {
	const mountinfo = `1 0 8:1 / / rw - ext4 /dev/sda1 rw
2 1 8:16 / /mnt/ssd rw - ext4 /dev/sdb rw
3 1 0:44 / /mnt/nfs-ok rw - nfs4 nas-ok:/export rw
4 1 0:45 / /mnt/nfs-hung rw - nfs4 nas-hung:/export rw
`
	const diskstats = "8 1 sda1 1 0 100 0 1 0 31164224 0\n8 16 sdb 1 0 100 0 1 0 124634976 0\n"
	const localCase = `case " $* " in
    *" -l "*)
        printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' '/dev/sda1 29614060 19273152 8811260 69% /' '/dev/sdb 245024372 125400036 107104700 54% /mnt/ssd'
        exit 0
        ;;
esac
last=
for last in "$@"; do :; done
if [ "$last" = "/mnt/nfs-ok" ]; then
    printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' 'nas-ok:/export 1000000 300000 700000 30% /mnt/nfs-ok'
    exit 0
fi
`
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		requireGNUKillTimeout(t)
		for _, hang := range []struct {
			name, script string
		}{
			{"sleep hangs", "sleep 30\n"},
			{"ignores SIGTERM", "trap '' TERM\nwhile :; do sleep 5; done\n"},
		} {
			t.Run(hang.name, func(t *testing.T) {
				out, elapsed, dir := runDiskCollector(t, shell, args, diskCollectorOptions{
					diskstats: diskstats,
					mountinfo: mountinfo,
					dfScript:  localCase + hang.script,
				})
				if elapsed > 4*time.Second {
					t.Fatalf("collector took %v with a hung network mount; want under 4s", elapsed)
				}
				got := parseDiskOutput(t, out)
				for path, want := range map[string]Disk{
					"/":           {Path: "/", Total: 29614060 << 10, Percent: 69},
					"/mnt/ssd":    {Path: "/mnt/ssd", Total: 245024372 << 10, Percent: 54},
					"/mnt/nfs-ok": {Path: "/mnt/nfs-ok", Total: 1000000 << 10, Percent: 30},
				} {
					disk, ok := got[path]
					if !ok || disk.Total != want.Total || disk.Percent != want.Percent || disk.Virtual {
						t.Errorf("disk %q = %+v (present=%v), want %+v; all: %+v", path, disk, ok, want, got)
					}
				}
				if got["/"].ioCounters != true || got["/mnt/nfs-ok"].ioCounters {
					t.Errorf("ioCounters not preserved for local / or omitted for NFS: %+v", got)
				}
				if _, ok := got["/mnt/nfs-hung"]; ok {
					t.Errorf("hung mount appeared without data: %+v", got["/mnt/nfs-hung"])
				}
				calls, err := os.ReadFile(filepath.Join(dir, "df-calls.log"))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(calls), "-Pk|-l|") || !strings.Contains(string(calls), "-Pk|/mnt/nfs") {
					t.Fatalf("fake df was not exercised for both local -l and network probes:\n%s", calls)
				}
				if entries, err := os.ReadDir(filepath.Join(dir, "tmp")); err != nil || len(entries) != 0 {
					t.Fatalf("probe temp dir was not cleaned up: %v, %v", entries, err)
				}
			})
		}
	})
}

// SMB sources and mount points can both contain spaces (and NFS sources too);
// local and network rows merge, headers repeat and overlapping rows dedupe.
func TestLinuxDiskCollectorMergesNetworkMountsWithSpaces(t *testing.T) {
	const mountinfo = `1 0 8:1 / / rw - ext4 /dev/sda1 rw
2 1 8:16 / /mnt/ssd rw - ext4 /dev/sdb rw
3 1 0:44 / /mnt/my\040share rw - nfs nas:/my share rw
4 1 0:45 / /mnt/team\040share rw - cifs //nas/Team Share rw
5 1 0:46 / /mnt/smb3 rw - smb3 //nas/smb3 rw
`
	const dfScript = `case " $* " in
    *" -l "*)
        printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' '/dev/sda1 29614060 19273152 8811260 69% /' '/dev/sdb 245024372 125400036 107104700 54% /mnt/ssd'
        ;;
    *)
        printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' \
            'nas:/my share 976762584 488381292 488381292 50% /mnt/my share' \
            '//nas/Team Share 2000000 840000 1160000 42% /mnt/team share' \
            '//nas/smb3 500000 100000 400000 20% /mnt/smb3'
        ;;
esac
`
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		requireGNUKillTimeout(t)
		out, _, _ := runDiskCollector(t, shell, args, diskCollectorOptions{
			diskstats: "8 1 sda1 1 0 100 0 1 0 31164224 0\n8 16 sdb 1 0 100 0 1 0 124634976 0\n",
			mountinfo: mountinfo,
			dfScript:  dfScript,
		})
		details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), out...))
		if err != nil {
			t.Fatalf("parseDetails: %v; output: %s", err, out)
		}
		want := []Disk{
			{Path: "/", Percent: 69, Total: 29614060 << 10},
			{Path: "/mnt/ssd", Percent: 54, Total: 245024372 << 10},
			{Path: "/mnt/my share", Percent: 50, Total: 976762584 << 10},
			{Path: "/mnt/team share", Percent: 42, Total: 2000000 << 10},
			{Path: "/mnt/smb3", Percent: 20, Total: 500000 << 10},
		}
		if len(details.Disks) != len(want) {
			t.Fatalf("disks = %+v, want %d merged deduplicated rows", details.Disks, len(want))
		}
		for i, w := range want {
			disk := details.Disks[i]
			if disk.Path != w.Path || disk.Percent != w.Percent || disk.Total != w.Total || disk.Virtual || disk.ioCounters != (i < 2) {
				t.Errorf("disk %d = %+v, want %+v", i, disk, w)
			}
		}
	})
}

// Older BusyBox timeout rejects -k and requires -t SECONDS. Network probes use
// that -t form (bounded), while local -l output is unaffected.
func TestLinuxDiskCollectorBusyBoxTimeout(t *testing.T) {
	realTimeout, err := exec.LookPath("timeout")
	if err != nil {
		t.Skipf("timeout unavailable to back fake BusyBox timeout: %v", err)
	}
	quotedTimeout := "'" + strings.ReplaceAll(filepath.ToSlash(realTimeout), "'", `'\''`) + "'"
	const mountinfo = `1 0 8:1 / / rw - ext4 /dev/sda1 rw
2 1 8:16 / /mnt/local-data rw - ext4 /dev/sdb rw
3 1 0:44 / /mnt/nfs-bb-ok rw - nfs nas:/ok rw
4 1 0:45 / /mnt/nfs-bb-hung rw - nfs nas:/hung rw
`
	const dfScript = `case " $* " in
    *" -l "*)
        printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' '/dev/sda1 100000 30000 70000 30% /' '/dev/sdb 200000 50000 150000 25% /mnt/local-data'
        exit 0
        ;;
esac
last=
for last in "$@"; do :; done
case "$last" in
    /mnt/nfs-bb-ok) printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' 'nas:/ok 1000000 400000 600000 40% /mnt/nfs-bb-ok' ;;
    *) exec sleep 30 ;;
esac
`
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		timeoutScript := `case "${1:-}" in
    -k) echo "timeout: invalid option -- 'k'" >&2; exit 1 ;;
    -t)
        shift
        secs=$1
        shift
        exec ` + quotedTimeout + ` "$secs" "$@"
        ;;
    *) exit 1 ;;
esac
`
		// Without -k, timeout cannot force-kill a process that ignores SIGTERM;
		// the collector's own network deadline must still bound the sample.
		for _, hang := range []string{"exec sleep 30", "trap '' TERM\nsleep 30"} {
			out, elapsed, dir := runDiskCollector(t, shell, args, diskCollectorOptions{
				diskstats:     "8 1 sda1 1 0 100 0 1 0 10 0\n",
				mountinfo:     mountinfo,
				dfScript:      strings.Replace(dfScript, "exec sleep 30", hang, 1),
				timeoutScript: timeoutScript,
			})
			if elapsed > 4*time.Second {
				t.Fatalf("BusyBox timeout collector (%q) took %v, want under 4s", hang, elapsed)
			}
			timeoutCalls, err := os.ReadFile(filepath.Join(dir, "timeout-calls.log"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(timeoutCalls), "-k|1|1|true|") || !strings.Contains(string(timeoutCalls), "-t|2|df|") {
				t.Fatalf("expected rejected -k probe and -t 2 network probes, got timeout calls:\n%s", timeoutCalls)
			}
			got := parseDiskOutput(t, out)
			for _, path := range []string{"/", "/mnt/local-data", "/mnt/nfs-bb-ok"} {
				if disk, ok := got[path]; !ok || disk.Virtual {
					t.Errorf("missing non-virtual disk %q: %+v", path, got)
				}
			}
			if _, ok := got["/mnt/nfs-bb-hung"]; ok {
				t.Errorf("hung BusyBox network mount should have been bounded: %+v", got)
			}
		}
	})
}

// With no timeout(1) on PATH at all, the collector must fall back to df -Pk -l
// alone and never launch an unbounded network df that could hang forever.
func TestLinuxDiskCollectorFallsBackToLocalWithoutTimeout(t *testing.T) {
	const mountinfo = `1 0 8:1 / / rw - ext4 /dev/sda1 rw
2 1 8:16 / /mnt/local rw - ext4 /dev/sdb rw
3 1 0:44 / /mnt/nfs rw - nfs4 nas:/export rw
4 1 0:45 / /mnt/nas rw - cifs //nas/share rw
`
	const dfScript = `case " $* " in
    *" -l "*)
        printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' '/dev/sda1 100000 30000 70000 30% /' '/dev/sdb 200000 50000 150000 25% /mnt/local'
        ;;
    *)
        printf 'called\n' >> unbounded-network.log
        exec sleep 60
        ;;
esac
`
	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		out, elapsed, dir := runDiskCollector(t, shell, args, diskCollectorOptions{
			diskstats:    "8 1 sda1 1 0 100 0 1 0 10 0\n8 16 sdb 1 0 100 0 1 0 10 0\n",
			mountinfo:    mountinfo,
			dfScript:     dfScript,
			isolatedPath: true,
		})
		if elapsed > 2*time.Second {
			t.Fatalf("local fallback took %v, want under 2s", elapsed)
		}
		got := parseDiskOutput(t, out)
		if len(got) != 2 || got["/"].Percent != 30 || got["/mnt/local"].Percent != 25 {
			t.Fatalf("local fallback disks = %+v, want / and /mnt/local", got)
		}
		calls, err := os.ReadFile(filepath.Join(dir, "df-calls.log"))
		if err != nil || strings.TrimSpace(string(calls)) == "" {
			t.Fatalf("fake df did not run: %v, %q", err, calls)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
			if line != "-Pk|-l|" {
				t.Fatalf("unexpected df invocation without timeout: %q (all calls: %s)", line, calls)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "unbounded-network.log")); !os.IsNotExist(err) {
			t.Fatalf("an unbounded network df ran without timeout (err=%v)", err)
		}
	})
}

// With more than 64 virtual mounts arriving before real local and network
// volumes, real disks must not be crowded out before the 64-row cut.
func TestLinuxDiskCollectorKeepsRealDisksBeforeVirtualCap(t *testing.T) {
	var mountinfo, localRows, netCases strings.Builder
	mountinfo.WriteString("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n")
	localRows.WriteString("Filesystem 1024-blocks Used Available Capacity Mounted on\n")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&mountinfo, "%d 1 0:%d / /run/virt%d rw - tmpfs tmpfs rw\n", 10+i, 1000+i, i)
		fmt.Fprintf(&localRows, "tmpfs 500000 5000 495000 1%% /run/virt%d\n", i)
	}
	localRows.WriteString("/dev/sda1 1000000 100000 900000 10% /\n")
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&mountinfo, "%d 1 0:%d / /mnt/nfs%d rw - nfs4 nas:/exp%d rw\n", 200+i, 2000+i, i, i)
		fmt.Fprintf(&netCases, "    /mnt/nfs%d) printf '%%s\\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' 'nas:/exp%d 2000000 %d %d %d%% /mnt/nfs%d' ;;\n",
			i, i, 400000+i*10000, 1600000-i*10000, 20+i, i)
	}
	dfScript := "case \" $* \" in\n    *\" -l \"*) cat <<'ROWS'\n" + localRows.String() + "ROWS\n        exit 0 ;;\nesac\n" +
		"last=\nfor last in \"$@\"; do :; done\ncase \"$last\" in\n" + netCases.String() + "esac\n"

	monitorLoginShells(t, func(t *testing.T, shell string, args []string) {
		requireGNUKillTimeout(t)
		out, _, _ := runDiskCollector(t, shell, args, diskCollectorOptions{
			diskstats: "8 1 sda1 1 0 100 0 1 0 100 0\n",
			mountinfo: mountinfo.String(),
			dfScript:  dfScript,
		})
		details, err := parseDetails(append([]byte("info\t1\t0\t0\t0\t1\ttest\n"), out...))
		if err != nil {
			t.Fatalf("parseDetails: %v", err)
		}
		if len(details.Disks) != 64 {
			t.Fatalf("Disks length = %d, want 64 (total=%d rows seen)", len(details.Disks), len(details.Disks))
		}
		if details.Disks[0].Path != "/" || details.Disks[0].Virtual {
			t.Fatalf("first disk = %+v, want /", details.Disks[0])
		}
		gotReal := map[string]bool{}
		for i := 0; i < 13; i++ {
			disk := details.Disks[i]
			if disk.Virtual {
				t.Fatalf("disk %d (%+v) is virtual; non-virtual disks were crowded out: %+v", i, disk, details.Disks)
			}
			gotReal[disk.Path] = true
		}
		for i := 0; i < 12; i++ {
			path := fmt.Sprintf("/mnt/nfs%d", i)
			if !gotReal[path] {
				t.Errorf("NFS disk %s missing from non-virtual top rows: %+v", path, details.Disks[:13])
			}
		}
		for i := 13; i < len(details.Disks); i++ {
			if !details.Disks[i].Virtual {
				t.Errorf("non-virtual disk %+v placed after virtual disks", details.Disks[i])
			}
		}
	})
}

// parseDetails itself must sort before applying the 64-row bound, not just rely
// on the awk collector having done so. Runs without a shell on any host OS.
func TestParseDetailsSortsDisksBeforeLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("info\t4\t0\t0\t0\t10\ttest\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "disk\t1000\t900\t100\t90%%\t1\t/run/virt%d\t0\t0\t0\n", i)
	}
	b.WriteString("disk\t10000\t1000\t9000\t10%\t0\t/\t5\t6\t1\n")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, "disk\t500000\t250000\t250000\t50%%\t0\t/mnt/nfs%d\t0\t0\t0\n", i)
	}
	d, err := parseDetails([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Disks) != 64 {
		t.Fatalf("len(Disks) = %d, want 64", len(d.Disks))
	}
	if d.Disks[0].Path != "/" || d.Disks[0].Virtual {
		t.Fatalf("first disk = %+v, want non-virtual /", d.Disks[0])
	}
	seen := map[string]bool{}
	for i := 0; i < 11; i++ {
		if d.Disks[i].Virtual {
			t.Fatalf("virtual disk at index %d crowded out non-virtual disks: %+v", i, d.Disks)
		}
		seen[d.Disks[i].Path] = true
	}
	for i := 0; i < 10; i++ {
		if path := fmt.Sprintf("/mnt/nfs%d", i); !seen[path] {
			t.Fatalf("NFS disk %s missing from top 11: %v", path, seen)
		}
	}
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
