package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

type scriptDeviceRunner struct {
	commands []string
	respond  func(command string) ([]byte, error)
}

func (runner *scriptDeviceRunner) Run(command string) ([]byte, error) {
	runner.commands = append(runner.commands, command)
	return runner.respond(command)
}

func (*scriptDeviceRunner) OpenRead(string) (io.ReadCloser, error) { return nil, os.ErrNotExist }
func (*scriptDeviceRunner) OpenWrite(string, bool) (io.WriteCloser, error) {
	return nil, os.ErrNotExist
}

func TestDeviceReadDirFollowsDirectorySymlinks(t *testing.T) {
	runner := &scriptDeviceRunner{
		respond: func(command string) ([]byte, error) {
			switch command {
			case "ls -lA -- '/sdcard/'":
				return []byte("total 8\n" +
					"drwxrwxrwx 3 root media_rw 4096 2026-12-04 21:30 DCIM\n" +
					"drwxrwxrwx 2 root root 0 2026-11-25 00:05 Download\n"), nil
			case "ls -lA -- '/sdcard'":
				// Without a trailing slash, POSIX / Android toybox `ls -lA`
				// prints the symlink itself instead of listing its target.
				return []byte("lrwxrwxrwx 1 root root 21 2026-12-13 10:01 /sdcard -> /storage/self/primary\n"), nil
			case "ls -lA -- '/'":
				return []byte("lrwxrwxrwx 1 root root 21 2026-12-13 10:01 sdcard -> /storage/self/primary\n"), nil
			case "ls -lA -- '/init/'":
				return nil, fmt.Errorf("adb shell: exit status 1: ls: /init/: Not a directory")
			case "ls -lA -- '/init'":
				return []byte("lrwxrwxrwx 1 root root 16 2026-12-13 10:01 /init -> /system/bin/init\n"), nil
			default:
				return nil, fmt.Errorf("unexpected command: %s", command)
			}
		},
	}
	remote := OpenDevice(runner).(*deviceRemote)

	entries, err := remote.ReadDir("/sdcard")
	if err != nil {
		t.Fatalf("ReadDir(/sdcard): %v", err)
	}
	if len(entries) != 2 || entries[0].Name() != "DCIM" || entries[1].Name() != "Download" {
		t.Fatalf("ReadDir(/sdcard) = %#v, want [DCIM Download]", entries)
	}

	rootEntries, err := remote.ReadDir("/")
	if err != nil {
		t.Fatalf("ReadDir(/): %v", err)
	}
	if len(rootEntries) != 1 || rootEntries[0].Name() != "sdcard" {
		t.Fatalf("ReadDir(/) = %#v, want [sdcard]", rootEntries)
	}

	if _, err := remote.ReadDir("/init"); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("ReadDir(/init) err = %v, want os.ErrInvalid", err)
	}
}

func TestDeviceStatFollowsMultiHopAndDetectsDanglingSymlinks(t *testing.T) {
	runner := &scriptDeviceRunner{
		respond: func(command string) ([]byte, error) {
			switch command {
			case "ls -ldL -- '/sdcard'":
				return []byte("drwxrws--- 17 media_rw media_rw 4096 2026-12-04 21:50 /sdcard\n"), nil
			case "ls -ldL -- '/broken'":
				// Android toybox `ls -ldL` falls back to printing a dangling
				// symlink itself instead of exiting with ENOENT.
				return []byte("lrwxrwxrwx 1 shell shell 16 2026-12-13 10:06 /broken -> /missing/target\n"), nil
			case "ls -ldL -- '/loop'":
				return nil, fmt.Errorf("adb shell: exit status 1: ls: /loop: Too many symbolic links encountered")
			case "ls -ld -- '/sdcard'":
				return []byte("lrwxrwxrwx 1 root root 21 2026-12-13 10:01 /sdcard -> /storage/self/primary\n"), nil
			case "readlink -- '/sdcard'":
				return []byte("/storage/self/primary\n"), nil
			case "ls -ld -- '/storage/self/primary'":
				return []byte("lrwxrwxrwx 1 root root 19 2026-12-13 10:01 /storage/self/primary -> /storage/emulated/0\n"), nil
			case "ls -ld -- '/broken'":
				return []byte("lrwxrwxrwx 1 shell shell 16 2026-12-13 10:06 /broken -> /missing/target\n"), nil
			case "readlink -- '/broken'":
				return []byte("/missing/target\n"), nil
			case "ls -ld -- '/missing/target'":
				return nil, fmt.Errorf("adb shell: exit status 1: ls: /missing/target: No such file or directory")
			case "ls -ld -- '/loop'":
				return []byte("lrwxrwxrwx 1 shell shell 5 2026-12-13 10:06 /loop -> /loop\n"), nil
			case "readlink -- '/loop'":
				return []byte("/loop\n"), nil
			default:
				return nil, fmt.Errorf("unexpected command: %s", command)
			}
		},
	}
	remote := OpenDevice(runner).(*deviceRemote)

	info, err := remote.Stat("/sdcard")
	if err != nil {
		t.Fatalf("Stat(/sdcard): %v", err)
	}
	if !info.IsDir() || info.Name() != "sdcard" {
		t.Fatalf("Stat(/sdcard) = %#v, want dir named sdcard", info)
	}

	if _, err := remote.Stat("/broken"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(/broken) err = %v, want os.ErrNotExist", err)
	}

	if _, err := remote.Stat("/loop"); err == nil || !strings.Contains(err.Error(), "Too many symbolic links") {
		t.Fatalf("Stat(/loop) err = %v, want symlink loop error", err)
	}
}

