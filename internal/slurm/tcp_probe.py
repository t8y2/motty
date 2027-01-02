"""Job-scoped listener or fixed-target relay. Boot configuration comes from stdin."""
import errno
import ipaddress
import json
import os
import random
import select
import signal
import socket
import ssl
import struct
import sys
import tempfile
import threading
import time


def report(**fields):
    print(json.dumps(fields), flush=True)


def server_context(cfg):
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.verify_mode = ssl.CERT_REQUIRED
    ctx.load_verify_locations(cadata=cfg["client"])
    if hasattr(ctx, "minimum_version"):
        ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    else:
        ctx.options |= ssl.OP_NO_TLSv1 | ssl.OP_NO_TLSv1_1
    pem = (cfg.pop("key") + cfg["cert"]).encode("ascii")
    # Python's ssl module takes a filename. On Linux use an unnamed file.
    if os.path.isdir("/proc/self/fd"):
        with tempfile.TemporaryFile() as f:
            f.write(pem)
            f.flush()
            ctx.load_cert_chain("/proc/self/fd/" + str(f.fileno()))
    else:
        with tempfile.TemporaryDirectory() as directory:
            path = os.path.join(directory, "identity.pem")
            with open(path, "xb") as f:
                f.write(pem)
            ctx.load_cert_chain(path)
    return ctx


def ports(bounds):
    lo, hi = bounds
    if not lo:
        return [0]
    return random.SystemRandom().sample(range(lo, hi + 1), min(128, hi - lo + 1))


def bind_listener(hosts, bounds):
    for host in hosts:
        if not host:
            continue
        try:
            candidates = socket.getaddrinfo(host, 0, type=socket.SOCK_STREAM)
        except socket.gaierror:
            continue
        for family, _, _, _, addr in candidates:
            ip = ipaddress.ip_address(addr[0])
            if not ip.is_private or ip.is_unspecified or ip.is_multicast or ip.is_link_local:
                continue
            for port in ports(bounds):
                sock = socket.socket(family, socket.SOCK_STREAM)
                try:
                    if hasattr(socket, "SO_EXCLUSIVEADDRUSE"):
                        sock.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
                    sock.bind((addr[0], port))
                    sock.listen(4)
                    return sock
                except OSError as err:
                    sock.close()
                    if err.errno == errno.EADDRNOTAVAIL:
                        break
                    if err.errno not in (errno.EADDRINUSE, errno.EACCES):
                        raise
            else:
                raise OSError(errno.EADDRINUSE, "no free port")
    raise OSError(errno.EADDRNOTAVAIL, "no private interface")


def send_frame(conn, data):
    conn.sendall(struct.pack("!I", len(data)) + data)


def serve(conn, cfg):
    job = cfg["job"]
    first = True
    while True:
        conn.settimeout(120)
        try:
            op = conn.recv(1)
        except socket.timeout:
            return True
        if not op:
            return False
        conn.settimeout(5)
        if op == b"S":
            args = [job]
            if first:
                args.append("--initial")
            if cfg["gpu"]:
                args.append("--gpu")
            if hasattr(signal, "alarm"):
                signal.alarm(20)
            send_frame(conn, collect(args, step=True, binary=True))
            if hasattr(signal, "alarm"):
                signal.alarm(0)
            first = False
        elif op == b"P":
            send_frame(conn, b"pong")
        elif op == b"I":
            send_frame(conn, job.encode("ascii"))
        elif op == b"X":
            send_frame(conn, b"bye")
            return True
        else:
            return False


def relay(conn, target):
    # Only this boot-time peer is reachable. The inner TLS session ends at the job.
    with socket.create_connection(target, timeout=5) as upstream:
        conn.settimeout(5)
        while True:
            ready = [conn] if conn.pending() else select.select([conn, upstream], [], [], 120)[0]
            if not ready:
                return True
            for src in ready:
                data = src.recv(32768)
                if not data:
                    return
                (upstream if src is conn else conn).sendall(data)


def control_eof():
    # Only the parent owns this pipe. No commands or samples travel on it.
    try:
        while os.read(0, 1):
            pass
    finally:
        os._exit(0)


def listen():
    cfg = json.loads(sys.stdin.readline())
    target = cfg.get("target")
    if target:
        # The login interface used for this authenticated control session.
        peer = os.environ.get("SSH_CONNECTION", "").split()
        hosts = [peer[2]] if len(peer) == 4 else []
    else:
        if os.environ.get("SLURM_JOB_ID") != cfg["job"]:
            report(error="job")
            return
        hosts = cfg["hosts"]
    ctx = server_context(cfg)
    if hasattr(signal, "alarm"):
        signal.alarm(0)
    with bind_listener(hosts, cfg["ports"]) as sock:
        ip, port = sock.getsockname()[:2]
        report(ip=ip, port=port, host=socket.gethostname(), job=cfg["job"])
        threading.Thread(target=control_eof, daemon=True).start()
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            sock.settimeout(max(0.01, deadline - time.monotonic()))
            try:
                raw, _ = sock.accept()
            except socket.timeout:
                return
            with raw:
                raw.settimeout(5)
                try:
                    conn = ctx.wrap_socket(raw, server_side=True)
                except OSError:
                    continue
                with conn:
                    try:
                        if target:
                            if relay(conn, target):
                                return
                        elif serve(conn, cfg):
                            return
                    except OSError:
                        pass
            deadline = time.monotonic() + 60


if __name__ == "__main__":
    try:
        listen()
    except OSError as failure:
        report(error="ports" if failure.errno == errno.EADDRINUSE else "listener")
    except Exception:
        report(error="listener")
