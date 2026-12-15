"""Query helpers for scope-based training example identification.

Examples define training/evaluation scopes (whole-snapshot or file-set).
Primary key: (snapshot_slug, example_kind, COALESCE(files_hash, '')).

Examples are a materialized view derived from file_sets and whole-snapshot entries.
See db/migrations for the view definition; the ORM mapping is in db.models.

This module also provides shared logic for loading training examples across splits
(train/valid/test), which is the single source of truth for optimizers and evaluation tooling.
"""

from __future__ import annotations

from sqlalchemy import func
from sqlalchemy.orm import Session

from props.core.models.examples import ExampleKind
from props.core.splits import Split
from props.db.models import Example, Snapshot


def count_available_examples_by_scope_all(
    session: Session, splits: list[Split]
) -> dict[tuple[Split, ExampleKind], int]:
    """Count examples grouped by (split, example kind), ordered by split then kind."""
    results = (
        session.query(Snapshot.split, Example.example_kind, func.count(Example.snapshot_slug))
        .join(Snapshot, Snapshot.slug == Example.snapshot_slug)
        .where(Snapshot.split.in_(splits))
        .group_by(Snapshot.split, Example.example_kind)
        .order_by(Snapshot.split, Example.example_kind)
        .all()
    )
    return {(split, example_kind): count for split, example_kind, count in results}


def get_examples_for_split(session: Session, split: Split) -> list[Example]:
    """Get all training examples for a split; the main entrypoint for loading them.

    Examples are ordered by (snapshot_slug, example_kind, files_hash NULLS FIRST) so optimizer
    inputs and analysis output remain reproducible across runs. They are detached from the session
    (via expunge), so they can be used as value objects outside it.

    Per-file versus full-specimen filtering happens at db sync time, and this function trusts the
    Examples table: TRAIN holds all examples (per-file and full-specimen, for tighter feedback
    loops), VALID and TEST only full-specimen examples.
    """
    examples = (
        session.query(Example)
        .join(Snapshot, Snapshot.slug == Example.snapshot_slug)
        .where(Snapshot.split == split)
        .order_by(Example.snapshot_slug, Example.example_kind, Example.files_hash.nullsfirst())
        .all()
    )

    for example in examples:
        session.expunge(example)

    return examples
