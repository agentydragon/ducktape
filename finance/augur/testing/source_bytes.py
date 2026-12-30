"""Counting wrapper for `finance.evidence.loading.source_bytes`."""

from collections.abc import Callable
from pathlib import Path

from finance.evidence import loading, sources


def counting_source_bytes(reads: list[sources.EvidenceSource]) -> Callable[[Path, sources.EvidenceSource], bytes]:
    """A `source_bytes` replacement that records each requested source, then delegates."""
    real_source_bytes = loading.source_bytes

    def count_source_bytes(evidence_dir: Path, source: sources.EvidenceSource) -> bytes:
        reads.append(source)
        return real_source_bytes(evidence_dir, source)

    return count_source_bytes
