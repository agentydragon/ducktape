"""Render the output-base GC verdicts as a report."""

import logging
import os
from collections.abc import Sequence
from datetime import UTC, datetime
from pathlib import Path

import humanize
from tabulate import tabulate

from devinfra.gc.output_base_gc import (
    HASHED_BASE_RE,
    Inspection,
    PrunableBase,
    PrunableBaseReason,
    RetainedBase,
    RetainedBaseReason,
    ReviewBase,
    ReviewBaseReason,
    allocated_bytes,
)
from devinfra.gc.verdict import verdict_of

logger = logging.getLogger(__name__)


def describe_reason(inspection: RetainedBase | ReviewBase) -> str:
    match inspection:
        case RetainedBase(reason=RetainedBaseReason.SERVER_LIVE):
            text = "Bazel server is live"
        case RetainedBase(reason=RetainedBaseReason.WORKSPACE_EXISTS):
            text = "workspace exists"
        case ReviewBase(reason=ReviewBaseReason.NOT_A_DIRECTORY):
            return "output base is not a real directory"
        case ReviewBase(reason=ReviewBaseReason.INCOMPLETE_QUARANTINE):
            return "incomplete previous GC quarantine"
        case ReviewBase(reason=ReviewBaseReason.UNSAFE_METADATA, detail=str() as detail):
            return detail
        case ReviewBase(reason=ReviewBaseReason.CANNOT_STAT, detail=str() as detail):
            return f"cannot stat output base: {detail}"
        case ReviewBase(reason=ReviewBaseReason.WRONG_OWNER, detail=str() as detail):
            return f"output base is owned by {detail}"
        case ReviewBase(reason=ReviewBaseReason.NESTED_MOUNT, detail=str() as detail):
            return f"contains mount point {detail}"
        case ReviewBase(reason=ReviewBaseReason.CANNOT_INSPECT_WORKSPACE, detail=str() as detail):
            return f"cannot inspect workspace: {detail}"
        case ReviewBase(reason=ReviewBaseReason.WORKSPACE_UNRESOLVABLE, detail=str() as detail):
            return f"workspace path exists but cannot be resolved: {detail}"
        case ReviewBase(reason=ReviewBaseReason.WORKSPACE_RESOLVES_ELSEWHERE, detail=str() as detail):
            return f"workspace resolves to {detail}"
        case _:
            raise ValueError(f"{inspection=} lacks the detail its reason cites")
    if inspection.workspace_is_prunable_worktree:
        text += " — workspace is a prunable worktree (prune it first)"
    return text


def inspection_reason(inspection: Inspection) -> str:
    if isinstance(inspection, PrunableBase):
        return _prunable_reason(inspection)
    return describe_reason(inspection)


def _prunable_reason(inspection: PrunableBase) -> str:
    if inspection.reason is PrunableBaseReason.WORKSPACE_ABSENT:
        return "workspace is absent"
    return "workspace is under /tmp"


def _detail(inspection: Inspection) -> str:
    if isinstance(inspection, PrunableBase):
        return f"{inspection.workspace} ({_prunable_reason(inspection)})"
    if isinstance(inspection, RetainedBase):
        prefix = f"{inspection.workspace}: " if inspection.workspace is not None else ""
        return prefix + describe_reason(inspection)
    return describe_reason(inspection)


def _label(path: Path) -> str:
    """How a row names its base: the MD5 name says it all under the root; a session-env base
    is `bazel-output-base` like every other, so only its path tells them apart."""
    if HASHED_BASE_RE.fullmatch(path.name):
        return path.name
    return os.fspath(path).replace(os.fspath(Path.home()), "~")


def _last_activity(inspection: Inspection) -> str:
    if inspection.last_activity_ns is None:
        return "?"
    return (
        datetime.fromtimestamp(inspection.last_activity_ns / 1_000_000_000, tz=UTC)
        .astimezone()
        .isoformat(timespec="seconds")
    )


def render_report(inspections: Sequence[Inspection], *, include_kept: bool, include_sizes: bool) -> str:
    visible = (
        list(inspections) if include_kept else [item for item in inspections if not isinstance(item, RetainedBase)]
    )
    sizes: dict[Path, int | None] = {}
    if include_sizes:
        for index, item in enumerate(visible, start=1):
            logger.info("Measuring output-base size %d/%d %s", index, len(visible), item.path)
            sizes[item.path] = allocated_bytes(item.path)
    headers = ["STATUS", "LAST ACTIVITY", "BASE", "DETAIL"]
    if include_sizes:
        headers.insert(1, "SIZE")
    rows: list[list[str]] = []
    for item in visible:
        row = [verdict_of(item), _last_activity(item), _label(item.path), _detail(item)]
        if include_sizes:
            size = sizes[item.path]
            row.insert(1, humanize.naturalsize(size, binary=True) if size is not None else "?")
        rows.append(row)

    counts = {
        "prunable": sum(isinstance(item, PrunableBase) for item in inspections),
        "kept": sum(isinstance(item, RetainedBase) for item in inspections),
        "review": sum(isinstance(item, ReviewBase) for item in inspections),
    }
    parts = [tabulate(rows, headers=headers, tablefmt="plain", disable_numparse=True)] if rows else []
    parts.append(
        f"Summary: {len(inspections)} bases; {counts['prunable']} prunable, {counts['kept']} kept, "
        f"{counts['review']} review"
    )
    if include_sizes:
        candidate_sizes = [sizes[item.path] for item in inspections if isinstance(item, PrunableBase)]
        available_sizes = [size for size in candidate_sizes if size is not None]
        if len(available_sizes) == len(candidate_sizes):
            parts[-1] += f"; {humanize.naturalsize(sum(available_sizes), binary=True)} prunable"
        else:
            parts[-1] += "; prunable size unavailable"
    return "\n".join(parts)