func TestDeviceWorkerResolvesMultiHopDirectorySymlinks(t *testing.T) {
	runner := &scriptDeviceRunner{
		respond: func(command string) ([]byte, error) {
			switch command {
			case "ls -lA -- '/'":
				return []byte("lrwxrwxrwx 1 root root 21 2026-12-13 10:01 sdcard -> /storage/self/primary\n" +
					"lrwxrwxrwx 1 shell shell 16 2026-12-13 10:06 broken -> /missing/target\n"), nil
			case "readlink -- '/sdcard'":
				return []byte("/storage/self/primary\n"), nil
			case "ls -ldL -- '/sdcard'":
				return []byte("drwxrws--- 17 media_rw media_rw 4096 2026-12-04 21:50 /sdcard\n"), nil
			case "readlink -- '/broken'":
				return []byte("/missing/target\n"), nil
			case "ls -ldL -- '/broken'":
				return []byte("lrwxrwxrwx 1 shell shell 16 2026-12-13 10:06 /broken -> /missing/target\n"), nil
			case "ls -lA -- '/sdcard/'":
				return []byte("total 8\n" +
					"drwxrwxrwx 3 root media_rw 4096 2026-12-04 21:30 DCIM\n" +
					"drwxrwxrwx 2 root root 0 2026-11-25 00:05 Download\n"), nil
			default:
				return nil, fmt.Errorf("unexpected command: %s", command)
			}
		},
	}

	worker := NewWorker(func() (Remote, error) { return OpenDevice(runner), nil }, nil)
	defer worker.Close()

	if !worker.List("/") {
		t.Fatal("worker.List(/) returned false")
	}
	first := <-worker.Results()
	if first.Err != nil || !first.LinksPending {
		t.Fatalf("initial List(/) = %+v, want LinksPending=true", first)
	}
	followUp := <-worker.Results()
	if followUp.Err != nil || !followUp.FollowUp {
		t.Fatalf("follow-up List(/) = %+v, want FollowUp=true", followUp)
	}
	var gotSDCard, gotBroken *Entry
	for i := range followUp.Entries {
		switch followUp.Entries[i].Name {
		case "sdcard":
			gotSDCard = &followUp.Entries[i]
		case "broken":
			gotBroken = &followUp.Entries[i]
		}
	}
	if gotSDCard == nil || !gotSDCard.LinkDir || !gotSDCard.IsDir() {
		t.Fatalf("sdcard entry = %+v, want LinkDir=true IsDir=true", gotSDCard)
	}
	if gotBroken == nil || !gotBroken.LinkBroken || gotBroken.IsDir() {
		t.Fatalf("broken entry = %+v, want LinkBroken=true IsDir=false", gotBroken)
	}

	if !worker.List("/sdcard") {
		t.Fatal("worker.List(/sdcard) returned false")
	}
	sdcardRes := <-worker.Results()
	if sdcardRes.Err != nil || len(sdcardRes.Entries) != 2 || sdcardRes.Entries[0].Name != "DCIM" || sdcardRes.Entries[1].Name != "Download" {
		t.Fatalf("List(/sdcard) = %+v, want [DCIM Download]", sdcardRes)
	}
}
