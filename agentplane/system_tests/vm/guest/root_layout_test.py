import json
import os
import subprocess
from typing import Any

import pytest
from python.runfiles import Runfiles


def test_root_run_is_the_fixture_symlink_in_all_images() -> None:
    runfiles_root = Runfiles.CreateOrRaise().root()
    closure = runfiles_root / os.environ["EROFS_CLOSURE_RLOCATION"]
    tool = runfiles_root / os.environ["EROFS_TOOL_RLOCATION"]

    for image_key in ("ROOT_IMAGE_RLOCATION", "ROOT_PROFILE_IMAGE_RLOCATION"):
        image = runfiles_root / os.environ[image_key]

        inode = subprocess.run(
            [tool, closure, "dump.erofs", "--path=/var/run", image], check=True, capture_output=True, text=True
        ).stdout
        assert "symlink file" in inode, f"{image_key}: {inode}"

        target = subprocess.run(
            [tool, closure, "dump.erofs", "--cat", "--path=/var/run", image], check=True, capture_output=True, text=True
        ).stdout
        assert target == "/run", f"{image_key}: {target}"


def _contract_and_fstab() -> tuple[dict[str, Any], list[list[str]]]:
    runfiles_root = Runfiles.CreateOrRaise().root()
    contract = json.loads((runfiles_root / os.environ["VM_GUEST_CONTRACT_RLOCATION"]).read_text(encoding="utf-8"))
    fstab = (runfiles_root / os.environ["FSTAB_RLOCATION"]).read_text(encoding="utf-8")
    return contract, [
        entry.split() for entry in fstab.splitlines() if entry.strip() and not entry.lstrip().startswith("#")
    ]


@pytest.mark.parametrize("volume", ["state", "environment_runtime_workload_trust"])
def test_virtiofs_mount_matches_guest_contract(volume: str) -> None:
    contract, fstab_entries = _contract_and_fstab()
    declared = contract[volume]
    mounts = [entry for entry in fstab_entries if len(entry) >= 3 and entry[1] == declared["mount"]]
    assert len(mounts) == 1, f"expected one {volume} mount for {declared['mount']}, got {mounts}"
    assert mounts[0][:3] == [declared["volume_name"], declared["mount"], declared["filesystem"]]


def test_guest_boot_needs_no_runtime_claim() -> None:
    contract, fstab_entries = _contract_and_fstab()
    assert "runtime_volume" not in contract
    assert "/runtime" not in {entry[1] for entry in fstab_entries}


def test_workload_trust_directory_matches_guest_contract() -> None:
    runfiles_root = Runfiles.CreateOrRaise().root()
    contract, _ = _contract_and_fstab()
    workload_trust = contract["environment_runtime_workload_trust"]
    tmpfiles = (runfiles_root / os.environ["RUNTIME_TMPFILES_RLOCATION"]).read_text(encoding="utf-8")
    tmpfiles_entries = [
        entry.split() for entry in tmpfiles.splitlines() if entry.strip() and not entry.lstrip().startswith("#")
    ]
    assert ["d", workload_trust["mount"], "0755", "root", "root", "-"] in tmpfiles_entries


if __name__ == "__main__":
    import pytest_bazel

    pytest_bazel.main()
