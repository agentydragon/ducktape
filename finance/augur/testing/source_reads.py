"""Evidence-read tracking for Augur tests."""

from pathlib import Path

import pytest

from finance.evidence import loading, sources


def track_source_reads(monkeypatch: pytest.MonkeyPatch) -> list[sources.EvidenceSource]:
    reads: list[sources.EvidenceSource] = []
    source_bytes = loading.source_bytes

    def track(evidence_dir: Path, source: sources.EvidenceSource) -> bytes:
        reads.append(source)
        return source_bytes(evidence_dir, source)

    monkeypatch.setattr(loading, "source_bytes", track)
    return reads
