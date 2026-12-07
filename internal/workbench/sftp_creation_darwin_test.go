package workbench

import (
	"os"
	"syscall"
	"testing"
	"time"
)

type darwinBirthtimeInfo struct {
	os.FileInfo
	stat syscall.Stat_t
}

func (info darwinBirthtimeInfo) Sys() any { return &info.stat }

func TestLocalCreationTimeDarwin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		birth syscall.Timespec
		want  time.Time
	}{
		{name: "unavailable", want: time.Time{}},
		{name: "subsecond", birth: syscall.Timespec{Nsec: 42}, want: time.Unix(0, 42)},
		{name: "known", birth: syscall.Timespec{Sec: 123, Nsec: 456}, want: time.Unix(123, 456)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := darwinBirthtimeInfo{stat: syscall.Stat_t{Birthtimespec: tc.birth}}
			if got := localCreationTime("", info); !got.Equal(tc.want) {
				t.Errorf("localCreationTime = %v, want %v", got, tc.want)
			}
		})
	}
}
