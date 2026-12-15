"""Dated opening and transaction coverage evidence shared across Spend reports."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import date

from pydantic import BaseModel, ConfigDict, Field, model_validator


class AccountOpening(BaseModel):
    """Dated evidence of account existence, independently of imported history."""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    earliest: date
    latest: date
    source: str = Field(min_length=1, pattern=r"\S")
    as_of: date

    @model_validator(mode="after")
    def _ordered_bounds(self) -> AccountOpening:
        if self.earliest > self.latest:
            raise ValueError("account opening bounds must be ordered")
        return self


class DocumentedHistory(BaseModel):
    """Explicit assertion of complete history from a date, with provenance."""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    complete_from: date
    source: str = Field(min_length=1, pattern=r"\S")
    as_of: date

    @model_validator(mode="after")
    def _dated_coverage(self) -> DocumentedHistory:
        if self.complete_from > self.as_of:
            raise ValueError("history coverage cannot start after its evidence date")
        return self


class AccountHistory(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    opening: AccountOpening | None = None
    coverage: DocumentedHistory | None = None

    @model_validator(mode="after")
    def _has_evidence(self) -> AccountHistory:
        if self.opening is None and self.coverage is None:
            raise ValueError("account history requires opening or coverage evidence")
        return self


@dataclass(frozen=True)
class CoverageGap:
    start: date
    before: date | None = None

    def contains(self, day: date) -> bool:
        return day >= self.start and (self.before is None or day < self.before)

    def intersects(self, start: date, through: date) -> bool:
        return start <= through and self.start <= through and (self.before is None or self.before > start)


@dataclass(frozen=True)
class AccountCoverage:
    first_recorded: date | None
    evidence: AccountHistory | None
    gaps: tuple[CoverageGap, ...] = ()

    def covers(self, day: date) -> bool:
        evidence = self.evidence
        if evidence is not None and evidence.opening is not None and day < evidence.opening.earliest:
            return True
        if any(gap.contains(day) for gap in self.gaps):
            return False
        if evidence is not None and evidence.coverage is not None:
            return day >= evidence.coverage.complete_from
        return self.first_recorded is not None and day >= self.first_recorded
