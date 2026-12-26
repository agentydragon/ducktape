import json
import os

import pytest
from python.runfiles import Runfiles

_runfiles_root = Runfiles.CreateOrRaise().root()
_DISKS = json.loads((_runfiles_root / os.environ["FIRECRACKER_GUEST_CONTRACT_RLOCATION"]).read_text(encoding="utf-8"))[
    "disks"
]
_FSTAB = [
    line.split()
    for line in (_runfiles_root / os.environ["FSTAB_RLOCATION"]).read_text(encoding="utf-8").splitlines()
    if line.strip() and not line.lstrip().startswith("#")
]


# The kernel command line mounts the root disk; every other launcher drive is an fstab entry.
@pytest.mark.parametrize("disk", sorted(name for name, disk in _DISKS.items() if disk["mount"] != "/"))
def test_drive_mount_matches_guest_contract(disk: str) -> None:
    declared = _DISKS[disk]
    mounts = [entry for entry in _FSTAB if entry[0] == declared["device"]]
    assert len(mounts) == 1, f"expected one fstab entry for {declared['device']}, got {mounts}"
    _, mount, filesystem, options = mounts[0][:4]
    assert (mount, filesystem) == (declared["mount"], declared["filesystem"])
    assert ("ro" in options.split(",")) == declared["read_only"]


if __name__ == "__main__":
    import pytest_bazel

    pytest_bazel.main()
