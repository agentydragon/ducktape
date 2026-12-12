"""Payment requests shared by the allocation and spending experiments."""

from finance.augur.sim.actions import Action, Consume, PayClaim
from finance.augur.sim.books import AccountRef
from finance.augur.sim.ids import CHECKING, AgentId
from finance.augur.sim.observations import Claim, Observation

ANNUAL_CONSUMPTION = "annual_consumption"


def claim_payments(claims: tuple[Claim, ...]) -> list[Action]:
    """Experiment traces use zero-based request IDs and a separate cause for each payment."""
    return [
        PayClaim(
            request_id=index,
            cause_id=f"pay-{claim.cause_id}",
            claim=claim,
            from_account=claim.from_account,
            amount=claim.amount_due,
        )
        for index, claim in enumerate(claims)
    ]


def annual_consumption_cause(month: int) -> str:
    return f"{ANNUAL_CONSUMPTION}_m{month}"


def annual_payments(observation: Observation, amount: int) -> list[Action]:
    """Pay claims before discretionary consumption so a rejected request preserves earlier payments."""
    actions = claim_payments(observation.claims)
    if amount:
        actions.append(
            Consume(
                request_id=len(actions),
                cause_id=annual_consumption_cause(observation.month),
                component_id=ANNUAL_CONSUMPTION,
                from_account=AccountRef(agent_id=observation.agent_id, account_id=CHECKING),
                to_account=AccountRef(agent_id=AgentId("world"), account_id=CHECKING),
                amount=amount,
            )
        )
    return actions
