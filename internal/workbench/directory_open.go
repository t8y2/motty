package workbench

import (
	"os"
	"path/filepath"
	"strings"
)

// ParseDirectoryLaunch reports whether args consist solely of one or more
// existing local directory paths (e.g. from Finder / file manager context menu
// or `open -a Motty <dir>`), returning a new-window local terminal request.
func ParseDirectoryLaunch(args []string) (LocalTerminalLaunch, bool) {
	dirs, ok := directoryLaunchPaths(args)
	if !ok || len(dirs) == 0 {
		return LocalTerminalLaunch{}, false
	}
	request := LocalTerminalLaunch{
		Directory:   dirs[0],
		ReuseWindow: false,
	}
	if len(dirs) > 1 {
		request.ExtraDirectories = dirs[1:]
	}
	return request, true
}

// directoryLaunchPaths 判断参数是否全部为本机已存在的目录路径，并解析为规范化绝对路径。
// 不存在的路径、普通文件、选项开关（如 --dir）或 SSH 目标均返回 false，避免干扰原有解析逻辑。
func directoryLaunchPaths(args []string) ([]string, bool) {
	var dirs []string
	for _, raw := range args {
		switch raw {
		case "", "--background":
			continue
		}
		// 跳过以 "-" 开头的命令行选项，避免将未知 flag 误判为目录
		if strings.HasPrefix(raw, "-") {
			return nil, false
		}
		info, err := os.Stat(raw)
		if err != nil || !info.IsDir() {
			return nil, false
		}
		resolved := raw
		if !filepath.IsAbs(resolved) {
			resolved, err = filepath.Abs(resolved)
			if err != nil {
				return nil, false
			}
		}
		dirs = append(dirs, filepath.Clean(resolved))
	}
	return dirs, len(dirs) > 0
}
