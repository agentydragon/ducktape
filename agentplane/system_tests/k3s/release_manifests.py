"""Load and apply the pinned YAML releases installed into the k3s system-test stack."""

import os
from collections.abc import Callable
from pathlib import Path
from typing import Any

import yaml
from python.runfiles import Runfiles

from agentplane.system_tests.driver.tracing import tracer


def load_release_manifest(path: Path, name: str) -> list[dict[str, Any]]:
    with tracer.start_as_current_span("system_test.release_manifest.load", attributes={"manifest.name": name}) as span:
        source = path.read_text(encoding="utf-8")
        objects = [doc for doc in yaml.load_all(source, Loader=yaml.CSafeLoader) if doc]
        span.set_attribute("manifest.bytes", path.stat().st_size)
        span.set_attribute("manifest.documents", len(objects))
    return objects


def release_manifest(variable: str) -> list[dict[str, Any]]:
    return load_release_manifest(Runfiles.CreateOrRaise().root() / os.environ[variable], variable)


def apply_release(kubectl: Callable[..., str], objects: list[dict[str, Any]]) -> None:
    kubectl("apply", "--server-side", "-f", "-", input_text=yaml.safe_dump_all(objects))
