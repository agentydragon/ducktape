from datetime import date
from decimal import Decimal

import pytest
import pytest_bazel
from pydantic import ValidationError

from finance.budget.budget_fixtures import budget_config
from finance.budget.schema import AmountCondition, BudgetConfig, DateCondition, MatchOverride, NameSubstringCondition


def test_date_condition_validation() -> None:
    # Valid shapes: exact `on`, or any inclusive single-/two-sided range.
    DateCondition(on=date(2026, 3, 22))
    DateCondition(min=date(2026, 1, 1))
    DateCondition(max=date(2026, 12, 31))
    DateCondition(min=date(2026, 1, 1), max=date(2026, 1, 31))
    # `on` is mutually exclusive with min/max.
    with pytest.raises(ValidationError):
        DateCondition(on=date(2026, 3, 22), min=date(2026, 3, 1))
    # At least one bound required.
    with pytest.raises(ValidationError):
        DateCondition()
    # min must not exceed max.
    with pytest.raises(ValidationError):
        DateCondition(min=date(2026, 2, 1), max=date(2026, 1, 1))


@pytest.mark.parametrize("amount", [Decimal("NaN"), Decimal("Infinity"), Decimal("-Infinity")])
def test_amount_condition_rejects_nonfinite_bounds(amount: Decimal) -> None:
    with pytest.raises(ValidationError):
        AmountCondition(min=amount)


def test_empty_primary_category_fails_when_loading_flat_rule() -> None:
    data = budget_config().model_dump()
    data["rules"] = [{"kind": "pfc", "primary": "", "bucket_id": "groceries"}]
    with pytest.raises(ValidationError, match="primary"):
        BudgetConfig.model_validate(data)


def test_budget_config_rejects_nonfinite_lumpy_threshold() -> None:
    data = budget_config().model_dump()
    data["lumpy_threshold_usd"] = Decimal("Infinity")

    with pytest.raises(ValidationError):
        BudgetConfig.model_validate(data)


def test_match_override_unknown_bucket_rejected() -> None:
    base = budget_config()
    with pytest.raises(ValidationError):
        BudgetConfig(
            source=base.source,
            buckets=base.buckets,
            default_outflow_bucket_id="other",
            default_inflow_bucket_id="other_in",
            match_overrides=(
                MatchOverride(condition=NameSubstringCondition(pattern="x"), bucket_id="nonesuch", note="bad ref"),
            ),
        )


if __name__ == "__main__":
    pytest_bazel.main()
