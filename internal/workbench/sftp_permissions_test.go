package workbench

import (
	"os"
	"testing"

	"motty/internal/sftpclient"
)

func TestSFTPListSymbolicPermissions(t *testing.T) {
	for _, tc := range []struct {
		mode os.FileMode
		want string
	}{
		{0o640, "-rw-r-----"},
		{os.ModeDir | 0o755, "drwxr-xr-x"},
		{os.ModeSymlink | 0o777, "lrwxrwxrwx"},
		{os.ModeIrregular | os.ModeSymlink | 0o777, "lrwxrwxrwx"},
		{os.ModeIrregular | 0o600, "?rw-------"},
		{os.ModeNamedPipe | 0o600, "prw-------"},
		{os.ModeSocket | 0o660, "srw-rw----"},
		{os.ModeDevice | 0o660, "brw-rw----"},
		{os.ModeDevice | os.ModeCharDevice | 0o660, "crw-rw----"},
		{os.ModeSetuid | os.ModeSetgid | 0o755, "-rwsr-sr-x"},
		{os.ModeSetuid | os.ModeSetgid | 0o644, "-rwSr-Sr--"},
		{os.ModeDir | os.ModeSticky | 0o777, "drwxrwxrwt"},
		{os.ModeDir | os.ModeSticky | 0o700, "drwx-----T"},
	} {
		rows := prepareSFTPRows(nil, []sftpclient.Entry{{Name: "sample", Mode: tc.mode}})
		if got := rows[0].columnText(sftpColumnPermissions); got != tc.want {
			t.Errorf("mode %v: got %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestSFTPPermissionSortUsesNumericBits(t *testing.T) {
	rows := prepareSFTPRows(nil, []sftpclient.Entry{
		{Name: "execute", Mode: 0o100},
		{Name: "read", Mode: 0o400},
		{Name: "setuid", Mode: os.ModeSetuid | 0o100},
	})
	order := sftpWindowSort{column: int(sftpColumnPermissions)}
	if order.compare(&rows[0], &rows[1]) >= 0 || order.compare(&rows[1], &rows[2]) >= 0 {
		t.Fatal("permission sort should order 0100 before 0400 before 4100")
	}
}
