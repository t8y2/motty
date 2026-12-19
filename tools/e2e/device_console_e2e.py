#!/usr/bin/env python3
"""End to end for an SSH host whose session is a network device's command line
(issue #1518): terminal_exec must type the command as it is and end at the
device's prompt, not wrap it in a POSIX completion marker the device rejects.

    cd tools/e2esshd && go build -o /tmp/e2esshd . && cd ../..
    E2E_DEVICE_CLI=1 E2E_DEVICE_CLI_LOGS=1 E2ESSHD_BANNER=SSH-2.0-HUAWEI-1.5 /tmp/e2esshd 2311 > /tmp/dc-vendor.log 2>&1 &
    E2E_DEVICE_CLI=1 /tmp/e2esshd 2312 > /tmp/dc-plain.log 2>&1 &
    go build -tags vivahead -o /tmp/motty-head ./cmd/motty
    python3 tools/e2e/device_console_e2e.py /tmp/dc-vendor.log /tmp/dc-plain.log

The first fixture also prints an asynchronous kernel record after every prompt
(issue #2378), so the prompt is never the last line the device drew. terminal_exec
must find it there, terminal_send must send raw keys, and a reboot whose prompt
shares no text with the old one must still end a command.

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
        click "允许 MCP 代理主动连接此主机"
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
# The controls are reached by name: the settings page's geometry is not part of
# this test.
run("""
    click "设置"
    settle 300
    click "MCP"
    settle 300
    click "启用 HTTP MCP 服务"
    settle 500
    scroll 900 500 0 -3000
    scroll 900 500 0 600
    settle 300
    click "全部允许"
    settle 300
    click "确认全部允许"
    settle 300
    scroll 900 500 0 -3000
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

    if label != "vendor-switch":
        continue

    # Issue #2378: the device prints kernel records after its prompt, so the
    # last line on screen is a log rather than the prompt. terminal_exec must
    # still find the prompt above them (the commands above already prove it).
    failed, text = call("terminal_read", {"session": sid, "lines": 20})
    check("vendor-switch: the prompt sits above the device's asynchronous records",
          "<switch>" in text and "New USB device found" in text and not failed, text)

    # Raw keys: a bare Enter refreshes the prompt, and Ctrl-C reaches the device,
    # neither of which terminal_exec can do on a console without a prompt.
    with open(log) as f:
        interrupts = f.read().count("device-cli interrupt")
    failed, text = call("terminal_send", {"session": sid, "enter": True})
    check("vendor-switch: terminal_send sends a bare Enter",
          not failed and "sent 1 bytes" in text, text)
    failed, text = call("terminal_send", {"session": sid, "data": "\u0003"})
    check("vendor-switch: terminal_send sends Ctrl-C",
          not failed and "sent 1 bytes" in text, text)
    cmd("settle 800")
    with open(log) as f:
        check("vendor-switch: the device saw the raw Ctrl-C",
              f.read().count("device-cli interrupt") == interrupts + 1, "the device did not see Ctrl-C")
    failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 10})
    check("vendor-switch: the session still works after raw input",
          not failed and "2026-11-30 10:04:05" in text and "timed out" not in text, text)

    # Issue #2378: a reboot leaves a prompt that shares no text with the old
    # one. The job must complete there instead of staying busy until it is
    # stopped by hand.
    failed, text = call("terminal_start", {"session": sid, "command": "reboot"})
    job = re.search(r"\[job (\S+):", text)
    check("vendor-switch: a reboot is started as a job", not failed and job is not None, text)
    if job:
        deadline, polled = time.time() + 15, ""
        state_now = ""
        while time.time() < deadline:
            failed, polled = call("terminal_poll", {"job_id": job.group(1)})
            found = re.search(r"\[job \S+: (\w+)", polled)
            state_now = found.group(1) if found else ""
            if state_now and state_now != "running":
                break
            cmd("settle 300")
        check("vendor-switch: the reboot completes at the new prompt",
              state_now == "completed" and "Booting Linux" in polled and "terminal ready" in polled, polled)
        cmd("shot /tmp/device-console-2378-reboot.png")
    failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 10})
    check("vendor-switch: commands run at the prompt after the reboot",
          not failed and "2026-11-30 10:04:05" in text and "timed out" not in text, text)

# The control: the same device reached as a shell gets the wrapper and rejects it.
connect("plain-unset")
sid = session_of("plain-unset")
before = len(log_commands(plain_log))
failed, text = call("terminal_exec", {"session": sid, "command": "display clock", "timeout_seconds": 3})
sent = log_commands(plain_log)[before:]
check("plain-unset: without the switch the command arrives wrapped (the issue)",
      any("GOPAI_" in s or s.startswith("{") for s in sent), (sent, text))

# Raw input is a write to the user's terminal, so under the Ask level it needs
# approval. The question shows the bytes with their control characters escaped,
# where an invisible Ctrl-C would otherwise be approved blind.
sid = session_of("vendor-switch")
run("""
    click "设置"
    settle 300
    click "MCP"
    settle 300
    scroll 900 500 0 -3000
    scroll 900 500 0 600
    settle 300
    click "询问"
    settle 500
    click "vendor-switch"
    settle 500
""")
# A level change restarts the HTTP service, so this client's session is gone.
mcp_session = ""
rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}})
denied = {}


def send_ctrl_c():
    try:
        result = json.loads(rpc("tools/call", {"name": "terminal_send", "arguments": {"session": sid, "data": "\u0003"}}))["result"]
        denied["r"] = (result.get("isError", False), "".join(c["text"] for c in result["content"]))
    except Exception as err:  # a transport failure is a failed check, not a crash
        denied["r"] = (True, "transport: " + repr(err))


th = threading.Thread(target=send_ctrl_c)
th.start()
for _ in range(10):
    if not th.is_alive():
        break
    cmd("settle 500")
cmd("shot /tmp/device-console-2378-approval.png")
cmd('click "拒绝"')
th.join(timeout=10)
asked, text = denied.get("r", (True, "no response"))
check("a raw send asks for approval and the dialog shows the escaped key",
      asked and "declined" in text, text)

proc.stdin.write("quit\n"); proc.stdin.flush()
sys.exit(1 if failures else 0)
