#!/usr/bin/env python3
"""End to end for an SSH host whose session is a network device's command line
(issue #1518): terminal_exec must type the command as it is and end at the
device's prompt, not wrap it in a POSIX completion marker the device rejects.

    cd tools/e2esshd && go build -o /tmp/e2esshd . && cd ../..
    E2E_DEVICE_CLI=1 E2ESSHD_BANNER=SSH-2.0-HUAWEI-1.5 /tmp/e2esshd 2311 > /tmp/dc-vendor.log 2>&1 &
    E2E_DEVICE_CLI=1 /tmp/e2esshd 2312 > /tmp/dc-plain.log 2>&1 &
    go build -tags vivahead -o /tmp/motty-head ./cmd/motty
    python3 tools/e2e/device_console_e2e.py /tmp/dc-vendor.log /tmp/dc-plain.log

Both fixtures serve the same device CLI. The first names its vendor in the
identification string, so the session is a device console without any setting;
the second names no vendor and is reached through a host with "Network device
CLI" checked. A third host on the second fixture, without the switch, shows the
fixture reproduces the issue: its command arrives wrapped and is rejected.
"""
import json, os, re, subprocess, sys, tempfile, threading, time, urllib.error, urllib.request

vendor_log, plain_log = sys.argv[1:3]
home = tempfile.mkdtemp()
data = os.path.join(home, "motty-data")
os.makedirs(data, exist_ok=True)
env = dict(os.environ, VIVA_HEADLESS="1", HOME=home, MOTTY_DATA_DIR=data, MOTTY_LANG="zh-CN")
proc = subprocess.Popen(["/tmp/motty-head"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                        stderr=subprocess.PIPE, env=env, text=True, bufsize=1)
assert proc.stdout.readline().startswith("ok ready")
failures = []


def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + ("" if ok else f"  {detail}"))
    if not ok:
        failures.append(name)


def cmd(c):
    proc.stdin.write(c + "\n"); proc.stdin.flush()
    out = []
    while True:
        line = proc.stdout.readline()
        if line == "":
            sys.exit("process ended: " + proc.stderr.read())
        line = line.rstrip("\n")
        if line.startswith(("ok", "error")):
            return "\n".join(out), line
        out.append(line)


def run(script):
    for c in script.strip().splitlines():
        _, status = cmd(c.strip())
        if status.startswith("error"):
            sys.exit(f"{c}: {status}")


def add_host(label, port, device):
    run(f"""
        click "主机"
        settle 300
        click "新建主机"
        settle 500
        click id:shell/dialog-label
        type {label}
        click id:shell/dialog-address
        type 127.0.0.1
        click id:shell/dialog-user
        type tester
        click id:shell/dialog-password
        type secret
        click id:shell/dialog-port
        key backspace
        key backspace
        type {port}
        click "高级"
        settle 400
        scroll 700 600 0 900
        settle 200
        click "允许 MCP 代理使用此主机"
    """)
    if device:
        run('click "网络设备命令行(交换机、路由器等,没有 shell)"')
    run('click "添加主机"\nsettle 400')


ROWS = {"vendor-switch": 159, "plain-switch": 207, "plain-unset": 255}


def connect(label):
    run(f"""
        click "主机"
        settle 300
        dblclick 700 {ROWS[label]}
        settle 2500
    """)
    texts, _ = cmd("texts")
    if "信任并保存" in texts:
        run('click "信任并保存"')
    run(f"""
        waitfor "<switch>" 8000
        settle 500
    """)


# MCP on, with commands allowed, before any host so its address is known.
run("""
    click "设置"
    settle 300
    click "MCP"
    settle 300
    click 1230 224
    settle 500
    click 1237 287
    settle 300
    click "确认全部允许"
    settle 300
    click "复制配置"
    settle 300
""")
_, reply = cmd("clip")
m = re.search(r"(http://127\.0\.0\.1:\d+/mcp)", reply)
t = re.search(r"Bearer ([^\"\s]+)", reply)
if not (m and t):
    texts, _ = cmd("texts")
    sys.exit("no address/token in the copied client command: " + reply + "\n" + texts)
url, token = m.group(1), t.group(1).rstrip("\\")
mcp_session = ""


def rpc(method, params=None, timeout=60):
    global mcp_session
    body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": method, "params": params or {}}).encode()
    headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Authorization": "Bearer " + token}
    if mcp_session and method != "initialize":
        headers["Mcp-Session-Id"] = mcp_session
    with urllib.request.urlopen(urllib.request.Request(url, body, headers), timeout=timeout) as r:
        if method == "initialize":
            mcp_session = r.headers.get("Mcp-Session-Id", "")
        return r.read().decode()


