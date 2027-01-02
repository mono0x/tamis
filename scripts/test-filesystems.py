"""Run tamis filesystem tests on disposable macOS RAM disks."""

import os
import plistlib
import re
import signal
import subprocess
import sys
import tempfile
import time
import uuid
from contextlib import contextmanager
from pathlib import Path

HDI = "/usr/bin/hdiutil"
DISK = "/usr/sbin/diskutil"
SECTORS = 262144  # 128 MiB
RAM = f"ram://{SECTORS}"


def plist(*args):
    return plistlib.loads(subprocess.check_output(args, start_new_session=True))


def stop(signum, frame):
    raise SystemExit(128 + signum)


@contextmanager
def defer_interrupts():
    # Finish attaching or detaching before handling a terminal interrupt.
    pending = []
    previous = {sig: signal.signal(sig, lambda n, _: pending.append(n))
                for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        yield
    finally:
        for sig, handler in previous.items():
            signal.signal(sig, handler)
    if pending:
        raise SystemExit(128 + pending[0])


def ram_owner(device):
    # Device numbers can be reused. Verify the image and its process before
    # each operation that could affect another disk.
    for image in plist(HDI, "info", "-plist")["images"]:
        if image.get("image-path") == RAM and any(
            part.get("dev-entry") == device for part in image["system-entities"]
        ):
            pid = image.get("hdid-pid")
            if isinstance(pid, int) and pid > 0:
                return pid
    raise RuntimeError(f"Cannot verify RAM disk owner for {device}. Check hdiutil info.")


def detach(device, owner):
    for delay in (0, 0.25, 0.5, 1, 2):
        time.sleep(delay)
        if ram_owner(device) != owner:
            raise RuntimeError(f"RAM disk owner changed for {device}. Check hdiutil info.")
        if subprocess.run([HDI, "detach", device], start_new_session=True).returncode == 0:
            return
    raise RuntimeError(f"RAM disk still attached at {device}. Check hdiutil info.")


def test_volume(binary, filesystem):
    # Never accept a device or a mount path from the caller.
    label = "TM" + uuid.uuid4().hex[:8].upper()
    mount = Path("/Volumes") / label
    if os.path.lexists(mount):
        raise RuntimeError(f"Mount point exists: {mount}")
    device = owner = None
    try:
        with defer_interrupts():
            try:
                attached = plist(HDI, "attach", "-nomount", "-plist", RAM)
                (entity,) = attached["system-entities"]
                device = entity["dev-entry"]
                if not re.fullmatch(r"/dev/disk[0-9]+", device):
                    raise RuntimeError(f"Unexpected RAM disk attachment: {device!r}")
                owner = ram_owner(device)
            except Exception:
                print("Cannot identify the attachment. Check hdiutil info.", file=sys.stderr)
                raise
            info = plist(DISK, "info", "-plist", device)
            if not (info["DeviceNode"] == device and info["WholeDisk"] and not info["Content"]
                    and info["BusProtocol"] == "Disk Image"
                    and info["TotalSize"] == SECTORS * 512 and ram_owner(device) == owner):
                raise RuntimeError(f"Expected a blank RAM disk: {device}")
            subprocess.run([DISK, "eraseVolume", filesystem, label, device],
                           check=True, start_new_session=True)
        volume = plist(DISK, "info", "-plist", str(mount))
        stores = {part["APFSPhysicalStore"] for part in volume.get("APFSPhysicalStores", [])}
        if (volume["VolumeName"] != label or volume["MountPoint"] != str(mount)
                or info["DeviceIdentifier"] not in stores | {volume["ParentWholeDisk"]}):
            raise RuntimeError(f"Unexpected mount: {mount}")
        print(f"Testing {filesystem} on {device}", flush=True)
        env = dict(os.environ, TMPDIR=str(mount), TAMIS_TEST_FS=filesystem,
                   TAMIS_TEST_MOUNT=str(mount), TAMIS_TEST_HOST=str(binary.parent))
        env.pop("GOTMPDIR", None)
        result = subprocess.run(
            [binary, "-test.run=^TestRAMDisk$", "-test.v", "-test.timeout=2m"],
            cwd="internal/apply", env=env, text=True, errors="backslashreplace", stdout=subprocess.PIPE,
        )
        print(result.stdout, flush=True)
        result.check_returncode()
        if "--- PASS: TestRAMDisk " not in result.stdout or "--- SKIP:" in result.stdout:
            raise RuntimeError(f"Incomplete test run on {filesystem}")
    finally:
        if owner is not None:
            with defer_interrupts():
                detach(device, owner)


if __name__ == "__main__":
    if sys.platform != "darwin":
        sys.exit("This task requires macOS.")

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGHUP, stop)
    with tempfile.TemporaryDirectory() as host:
        binary = Path(host) / "apply.test"
        subprocess.run(["go", "test", "-c", "-o", binary, "./internal/apply"], check=True)
        if subprocess.check_output([binary, "-test.list=^TestRAMDisk$"], text=True).strip() != "TestRAMDisk":
            sys.exit("Missing TestRAMDisk")
        for filesystem in ("APFS", "APFSX", "ExFAT"):
            test_volume(binary, filesystem)
