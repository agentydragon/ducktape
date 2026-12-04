"""Run a Go controller test binary as PID 1 in a private PID namespace."""

import asyncio
import importlib
import os

import pytest
import pytest_bazel
from python.runfiles import Runfiles
from testcontainers.core import testcontainers_config

from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from third_party.containers import ryuk

_GO_SHARDS = int(os.environ["PID1_GO_TEST_SHARDS"])


# Collect one wrapper per shard so pytest's Bazel sharding starts a Go binary in each shard.
@pytest.mark.parametrize("shard_index", range(_GO_SHARDS))
async def test_go_suite(shard_index: int) -> None:
    test_image = importlib.import_module(os.environ["PID1_GO_TEST_IMAGE"]).LAYOUT_RLOCATION
    load_oci_image(ryuk.LAYOUT_RLOCATION, image_ref=testcontainers_config.ryuk_image)
    image_ref = load_oci_image(test_image)
    binary = (Runfiles.CreateOrRaise().root() / os.environ["PID1_GO_TEST_RUNFILE"]).resolve()
    test_name = "pid1-go-test"
    if _GO_SHARDS > 1:
        test_name += f"/shard-{shard_index + 1}"
    container = (
        LoggedContainer(image_ref, test_name=test_name)
        .with_kwargs(network_mode="host", user="0:0", pids_limit=512, mem_limit="1g")
        .with_volume_mapping(str(binary), "/go-test", mode="ro")
        .with_command("/go-test -test.v")
    )
    if _GO_SHARDS > 1:
        # rules_go's generated test main partitions the complete Go test list.
        container.with_env("TEST_TOTAL_SHARDS", str(_GO_SHARDS))
        container.with_env("TEST_SHARD_INDEX", str(shard_index))
        container.with_env("TEST_SHARD_STATUS_FILE", "/tmp/go-test-shard-status")
    with container:
        result = await asyncio.to_thread(container.get_wrapped_container().wait)
        assert result["StatusCode"] == 0, f"Go test failed; see {test_name}/container.log"


if __name__ == "__main__":
    pytest_bazel.main()
