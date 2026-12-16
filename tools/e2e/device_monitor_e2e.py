#!/usr/bin/env python3
"""End-to-end resource monitoring for a network device (issues #2474/#2557).

A switch's command line is sampled through a console channel of its own, and
the monitor shows the device's CPU, memory and interface rates without typing
anything into the user's terminal.

The fixture serves a VRP device CLI by default, or Comware V5 with
`E2E_DEVICE_CLI_VENDOR=comware`, and names its vendor in the identification
string so the host needs no setting:

    cd tools/e2esshd && go build -o /tmp/e2esshd . && cd ../..
    E2E_DEVICE_CLI=1 E2ESSHD_BANNER=SSH-2.0-HUAWEI-1.5 /tmp/e2esshd 2311 > /tmp/dc-monitor.log 2>&1 &
    go build -tags vivahead -o /tmp/motty-head ./cmd/motty
    python3 tools/e2e/device_monitor_e2e.py 2311 /tmp/dc-monitor.log

H3C S7506/Comware uses the same script with `comware7` for the V7 layout
(current S7506E software) or `comware` for the V5 layout:

    E2E_DEVICE_CLI=1 E2E_DEVICE_CLI_VENDOR=comware7 E2ESSHD_BANNER=SSH-2.0-H3C-Comware-7.1.064 /tmp/e2esshd 2311 > /tmp/dc-monitor.log 2>&1 &
    python3 tools/e2e/device_monitor_e2e.py 2311 /tmp/dc-monitor.log comware7

The first shot is the overview (CPU, memory, aggregate interface rates); the
second is the interfaces page, one row per port.
"""
import os
import re
import subprocess
import sys
import tempfile
import time

port = sys.argv[1] if len(sys.argv) > 1 else "2311"
log_path = sys.argv[2] if len(sys.argv) > 2 else "/tmp/dc-monitor.log"
vendor = (sys.argv[3] if len(sys.argv) > 3 else "vrp").lower()
comware = vendor in ("comware", "comware7", "h3c", "h3c7")
prompt = "<H3C>" if comware else "<switch>"
paging_command = "screen-length disable" if comware else "screen-length 0 temporary"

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


def cmd(command):
    proc.stdin.write(command + "\n")
    proc.stdin.flush()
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
    for command in script.strip().splitlines():
        command = command.strip()
        if not command:
            continue
        _, status = cmd(command)
        if status.startswith("error"):
            sys.exit(f"{command}: {status}")


# A host whose command line is a switch's, with nothing else configured: the
# banner's vendor is what makes the monitor read it.
run("""
    click "主机"
    settle 300
    click "新建主机"
    settle 500
    click id:shell/dialog-label
    type switch-monitor
    click id:shell/dialog-address
    type 127.0.0.1
    click id:shell/dialog-user
    type tester
    click id:shell/dialog-password
    type secret
    click id:shell/dialog-port
    key backspace
    key backspace
    type """ + port + """
    click "添加主机"
    settle 400
    click "主机"
    settle 300
    dblclick 700 175
    settle 2500
""")
texts, _ = cmd("texts")
if "信任并保存" in texts:
    run('click "信任并保存"')
run(f"""
    waitfor "{prompt}" 8000
    settle 500
    resize 1400 900
    appearance dark
    settle 400
    click id:shell/remote-stats
    settle 800
    waitfor "23.0%" 8000
    waitfor "35.8 MiB/s" 8000
    settle 300
""")
texts, _ = cmd("texts")
check("the monitor shows the device's CPU", "23.0%" in texts, texts)
check("the monitor shows the device's memory", "12%" in texts, texts)
check("the monitor shows the aggregate of every port", "35.8 MiB/s" in texts, texts)
check("no probe was typed into the user's terminal",
      "display cpu-usage" not in texts and "screen-length" not in texts and "display interface" not in texts,
      texts)
run("shot /tmp/motty-switch-monitor.png")

# The interfaces page is the device's second page: one row per physical port.
run("""
    click "网络"
    settle 800
    waitfor "122.1 KiB/s" 8000
""")
texts, _ = cmd("texts")
check("the interfaces page lists a port with its rate", "GigabitEthernet1/0/1" in texts, texts)
check("the port row carries both directions", "122.1 KiB/s" in texts and "61.0 KiB/s" in texts, texts)
run("shot /tmp/motty-switch-network.png")

with open(log_path) as f:
    log = f.read()
sent = re.findall(r'device-cli command="(.*)"', log)
memory_command = "display memory" if comware else "display memory-usage"
for command in (paging_command, "display cpu-usage", memory_command, "display interface"):
    check(f"the sampler ran {command} on the device", command in sent, sent)

proc.stdin.close()
proc.wait(timeout=10)
if failures:
    sys.exit("failed: " + ", ".join(failures))
print("ok")
