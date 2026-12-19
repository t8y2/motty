#!/usr/bin/env python3
"""End to end for the access level of the HTTP MCP server (#2583): a client
keeps the session it initialized when the level changes in Motty.

    go build -tags vivahead -o /tmp/motty-head ./cmd/motty
    python3 tools/e2e/mcp_http_level_e2e.py /tmp/motty-head [HOME_DIR]

The headless window turns the server on in Settings > MCP; the address and the
token are read from the copy buttons. A client that speaks HTTP initializes
once. The window then raises and lowers the level, each change through the
real settings page: every later call on that same session must be answered,
the tool list must follow the level, and a command must again be refused once
the level is back to read only. HOME_DIR keeps its files for a look afterwards;
without it the run uses a fresh one and removes it.
"""
import json, os, re, shutil, subprocess, sys, tempfile, threading, urllib.error, urllib.request

head = sys.argv[1]
home = sys.argv[2] if len(sys.argv) > 2 else tempfile.mkdtemp(prefix="motty-mcp-http-level-")
data = os.path.join(home, "motty-data")
os.makedirs(data, exist_ok=True)

failures = []


def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + ("" if ok else f"  {detail}"))
    if not ok:
        failures.append(name)


env = dict(os.environ, VIVA_HEADLESS="1", HOME=home, MOTTY_DATA_DIR=data, MOTTY_LANG="en")
window = subprocess.Popen([head], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, env=env, text=True, bufsize=1)
assert window.stdout.readline().startswith("ok ready")


def cmd(c):
    window.stdin.write(c + "\n"); window.stdin.flush()
    out = []
    while True:
        line = window.stdout.readline()
        if line == "":
            sys.exit("the window ended: " + window.stderr.read())
        line = line.rstrip("\n")
        if line.startswith(("ok", "error")):
            return "\n".join(out), line
        out.append(line)


def step(c):
    out, reply = cmd(c)
    if reply.startswith("error"):
        sys.exit(f"{c}: {reply}\n{out[-800:]}")


# The server, its address and its token, as a person reads them off the page.
for c in ['click "Settings"', 'settle 500', 'click "MCP"', 'settle 500',
          'click id:ai-settings/ai-set-mcp-enabled', 'settle 800',
          # The address and the token are the HTTP service's details, below the fold.
          'scroll 900 500 0 1400', 'settle 600',
          'expect state id:ai-settings/ai-set-mcp-copy-url enabled',
          'click id:ai-settings/ai-set-mcp-copy-url', 'settle 300']:
    step(c)
_, reply = cmd("clip")
url = re.search(r"(http://127\.0\.0\.1:\d+/mcp)", json.loads(reply[len("ok "):]))
step('click id:ai-settings/ai-set-mcp-copy-token')
step('settle 300')
_, reply = cmd("clip")
token = json.loads(reply[len("ok "):])
if not url or not token:
    sys.exit("no address or token on the settings page")
url, token = url.group(1), token

session = ""


def rpc(method, params=None):
    global session
    body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": method, "params": params or {}}).encode()
    headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Authorization": "Bearer " + token}
    if session:
        headers["Mcp-Session-Id"] = session
    request = urllib.request.Request(url, body, headers)
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            if method == "initialize":
                session = response.headers.get("Mcp-Session-Id", "")
            return response.status, response.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def call(name, args=None):
    global session
    status, data = rpc("tools/call", {"name": name, "arguments": args or {}})
    if status != 200:
        return status, "", False
    reply = json.loads(data)
    if "result" not in reply:
        return status, reply.get("error", reply), True
    return status, "".join(part.get("text", "") for part in reply["result"]["content"]), reply["result"].get("isError", False)


def tools():
    status, data = rpc("tools/list")
    return {tool["name"] for tool in json.loads(data)["result"]["tools"]} if status == 200 else set()


def set_level(*commands):
    for c in ['click "Settings"', 'settle 500', 'click "MCP"', 'settle 500', *commands]:
        step(c)


# The window keeps draining its events while the tool call reaches it.
def pump(ms):
    thread = threading.Thread(target=lambda: results.append(call(*pending)))
    thread.start(); step(f"settle {ms}"); thread.join(timeout=20)
    return results[-1]


results, pending = [], []
status, data = rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}})
check("initialize", status == 200 and session != "" and "motty" in data, f"{status} {data[:100]}")

pending[:] = ["list_sessions"]
status, text, failed = pump(1500)
check("a call is answered on the session", status == 200 and not failed, f"{status} {text[:100]}")
check("read only offers no note editing", "note_edit" not in tools(), sorted(tools()))

# The page keeps the offset the token left it at: from the top, the access
# levels are one screen down. The HTTP level's "Allow all" is the one named
# exactly so; the stdio one says "on hosts" and the hosts choice "All hosts".
set_level('scroll 900 500 0 -3000', 'scroll 900 500 0 600', 'settle 400', 'click "Allow all"', 'settle 500', 'click "Allow all operations"', 'settle 800')
status, text, failed = pump(1500)  # the issue's own step: list_sessions after the change
check("the session survives raising the level to full access", status == 200 and not failed, f"{status} {text[:100]}")
check("the tool list follows the raised level", "note_edit" in tools(), sorted(tools()))

set_level('scroll 900 500 0 -3000', 'scroll 900 500 0 600', 'settle 400', 'click "Observe"', 'settle 800')
pending[:] = ["list_sessions"]
status, text, failed = pump(1500)
check("the session survives lowering the level", status == 200 and not failed, f"{status} {text[:100]}")
pending[:] = ["terminal_exec", {"command": "echo nope"}]
status, text, failed = pump(1500)
check("the lowered level refuses a command again", failed and "read-only" in text, f"{status} {text[:100]}")
check("the tool list follows the lowered level", "note_edit" not in tools(), sorted(tools()))

window.stdin.write("quit\n"); window.stdin.flush()
window.wait(timeout=10)
if len(sys.argv) <= 2:
    shutil.rmtree(home, ignore_errors=True)
print("FAILED: " + ", ".join(failures) if failures else "the HTTP access level changes without costing a session")
sys.exit(1 if failures else 0)
