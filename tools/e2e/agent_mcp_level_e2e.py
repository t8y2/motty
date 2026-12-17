#!/usr/bin/env python3
"""End to end for the access level of `motty mcp-serve` while it runs (#2200):
the client owns that process, so a level changed in Motty must reach it without
the client restarting anything.

    services=e2esshd on 2248 with E2E_ALLOW_EXEC=1 and a key in HOME/.ssh
    python3 tools/e2e/agent_mcp_level_e2e.py /tmp/motty-head /tmp/motty-bin HOME_DIR [PORT]

The headless window saves a host open to agents, trusts the fixture's key by
connecting once, and leaves the level at its default (read only). A real
`motty mcp-serve` child then starts on the same HOME and data directory. The
window raises and lowers the level; each change must arrive as
notifications/tools/list_changed, the next tools/list must show the new catalog,
and a tool taken away must not run. The settings page is written to
/tmp/agent-mcp-level.png.
"""
import json, os, subprocess, sys, threading, time

head, binary, home = sys.argv[1:4]
port = sys.argv[4] if len(sys.argv) > 4 else "2248"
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


# A host open to agents, whose key the fixture's next connection can trust.
for c in ['click "New Host"', 'settle 500',
          'click id:shell/dialog-label', 'type agent-host',
          'click id:shell/dialog-address', 'type 127.0.0.1',
          'click id:shell/dialog-user', 'type tester',
          'click id:shell/dialog-port', 'key backspace', 'key backspace', 'type ' + port,
          'click "Advanced"', 'settle 400',
          'scroll 700 600 0 1500', 'settle 300',
          'click "Allow MCP agents to connect to this host"',
          'click "Add Host"', 'settle 600',
          'dblclick 400 150', 'waitfor "Trust" 5000',
          'click "Trust and Save"', 'waitfor "tester@e2e" 8000']:
    step(c)

server = subprocess.Popen([binary, "mcp-serve"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, env=dict(env, VIVA_HEADLESS=""),
                          text=True, bufsize=1)
messages, next_id = [], [0]
cond = threading.Condition()


def reader():
    for line in server.stdout:
        try:
            message = json.loads(line)
        except ValueError:
            sys.exit("mcp-serve wrote a line that is not protocol: " + line)
        with cond:
            messages.append(message)
            cond.notify_all()


threading.Thread(target=reader, daemon=True).start()
threading.Thread(target=lambda: [sys.stdout.write("[mcp-serve] " + line) for line in server.stderr], daemon=True).start()


def rpc(method, params=None):
    next_id[0] += 1
    server.stdin.write(json.dumps({"jsonrpc": "2.0", "id": next_id[0], "method": method, "params": params or {}}) + "\n")
    server.stdin.flush()
    deadline = time.time() + 20
    with cond:
        while True:
            for message in list(messages):
                if message.get("id") == next_id[0]:
                    messages.remove(message)
                    return message
            left = deadline - time.time()
            if left <= 0:
                sys.exit(f"no reply to {method}")
            cond.wait(left)


def wait_notification(seconds=10):
    deadline = time.time() + seconds
    with cond:
        while True:
            for message in list(messages):
                if message.get("method") == "notifications/tools/list_changed":
                    messages.remove(message)
                    return True
            left = deadline - time.time()
            if left <= 0:
                return False
            cond.wait(left)


def tools():
    return {tool["name"] for tool in rpc("tools/list")["result"]["tools"]}


def set_level(label):
    for c in ['click "Settings"', 'settle 500', 'click "MCP"', 'settle 500',
              # The permissions are the third section, under connecting a client.
              'scroll 900 500 0 -3000', 'scroll 900 500 0 600', 'settle 400', f'click "{label}"', 'settle 600']:
        step(c)


rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}})
server.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n")
server.stdin.flush()
before = tools()
check("the server starts at the saved level (read only)", "terminal_exec" not in before and "list_hosts" in before, sorted(before))

set_level("Commands")
check("raising the level is announced without a restart", wait_notification())
raised = tools()
check("the raised level offers the command tools", "terminal_exec" in raised and "terminal_start" in raised, sorted(raised))
reply = rpc("tools/call", {"name": "terminal_exec", "arguments": {"command": "echo live-level"}})
text = "".join(part.get("text", "") for part in reply.get("result", {}).get("content", []))
check("a command runs at the new level", "live-level" in text, text[:200])

step("shot /tmp/agent-mcp-level.png")
set_level("Read only")
check("lowering the level is announced without a restart", wait_notification())
lowered = tools()
check("the lowered level takes the command tools away", "terminal_exec" not in lowered and "terminal_start" not in lowered, sorted(lowered))
reply = rpc("tools/call", {"name": "terminal_exec", "arguments": {"command": "echo nope"}})
check("a tool taken away is refused", "error" in reply or reply["result"].get("isError"), reply)

window.stdin.close()
server.stdin.close()
server.wait(timeout=10)
print("FAILED: " + ", ".join(failures) if failures else "the access level reaches a running server")
sys.exit(1 if failures else 0)
