"""Stack sampler for the Lean operations binary.

`perf --call-graph` yields no Lean frames (no frame pointers; DWARF unwinding
failed) and Yama ptrace_scope=1 blocks attaching, so gdb launches the binary,
stops it with SIGSTOP from a detached shell every PMP_IV seconds, and appends
`bt 30` plus the outermost 40 frames of every thread to PMP_OUT.

  PMP_OUT=samples.txt PMP_IV=0.5 DEBUNDLE_LEAN_MODULE_IO=... \
    gdb -q -batch -x pmp.py --args operations_core SOURCE.js OPS.json OUT
"""

import os
import subprocess
import time
from pathlib import Path

import gdb  # gazelle:ignore gdb

out = os.environ["PMP_OUT"]
iv = float(os.environ.get("PMP_IV", "1"))
for c in [
    "set pagination off",
    "set print thread-events off",
    "set print inferior-events off",
    "handle SIGPIPE nostop noprint pass",
    "handle SIGSTOP stop print nopass",
    "handle SIGCHLD nostop noprint pass",
    "set detach-on-fork on",
    "set follow-fork-mode parent",
]:
    gdb.execute(c)
gdb.execute("starti", to_string=True)
pid = gdb.selected_inferior().pid
n = 0
with Path(out).open("w") as f:
    while True:
        subprocess.run(["sh", "-c", f"(sleep {iv}; kill -STOP {pid}) >/dev/null 2>&1 &"], check=True)
        try:
            gdb.execute("continue", to_string=True)
        except gdb.error as e:
            print("continue error", e)
            break
        if not gdb.selected_inferior().pid:
            break
        try:
            s = (
                gdb.execute("thread apply all bt 30", to_string=True)
                + "\n--- outer\n"
                + gdb.execute("thread apply all bt -40", to_string=True)
            )
        except gdb.error:
            break
        f.write(f"=== {n} {time.time()}\n")
        f.write(s)
        f.flush()
        n += 1
