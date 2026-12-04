package workbench

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDirectoryLaunchPaths(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "项目 A")
	second := filepath.Join(root, "subdir")
	if err := os.MkdirAll(first, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(root, "readme.md")
	if err := os.WriteFile(note, []byte("# hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 单目录解析为复用窗口的本地终端启动请求
	req, ok := ParseDirectoryLaunch([]string{first})
	if !ok || req.Directory != first || !req.ReuseWindow || req.Shell != "" {
		t.Fatalf("ParseDirectoryLaunch(%q) = %+v, %v", first, req, ok)
	}

	// 支持多目录与系统附加参数
	got, ok := directoryLaunchPaths([]string{"--background", first, second})
	if !ok || !reflect.DeepEqual(got, []string{first, second}) {
		t.Fatalf("directoryLaunchPaths = %q, %v", got, ok)
	}

	// 相对路径按当前工作目录解析为绝对路径
	t.Chdir(root)
	relReq, ok := ParseDirectoryLaunch([]string{"subdir"})
	if !ok || relReq.Directory != second {
		t.Fatalf("relative ParseDirectoryLaunch = %+v, %v; want %q", relReq, ok, second)
	}

	// 普通文件、不存在目录、SSH 目标、CLI flag 均不得误判为目录启动
	for _, invalid := range [][]string{
		nil,
		{note},
		{filepath.Join(root, "missing")},
		{"alice@example.com"},
		{"ssh://example.com"},
		{"--dir", first},
		{"-ssh", first},
		{first, note},
	} {
		if dirs, ok := directoryLaunchPaths(invalid); ok {
			t.Errorf("unexpected directory launch for %q: %q", invalid, dirs)
		}
	}
}
