"""Read node counters. Motty resolves job ownership, units and rates locally."""
import base64
import glob
import json
import os
import signal
import socket
import subprocess
import sys
import time

ROOT = "/sys/fs/cgroup"
PROC = "/proc"


def read(path):
    try:
        with open(path, "rb") as stream:
            return stream.read()
    except OSError:
        return b""


def command(*args):
    try:
        return subprocess.check_output(args, timeout=3, stderr=subprocess.DEVNULL)
    except (OSError, subprocess.SubprocessError):
        return b""


def groups(job):
    # Restrict discovery to Slurm directories for this UID and the requested job.
    uid = "uid_" + str(os.getuid())
    name = "job_" + job
    for base in ("slurm", "slurm_" + socket.gethostname().split(".")[0]):
        relative = os.path.join(base, uid, name)
        memory = os.path.join(ROOT, "memory", relative)
        if os.path.isdir(memory):
            cpu = os.path.join(ROOT, "cpuacct", relative)
            if not os.path.isdir(cpu):
                cpu = os.path.join(ROOT, "cpu,cpuacct", relative)
            return memory, cpu, False
    for pattern in ("system.slice/slurmstepd.scope/", "system.slice/*_slurmstepd.scope/",
                    "slurmstepd.scope/", "slurm/" + uid + "/"):
        for group in glob.glob(os.path.join(ROOT, pattern, name)):
            if os.path.isdir(group):
                return group, group, True
    return None


def nvml_devices():
    # Keep device handles for the lifetime of a single sampler.
    import ctypes as ct
    import warnings
    try:
        with warnings.catch_warnings():
            warnings.simplefilter("ignore", FutureWarning)
            import pynvml as nv
    except ImportError:
        nv = None
    if nv:
        nv.nvmlInit()
        def sample(h):
            try:
                mem = nv.nvmlDeviceGetMemoryInfo(h, nv.nvmlMemory_v2)
            except (AttributeError, TypeError, nv.NVMLError):
                mem = nv.nvmlDeviceGetMemoryInfo(h)
            def optional(fn):
                try:
                    return fn()
                except nv.NVMLError:
                    return -1
            return dict(used=mem.used, total=mem.total,
                        util=optional(lambda: nv.nvmlDeviceGetUtilizationRates(h).gpu),
                        temp=optional(lambda: nv.nvmlDeviceGetTemperature(h, 0)),
                        power=optional(lambda: nv.nvmlDeviceGetPowerUsage(h)),
                        model=decode(nv.nvmlDeviceGetName(h)))
        for i in range(nv.nvmlDeviceGetCount()):
            h = nv.nvmlDeviceGetHandleByIndex(i)
            try:
                if nv.nvmlDeviceGetMigMode(h)[0]:
                    raise ValueError("MIG")
            except (nv.NVMLError_NotSupported, AttributeError):
                pass
            yield nv.nvmlDeviceGetMinorNumber(h), lambda h=h: sample(h)
        return

    lib = ct.CDLL("libnvidia-ml.so.1")
    uint = ct.c_uint

    def call(func, *args):
        if func(*args):
            raise OSError("NVML")

    def read(func, *args, kind=uint):
        value = kind()
        call(func, *args, ct.byref(value))
        return value

    def optional(name, *args, kind=uint):
        try:
            return read(getattr(lib, name), *args, kind=kind)
        except (AttributeError, OSError):
            return None

    class Memory(ct.Structure):
        _fields_ = [("version", uint)] + [(f, ct.c_ulonglong) for f in
                                          ("total", "reserved", "free", "used")]

    def sample(h):
        v = Memory(version=(2 << 24) | ct.sizeof(Memory))
        try:
            call(lib.nvmlDeviceGetMemoryInfo_v2, h, ct.byref(v))
            used, total = v.used, v.total
        except (AttributeError, OSError):
            total, _, used = read(lib.nvmlDeviceGetMemoryInfo, h, kind=ct.c_ulonglong * 3)
        u = optional("nvmlDeviceGetUtilizationRates", h, kind=uint * 2)
        temp = optional("nvmlDeviceGetTemperature", h, 0)
        power = optional("nvmlDeviceGetPowerUsage", h)
        label = ct.create_string_buffer(128)
        call(lib.nvmlDeviceGetName, h, label, len(label))
        return dict(used=used, total=total, util=u[0] if u else -1,
                    temp=temp.value if temp else -1, power=power.value if power else -1,
                    model=decode(label.value))

    call(lib.nvmlInit_v2)
    for i in range(read(lib.nvmlDeviceGetCount_v2).value):
        h = read(lib.nvmlDeviceGetHandleByIndex_v2, i, kind=ct.c_void_p)
        mode, pending = uint(), uint()
        if hasattr(lib, "nvmlDeviceGetMigMode") and not lib.nvmlDeviceGetMigMode(
                h, ct.byref(mode), ct.byref(pending)) and mode.value:
            raise ValueError("MIG")
        yield read(lib.nvmlDeviceGetMinorNumber, h).value, lambda h=h: sample(h)


