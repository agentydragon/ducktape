from datetime import date
from decimal import Decimal

from finance.budget.schema import (
    BucketDef,
    BucketKind,
    BudgetConfig,
    BudgetSourceConfig,
    MerchantSubstringRule,
    NameSubstringRule,
    Override,
    PfcRule,
    TransferDirection,
)


def budget_config(overrides: tuple[Override, ...] = ()) -> BudgetConfig:
    return BudgetConfig(
        source=BudgetSourceConfig(plaid_account_ids=("checking",), coverage_starts=date(2026, 3, 15)),
        buckets=(
            BucketDef(id="custom", label="Custom", kind=BucketKind.EXPENSE, direction=TransferDirection.OUTFLOW),
            BucketDef(
                id="general_merchandise",
                label="General merchandise",
                kind=BucketKind.EXPENSE,
                direction=TransferDirection.OUTFLOW,
            ),
            BucketDef(id="groceries", label="Groceries", kind=BucketKind.EXPENSE, direction=TransferDirection.OUTFLOW),
            BucketDef(
                id="transfers_out", label="Transfers out", kind=BucketKind.TRANSFER, direction=TransferDirection.OUTFLOW
            ),
            BucketDef(
                id="transfers_in", label="Transfers in", kind=BucketKind.TRANSFER, direction=TransferDirection.INFLOW
            ),
            BucketDef(
                id="tax_refunds", label="Tax refunds", kind=BucketKind.TRANSFER, direction=TransferDirection.INFLOW
            ),
            BucketDef(id="income", label="Income", kind=BucketKind.INCOME, direction=TransferDirection.INFLOW),
            BucketDef(id="other", label="Other", kind=BucketKind.EXPENSE, direction=TransferDirection.OUTFLOW),
            BucketDef(id="other_in", label="Other in", kind=BucketKind.INFLOW, direction=TransferDirection.INFLOW),
        ),
        default_outflow_bucket_id="other",
        default_inflow_bucket_id="other_in",
        rules=(
            MerchantSubstringRule(pattern="Target", bucket_id="custom"),
            NameSubstringRule(pattern="Wealthfront", bucket_id="transfers_in"),
            # PFC fallbacks (previously supplied by the now-removed default-rules layer).
            PfcRule(primary="TRANSFER_OUT", bucket_id="transfers_out"),
            PfcRule(primary="FOOD_AND_DRINK", detailed="FOOD_AND_DRINK_GROCERIES", bucket_id="groceries"),
            PfcRule(primary="INCOME", detailed="INCOME_TAX_REFUND", bucket_id="tax_refunds"),
            PfcRule(primary="INCOME", bucket_id="income"),
        ),
        overrides=overrides,
        lumpy_threshold_usd=Decimal(500),
    )
