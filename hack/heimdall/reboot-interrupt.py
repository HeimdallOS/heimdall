#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Drive the terminal prompt on the disposable worker in reboot-hung-nfs.sh."""

import os
import pty
import select
import signal
import sys
import time


def expect(fd, marker, seconds):
    deadline = time.monotonic() + seconds
    output = b""
    while marker not in output:
        left = deadline - time.monotonic()
        if left <= 0 or not select.select([fd], [], [], left)[0]:
            raise TimeoutError(f"waiting for {marker!r}")
        chunk = os.read(fd, 8192)
        if not chunk:
            raise EOFError(f"waiting for {marker!r}")
        sys.stdout.buffer.write(chunk)
        sys.stdout.flush()
        output += chunk
    return output


def main():
    binary, worker = sys.argv[1:]
    print(f"$ talosctl -n {worker} reboot --wait --progress=plain", flush=True)
    pid, fd = pty.fork()
    if pid == 0:
        os.execv(binary, [binary, "-n", worker, "reboot", "--wait", "--progress=plain"])
    try:
        expect(fd, b"shutdown deadline armed", 60)
        # Allow shutdown to enter pod cleanup while NFS is unreachable.
        time.sleep(5)
        os.write(fd, b"\x03")
        status = expect(fd, b"Press Ctrl+C again", 10)
        if b"Last phase" not in status or b" left." not in status:
            raise RuntimeError("missing phase or deadline")
        os.write(fd, b"\x03")
        expect(fd, b"Type yes to confirm", 10)
        os.write(fd, b"yes\n")
        expect(fd, b"Requested forced reboot", 20)
    finally:
        # The outer scenario checks the new boot ID and Kubernetes readiness.
        os.close(fd)
        if not os.waitpid(pid, os.WNOHANG)[0]:
            os.kill(pid, signal.SIGKILL)
            os.waitpid(pid, 0)


if __name__ == "__main__":
    main()
