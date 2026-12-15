"""Logical Spend accounts with dated Plaid transaction sources."""

from __future__ import annotations

from collections.abc import Iterable, Mapping
from dataclasses import dataclass
from datetime import date
from typing import Annotated

from pydantic import BaseModel, ConfigDict, Field, StringConstraints, model_validator

type AccountId = Annotated[str, StringConstraints(min_length=1, pattern=r"^\S+$")]


class PriorTransactionSource(BaseModel):
    model_config = ConfigDict(extra="forbid", strict=True, frozen=True)

    plaid_account_id: AccountId
    transactions_before: date


class AccountMapping(BaseModel):
    model_config = ConfigDict(extra="forbid", strict=True, frozen=True)

    current_plaid_account_id: AccountId
    label: str | None = Field(default=None, min_length=1, max_length=80, pattern=r"\S")
    prior_transaction_sources: list[PriorTransactionSource] = Field(default_factory=list)

    @model_validator(mode="after")
    def _unique_cutoffs(self) -> AccountMapping:
        cutoffs = [source.transactions_before for source in self.prior_transaction_sources]
        if len(cutoffs) != len(set(cutoffs)) or date.min in cutoffs:
            raise ValueError("prior transaction sources require distinct, nonempty date ranges")
        return self


@dataclass(frozen=True)
class TransactionSource:
    account_id: str
    plaid_account_id: str
    start: date | None = None
    before: date | None = None


def current_plaid_id(account_id: str, mappings: Mapping[str, AccountMapping]) -> str:
    mapping = mappings.get(account_id)
    return mapping.current_plaid_account_id if mapping else account_id


def transaction_sources(account_ids: Iterable[str], mappings: Mapping[str, AccountMapping]) -> list[TransactionSource]:
    sources = []
    for account_id in account_ids:
        mapping = mappings.get(account_id)
        start = None
        if mapping:
            for prior in sorted(mapping.prior_transaction_sources, key=lambda source: source.transactions_before):
                sources.append(TransactionSource(account_id, prior.plaid_account_id, start, prior.transactions_before))
                start = prior.transactions_before
        sources.append(TransactionSource(account_id, current_plaid_id(account_id, mappings), start))
    return sources
