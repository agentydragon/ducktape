"""Readiness of newly installed CRDs in the k3s fixtures."""

from collections.abc import Callable, Sequence
from time import monotonic

from tenacity import Retrying, retry_if_exception, stop_after_delay, wait_fixed


def wait_for_established(kubectl: Callable[..., str], crds: Sequence[str], *, timeout_seconds: int) -> None:
    # kubectl's condition waiter errors while a new CRD's conditions are still null.
    deadline = monotonic() + timeout_seconds
    for attempt in Retrying(
        stop=stop_after_delay(timeout_seconds),
        wait=wait_fixed(1),
        retry=retry_if_exception(
            lambda error: isinstance(error, RuntimeError) and ".status.conditions accessor error: <nil>" in str(error)
        ),
        reraise=True,
    ):
        with attempt:
            kubectl(
                "wait", "--for=condition=Established", *crds,
                f"--timeout={max(0, deadline - monotonic()):.3f}s",
            )  # fmt: skip
