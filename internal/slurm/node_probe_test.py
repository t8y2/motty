"""Offline producer tests. Ownership, unit conversions and rates are tested in Go."""
import base64
import io
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import node_probe as probe


def frames(text):
    for line in text.splitlines():
        fields = base64.b64decode(line).decode().split("\0")
        assert fields[-3:] == ["end", "", ""]
        yield list(zip(fields[::2], fields[1::2]))


class NodeProbeTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.proc = self.root / "proc"
        (self.proc / "self").mkdir(parents=True)
        (self.proc / "self/cgroup").write_text("0::/job_42/step_extern")
        (self.proc / "uptime").write_text("99.25 200.00\n")
        for mock in (patch.object(probe, "ROOT", str(self.root)), patch.object(probe, "PROC", str(self.proc)),
                     patch.object(os, "getuid", create=True, return_value=17),
                     patch.object(os, "sysconf", create=True, return_value=100),
                     patch("signal.alarm", create=True), patch("time.sleep")):
            mock.start()
            self.addCleanup(mock.stop)

    def run_probe(self, *args, requests=""):
        with patch.object(sys, "stdin", io.StringIO(requests)), patch.object(sys, "stdout", new_callable=io.StringIO) as out:
            probe.main(args)
            return list(frames(out.getvalue()))

    def test_raw_unified(self):
        group = self.root / "system.slice/slurmstepd.scope/job_42"
        group.mkdir(parents=True)
        (group / "cpu.stat").write_bytes(b"usage_usec 2400000\n")
        (group / "memory.stat").write_bytes(b"anon 123\nfile 200\n")
        (group / "memory.current").write_bytes(b"456\n")
        frame, = self.run_probe("--initial", "42", "43")
        self.assertEqual(frame.count(("job", "42")), 2)
        self.assertNotIn(("job", "43"), frame)
        self.assertIn(("next", ""), frame)
        self.assertIn(("cpu.stat", "usage_usec 2400000\n"), frame)
        self.assertIn(("memory.stat", "anon 123\nfile 200\n"), frame)
        self.assertIn(("memory.current", "456\n"), frame)

    def test_raw_extern_process(self):
        mem = self.root / "memory/slurm/uid_17/job_42/step_extern"
        cpu = self.root / "cpuacct/slurm/uid_17/job_42"
        mem.mkdir(parents=True)
        cpu.mkdir(parents=True)
        (cpu / "cpuacct.usage").write_text("6000000000")
        (mem / "cgroup.procs").write_text("12\n")
        (self.proc / "12").mkdir()
        (self.proc / "12/stat").write_bytes(b"12 (name with\nspaces) R 4 5")
        frame, = self.run_probe("42")
        self.assertIn(("stat", "12 (name with\nspaces) R 4 5"), frame)
        self.assertIn(("cpuacct.usage", "6000000000"), frame)
        self.assertIn(("missing.cpuacct", "step_extern"), frame)
        (cpu / "step_extern").mkdir()
        frame, = self.run_probe("42")
        self.assertIn(("cpuacct.usage", "6000000000"), frame)

    def test_step_checks_id_and_samples_once_per_request(self):
        with patch.dict(os.environ, {"SLURM_JOB_ID": "42"}):
            self.assertFalse(self.run_probe("--gpu-step", "43", "-", requests="sample\n"))
            a, b = self.run_probe("--gpu-step", "42", "-", requests="sample\nsample\n")
            self.assertIn(("next", ""), a)
            self.assertNotIn(("next", ""), b)

    def test_raw_nvml_and_pmon(self):
        with patch.object(probe, "_devices", {4: lambda: {"used": 1048576}}), \
                patch.object(probe, "command", return_value=b"# gpu pid sm fb\n0 12 15 100"):
            frame, = self.run_probe("--gpu", "42")
            self.assertIn("1048576", dict(frame)["nvml"])
            self.assertIn(("pmon", "# gpu pid sm fb\n0 12 15 100"), frame)


if __name__ == "__main__":
    unittest.main()