def call(name, args, ms=1500):
    box = {}

    def go():
        result = json.loads(rpc("tools/call", {"name": name, "arguments": args}))["result"]
        box["r"] = (result.get("isError", False), "".join(c["text"] for c in result["content"]))
    th = threading.Thread(target=go)
    th.start()
    deadline = time.time() + 30
    while th.is_alive() and time.time() < deadline:
        cmd(f"settle {ms}")
    th.join(timeout=5)
    return box.get("r", (True, "no response"))


rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}})

add_host("vendor-switch", 2311, device=False)
add_host("plain-switch", 2312, device=True)
add_host("plain-unset", 2312, device=False)


def session_of(label):
    _, text = call("list_sessions", {})
    for line in text.splitlines():
        if label in line:
            found = re.search(r"(w\d+:\d+)", line)
            if found:
                return found.group(1)
    sys.exit(f"no session for {label}: {text}")


def log_commands(path):
    with open(path) as f:
        return re.findall(r'device-cli command="(.*)"', f.read())


for label, log in (("vendor-switch", vendor_log), ("plain-switch", plain_log)):
    connect(label)
    sid = session_of(label)
    before = len(log_commands(log))
    failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 10})
    sent = log_commands(log)[before:]
    check(f"{label}: the device receives the command as it is", sent == ["display clock"], sent)
    check(f"{label}: the result is the command's output, ended at the prompt",
          not failed and "2026-11-30 10:04:05" in text and "timed out" not in text and "GOPAI_" not in text, text)
    check(f"{label}: the result has no invented exit status", "exit status 0" not in text, text)
    failed, text = call("terminal_exec", {"session": sid, "command": "display bogus", "timeout_seconds": 10})
    check(f"{label}: a rejected command returns the device's error at once",
          not failed and "Unrecognized command" in text and "timed out" not in text, text)

    # A command that enters a view changes the prompt text (<switch> to
    # [switch] to [switch-GigabitEthernet1/0/1]). Each must return at that new
    # prompt, not wait for the timeout.
    for command in ("system-view", "interface GigabitEthernet1/0/1"):
        before = len(log_commands(log))
        failed, text = call("terminal_exec", {"session": sid, "command": command, "timeout_seconds": 10})
        sent = log_commands(log)[before:]
        check(f"{label}: {command} is typed as it is", sent == [command], sent)
        check(f"{label}: {command} returns at the new prompt",
              not failed and "timed out" not in text, text)
    failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 10})
    check(f"{label}: a command runs in the sub-view",
          not failed and "2026-11-30 10:04:05" in text and "timed out" not in text, text)
    if label == "vendor-switch":
        cmd("shot /tmp/device-console-2013.png")
    for _ in range(2):
        failed, text = call("terminal_exec", {"session": sid, "command": "quit", "timeout_seconds": 10})
        check(f"{label}: quit returns through the views without a timeout",
              not failed and "timed out" not in text, text)

    # With paging on, the command stops at ---- More ---- with no prompt. The
    # console must answer the pager, not time out and interrupt the device.
    failed, text = call("terminal_exec", {"session": sid, "command": "display interface brief", "timeout_seconds": 15})
    check(f"{label}: a paginated command returns all of its output",
          not failed and "GigabitEthernet1/0/1 " in text and "GigabitEthernet1/0/24 " in text and
          "timed out" not in text and "More" not in text, text)

    with open(log) as f:
        interrupts = f.read().count("device-cli interrupt")
    failed, text = call("terminal_exec", {"session": sid, "command": "display hang", "timeout_seconds": 1})
    check(f"{label}: a command that does not return reports a timeout",
          failed and "timed out" in text, text)
    cmd("settle 2500")
    with open(log) as f:
        check(f"{label}: a console timeout sends no interrupt to the device",
              f.read().count("device-cli interrupt") == interrupts, "the device saw Ctrl-C")
    failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 10})
    check(f"{label}: the session still works after a timeout",
          not failed and "2026-11-30 10:04:05" in text and "timed out" not in text, text)

# The control: the same device reached as a shell gets the wrapper and rejects it.
connect("plain-unset")
sid = session_of("plain-unset")
before = len(log_commands(plain_log))
failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 3})
sent = log_commands(plain_log)[before:]
check("plain-unset: without the switch the command arrives wrapped (the issue)",
      any("GOPAI_" in s or s.startswith("{") for s in sent), (sent, text))

proc.stdin.write("quit\n"); proc.stdin.flush()
sys.exit(1 if failures else 0)
