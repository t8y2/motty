#!/usr/bin/env python3
"""Verify local opt-in, restart, real SSH output and manual stop without a window."""

import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[2]


def verify(root: Path) -> None:
    binary = root / "motty-head"
    server = root / "e2esshd"
    logs = root / "logs"
    logs.mkdir()
    subprocess.run(["go", "build", "-tags", "vivahead,dev", "-o", binary, "./cmd/motty"],
                   cwd=ROOT, check=True)
    subprocess.run(["go", "build", "-o", server, "."], cwd=ROOT / "tools/e2esshd", check=True)

    def drive(commands: str) -> None:
        script = root / "commands.txt"
        script.write_text("# lang: zh-CN\n" + commands, encoding="utf-8")
        subprocess.run([sys.executable, "tools/headless_drive.py", "--fail-fast", root / "home", script],
                       cwd=ROOT, env=dict(os.environ, MOTTY_HEAD=str(binary)), check=True, timeout=45)

    drive(f"""
click id:shell/window-settings
settle 300
click id:settings-search/settings-search
type 自动保存
settle 250
click id:settings-search/settings-result/#0
settle 350
opendirectory {logs}
click id:settings/auto-output-log
settle 350
expect text "30 天"
expect layout clean
""")
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    with subprocess.Popen([server, str(port)], cwd=root, stdout=subprocess.PIPE,
                          env=dict(os.environ, TMPDIR=str(root)), text=True) as fixture:
        try:
            if fixture.stdout.readline().strip() != f"listening on 127.0.0.1:{port}":
                raise AssertionError("loopback SSH fixture did not start")
            drive(f"""
click "主机"
settle 300
click "搜索"
type tester@127.0.0.1:{port}
click "连接"
waitfor "信任" 5000
click "信任并保存"
waitfor "密码" 5000
type secret
key enter
waitfor "tester@e2e" 8000
type echo CAPTURE_$((21+21))
key enter
waitfor "CAPTURE_42" 5000
rightclick 500 360
settle 300
click "停止记录输出"
type echo AFTER_STOP_$((8+3))
key enter
waitfor "AFTER_STOP_11" 5000
settle 300
""")
        finally:
            fixture.terminate()
            fixture.wait(timeout=5)

    path, = logs.glob("*/*.txt")
    data = path.read_bytes()
    if b"tester@e2e" not in data or b"CAPTURE_42" not in data:
        raise AssertionError("missing prompt or remote command result")
    if b"AFTER_STOP" in data or b"secret" in data or b"\x1b" in data:
        raise AssertionError("log contains post-stop data, authentication input or escape sequences")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="motty-auto-log-") as scratch:
        verify(Path(scratch))