def decode(value):
    return value.decode("utf8", "replace") if isinstance(value, bytes) else value


_devices = None


def gpu(emit, step):
    global _devices
    if not step and os.environ.get("SLURM_JOB_ID", "").isdigit():
        emit("allocation", command("scontrol", "-d", "-o", "show", "job", os.environ["SLURM_JOB_ID"]))
    try:
        if _devices is None:
            _devices = dict(nvml_devices())
        if _devices:
            emit("nvml", json.dumps([dict(fn(), minor=i) for i, fn in _devices.items()]))
    except Exception:
        _devices = {}
    if not _devices:
        for path in glob.glob(PROC + "/driver/nvidia/gpus/*/information"):
            emit("pci", read(path))
        emit("smi", command("nvidia-smi", "--query-gpu=index,pci.bus_id,mig.mode.current,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw,name",
                            "--format=csv,noheader,nounits"))
    emit("pmon", command("nvidia-smi", "pmon", "-s", "um", "-c", "1"))


def snapshot(emit, job, want_gpu):
    paths = groups(job)
    if not paths:
        return
    mem, cpu, unified = paths
    inode = os.stat(mem).st_ino
    emit("job", job)
    emit("group", inode)
    emit("time", read(PROC + "/uptime"))
    emit("memory.stat", read(mem + "/memory.stat"))
    if unified:
        emit("memory.current", read(mem + "/memory.current"))
        counter = read(cpu + "/cpu.stat")
        emit("cpu.stat", counter)
    else:
        emit("memory.use_hierarchy", read(mem + "/memory.use_hierarchy"))
        emit("memory.usage_in_bytes", read(mem + "/memory.usage_in_bytes"))
        counter = read(cpu + "/cpuacct.usage")
        emit("cpuacct.usage", counter)
        # Only collect the alternate source when the controller is incomplete.
        for step in glob.glob(mem + "/step_*"):
            if not os.path.isdir(os.path.join(cpu, os.path.basename(step))):
                emit("missing.cpuacct", os.path.basename(step))
                counter = b""
                break
    if counter and not want_gpu:
        return
    count = 0
    for directory, _, files in os.walk(mem):
        if "cgroup.procs" not in files:
            continue
        pids = read(directory + "/cgroup.procs")
        emit("pids", pids)
        if not counter:
            for pid in pids.split():
                count += 1
                if count > 4096:
                    emit("overflow", 1)
                    return
                if pid.isdigit():
                    emit("stat", read(PROC + "/" + pid.decode("ascii") + "/stat"))


def collect(args, step=False, binary=False):
    # Encode the entire NUL-delimited frame once. File contents may contain newlines.
    frame = bytearray()
    def emit(key, value):
        frame.extend(key.encode() + b"\0")
        frame.extend(value if isinstance(value, bytes) else str(value).encode())
        frame.append(0)
        if len(frame) > 3 << 20:
            raise ValueError("frame too large")

    emit("host", socket.gethostname())
    emit("hz", os.sysconf("SC_CLK_TCK"))
    emit("self", read(PROC + "/self/cgroup"))
    emit("env", os.environ.get("SLURM_JOB_ID", ""))
    jobs = [arg for arg in args if arg.isdigit()]
    for baseline in ([True, False] if "--initial" in args else [False]):
        for job in jobs:
            try:
                snapshot(emit, job, not baseline and "--gpu" in args)
            except OSError:
                continue
        if baseline:
            emit("next", "")
            time.sleep(1)
    if "--gpu" in args:
        gpu(emit, step)
    emit("end", "")
    if binary:
        return frame
    print(base64.b64encode(frame).decode("ascii"), flush=True)


def main(args):
    if args[0] == "--gpu-step":
        first = True
        signal.alarm(30)
        for line in sys.stdin:
            signal.alarm(20)
            if line.split() != ["sample"] or os.environ.get("SLURM_JOB_ID") != args[1]:
                return
            request = [args[1]]
            if first:
                request.append("--initial")
            if args[2] != "-":
                request.append("--gpu")
            collect(request, True)
            first = False
            signal.alarm(360)
    else:
        signal.alarm(15)
        collect(args)


if __name__ == "__main__" and sys.argv[1:] != ["--tcp"]:
    main(sys.argv[1:])
