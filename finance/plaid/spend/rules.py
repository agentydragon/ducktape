"""Classification conditions and the ordered rules and reversal pairs built from them."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import date as date_type, datetime
from decimal import Decimal
from enum import StrEnum
from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, Json, TypeAdapter, ValidationError, model_validator

from finance.plaid.spend.counterparty import PlaidCounterparty


class AllowanceModel(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True)


class Kind(StrEnum):
    FLEXIBLE = "flexible"
    FIXED = "fixed"
    EXCLUDED = "excluded"
    REVIEW = "review"


@dataclass(frozen=True, slots=True)
class ClassificationFields:
    """The transaction facts available to classification and reversal selectors."""

    name: object = None
    merchant_name: object = None
    pfc_primary: object = None
    pfc_detailed: object = None
    amount: object = None
    date: object = None
    account_type: object = None
    merchant_category_code: object = None
    counterparties: object = None


class NamePrefix(AllowanceModel):
    type: Literal["name_prefix"] = "name_prefix"
    field: Literal["name", "merchant_name"]
    prefix: str = Field(min_length=2)

    def matches(self, fields: ClassificationFields) -> bool:
        name = fields.name if self.field == "name" else fields.merchant_name
        return isinstance(name, str) and name.casefold().startswith(self.prefix.casefold())


class NameContains(AllowanceModel):
    type: Literal["name_contains"] = "name_contains"
    field: Literal["name", "merchant_name"]
    substring: str = Field(min_length=2)

    def matches(self, fields: ClassificationFields) -> bool:
        name = fields.name if self.field == "name" else fields.merchant_name
        return isinstance(name, str) and self.substring.casefold() in name.casefold()


class CategoryExact(AllowanceModel):
    type: Literal["category_exact"] = "category_exact"
    field: Literal["pfc_primary", "pfc_detailed"]
    value: str = Field(min_length=2)

    def matches(self, fields: ClassificationFields) -> bool:
        return (fields.pfc_primary if self.field == "pfc_primary" else fields.pfc_detailed) == self.value


class AmountExact(AllowanceModel):
    type: Literal["amount_exact"] = "amount_exact"
    value: str = Field(pattern=r"^-?\d+(\.\d{1,4})?$")

    def matches(self, fields: ClassificationFields) -> bool:
        try:
            return fields.amount is not None and Decimal(str(fields.amount)) == Decimal(self.value)
        except ArithmeticError:
            return False


class AmountSign(AllowanceModel):
    type: Literal["amount_sign"] = "amount_sign"
    sign: Literal["negative", "zero", "positive"]

    def matches(self, fields: ClassificationFields) -> bool:
        try:
            number = Decimal(str(fields.amount))
        except ArithmeticError:
            return False
        return number < 0 if self.sign == "negative" else number > 0 if self.sign == "positive" else number == 0


class DateRange(AllowanceModel):
    """Inclusive Plaid transaction-date bounds for a historical or one-off match."""

    type: Literal["date_range"] = "date_range"
    start: date_type | None = Field(default=None, description="Inclusive first Plaid transaction date to match.")
    end: date_type | None = Field(default=None, description="Inclusive last Plaid transaction date to match.")

    @model_validator(mode="after")
    def _valid_bounds(self) -> DateRange:
        if self.start is None and self.end is None:
            raise ValueError("date range requires a start or end")
        if self.start is not None and self.end is not None and self.start > self.end:
            raise ValueError("date range start must not be after end")
        return self

    def matches(self, fields: ClassificationFields) -> bool:
        actual = fields.date
        if isinstance(actual, datetime):
            actual = actual.date()
        elif isinstance(actual, str):
            try:
                actual = date_type.fromisoformat(actual)
            except ValueError:
                return False
        return (
            isinstance(actual, date_type)
            and (self.start is None or actual >= self.start)
            and (self.end is None or actual <= self.end)
        )


class FieldExact(AllowanceModel):
    type: Literal["field_exact"] = "field_exact"
    field: Literal["name", "merchant_name", "account_type", "merchant_category_code"]
    value: str | bool

    def matches(self, fields: ClassificationFields) -> bool:
        match self.field:
            case "name":
                actual = fields.name
            case "merchant_name":
                actual = fields.merchant_name
            case "account_type":
                actual = fields.account_type
            case "merchant_category_code":
                actual = fields.merchant_category_code
        if isinstance(actual, str) and isinstance(self.value, str):
            return actual.casefold() == self.value.casefold()
        return actual == self.value


class CounterpartyExact(AllowanceModel):
    type: Literal["counterparty_exact"] = "counterparty_exact"
    counterparty_type: str = Field(min_length=1)
    name: str = Field(min_length=1)

    def matches(self, fields: ClassificationFields) -> bool:
        counterparties = fields.counterparties
        if isinstance(counterparties, str):
            try:
                counterparties = _COUNTERPARTIES_JSON.validate_python(counterparties)
            except ValidationError:
                return False
        return isinstance(counterparties, list) and any(
            isinstance(counterparty, PlaidCounterparty)
            and isinstance(counterparty.type, str)
            and (counterparty.type.casefold() == self.counterparty_type.casefold())
            and isinstance(counterparty.name, str)
            and (counterparty.name.casefold() == self.name.casefold())
            for counterparty in counterparties
        )


_COUNTERPARTIES_JSON = TypeAdapter(Json[list[PlaidCounterparty]])


type SimpleCondition = (
    NamePrefix | NameContains | CategoryExact | AmountExact | AmountSign | DateRange | FieldExact | CounterpartyExact
)


class AnyOf(AllowanceModel):
    type: Literal["any_of"] = "any_of"
    conditions: list[Annotated[SimpleCondition, Field(discriminator="type")]] = Field(min_length=2)

    def matches(self, fields: ClassificationFields) -> bool:
        return any(part.matches(fields) for part in self.conditions)


class AllOf(AllowanceModel):
    type: Literal["all_of"] = "all_of"
    conditions: list[Annotated[SimpleCondition | AnyOf, Field(discriminator="type")]] = Field(min_length=2)

    def matches(self, fields: ClassificationFields) -> bool:
        return all(part.matches(fields) for part in self.conditions)


type Condition = SimpleCondition | AnyOf | AllOf


_MAX_ONE_OFF_WINDOW_DAYS = 31


def _is_identity(condition: Condition) -> bool:
    """Whether a condition identifies a merchant or movement, rather than only bounding a date or sign."""
    if isinstance(condition, AllOf | AnyOf):
        return any(_is_identity(part) for part in condition.conditions)
    return not isinstance(condition, DateRange | AmountSign)


def _validate_observed_selector(condition: Condition, subject: str) -> None:
    if not isinstance(condition, AllOf):
        raise ValueError(f"{subject} must be an all_of of conditions")
    window = next((part for part in condition.conditions if isinstance(part, DateRange)), None)
    if window is None or window.start is None or window.end is None:
        raise ValueError(f"{subject} requires a bounded date_range with both start and end")
    if (window.end - window.start).days > _MAX_ONE_OFF_WINDOW_DAYS:
        raise ValueError(f"{subject} window must span at most {_MAX_ONE_OFF_WINDOW_DAYS} days")
    if not any(_is_identity(part) for part in condition.conditions):
        raise ValueError(f"{subject} requires a name, category, amount, field, or counterparty condition")


class RuleScope(StrEnum):
    """What a rule claims to be about: a recurring pattern, or one observed transaction."""

    PATTERN = "pattern"
    ONE_OFF = "one_off"


class Rule(AllowanceModel):
    """One classification decision: a condition and the kind it assigns.

    Every decision is the same object, and precedence is its position in `AllowancePolicy.rules`: the first
    condition that matches governs the transaction. A `one_off` states a fact about one observed transaction
    and is placed above the patterns it corrects; a `pattern` states a standing rule that may be wrong for a
    given purchase. Nothing else differs between them -- the same matcher, the same kinds, the same
    accounting -- and a one-off addresses a transaction by a bounded match rather than by Plaid transaction
    id, because relinking an account rewrites those ids and silently dangles any id-addressed correction.
    """

    condition: Annotated[Condition, Field(discriminator="type")]
    kind: Kind
    scope: RuleScope = Field(
        default=RuleScope.PATTERN,
        description="One_off narrows this decision to observed transactions and requires a key and a note.",
    )
    id: str | None = Field(
        default=None,
        min_length=3,
        max_length=60,
        pattern=r"^[a-z0-9][a-z0-9._/-]*$",
        description="Stable, human-written key, required for a one_off and reported with each matched transaction.",
    )
    analysis_category: str | None = Field(default=None, min_length=1)
    description: str | None = Field(
        default=None,
        min_length=1,
        max_length=240,
        description="Human-readable rationale: why this classification is right, and who confirmed it when.",
    )

    @model_validator(mode="after")
    def _scope_matches_condition(self) -> Rule:
        if self.scope == RuleScope.PATTERN:
            if self.id is not None:
                raise ValueError("only a one_off rule takes an id; a standing rule is addressed by its number")
            return self
        if self.id is None:
            raise ValueError("a one_off rule requires an id: a key to cite the correction by")
        if self.description is None:
            raise ValueError("a one_off rule requires a description: why this is the right classification")
        _validate_observed_selector(self.condition, "a one_off")
        return self


class ReversalPair(AllowanceModel):
    """An asserted full reversal, addressed by two bounded, uniquely matching selectors."""

    id: str = Field(min_length=3, max_length=60, pattern=r"^[a-z0-9][a-z0-9._/-]*$")
    description: str = Field(min_length=1, max_length=240)
    original: AllOf
    reversal: AllOf

    @model_validator(mode="after")
    def _bounded_selectors(self) -> ReversalPair:
        _validate_observed_selector(self.original, "original selector")
        _validate_observed_selector(self.reversal, "reversal selector")
        return self
