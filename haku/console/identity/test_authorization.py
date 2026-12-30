"""Real-Postgres tests for the canonical Agent authority application service."""

from __future__ import annotations

import datetime
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from uuid import UUID, uuid4

import pytest
import pytest_bazel
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from haku.console.database_schema import Agent, AgentNameReservation, CredentialBinding, StaticCredential
from haku.console.identity.agent import AgentStatus, CredentialBindingStatus, CredentialKind
from haku.console.identity.agent_management import AgentAccessProfileManagedByDeploymentError
from haku.console.identity.authorization import PostgresAgentAuthority
from haku.console.identity.operator_identity import OperatorIdentityTrust, VerifiedExternalIdentity
from haku.console.identity.operator_identity_store import PostgresOperatorIdentityStore

_BROWSER_ISSUER = "https://auth.test/browser/"


@dataclass(frozen=True)
class Harness:
    authority: PostgresAgentAuthority
    sessions: async_sessionmaker[AsyncSession]
    operator_id: UUID


HarnessFactory = Callable[..., Awaitable[Harness]]


@pytest.fixture
def harness_factory(migrated_sessions: async_sessionmaker[AsyncSession]) -> HarnessFactory:
    async def build(
        *, subject: str = "operator-user", access_profiles: tuple[str, ...] = ("no_auto_approval",)
    ) -> Harness:
        sessions = migrated_sessions
        identities = PostgresOperatorIdentityStore(
            sessions,
            OperatorIdentityTrust(
                trust_domain="auth.test/authentik-user-id/v1", trusted_issuers=frozenset({_BROWSER_ISSUER})
            ),
        )
        browser_identity = await identities.resolve_verified_identity(
            VerifiedExternalIdentity(issuer=_BROWSER_ISSUER, subject=subject)
        )
        authority = PostgresAgentAuthority(sessions, access_profiles=access_profiles)
        return Harness(authority=authority, sessions=sessions, operator_id=browser_identity.operator_id)

    return build


@pytest.fixture
async def harness(harness_factory: HarnessFactory) -> Harness:
    return await harness_factory()


async def _seed_retired_static_agent(harness: Harness, *, display_name: str, access_profile_id: str) -> UUID:
    """Persist a disabled static Agent as retained history, as the retirement migration does."""
    now = datetime.datetime.now(datetime.UTC)
    agent_id = uuid4()
    reservation_id = uuid4()
    binding_id = uuid4()
    async with harness.sessions.begin() as session:
        session.add(
            Agent(
                agent_id=agent_id,
                owner_operator_id=harness.operator_id,
                current_name_reservation_id=reservation_id,
                status=AgentStatus.DISABLED,
                created_at=now,
                updated_at=now,
                activated_at=now,
                last_seen_at=None,
                access_profile_id=access_profile_id,
            )
        )
        session.add(
            AgentNameReservation(
                reservation_id=reservation_id,
                display_name=display_name,
                display_name_key=display_name.casefold(),
                originating_interaction_id=None,
                pending_interaction_id=None,
                agent_id=agent_id,
                created_at=now,
                activated_at=now,
            )
        )
        session.add(
            CredentialBinding(
                binding_id=binding_id,
                agent_id=agent_id,
                kind=CredentialKind.STATIC,
                status=CredentialBindingStatus.REVOKED,
                generation=1,
                supersedes_binding_id=None,
                created_at=now,
                updated_at=now,
                issued_at=now,
                activated_at=now,
                ended_at=now,
                end_reason="static_agents_retired",
            )
        )
        session.add(
            StaticCredential(
                binding_id=binding_id,
                secret_reference="retired-test-fixture",
                credential_fingerprint=b"retired-test-fingerprint",
                created_at=now,
            )
        )
    return agent_id


async def test_list_agents_returns_owned_disabled_static_history(
    harness: Harness, harness_factory: HarnessFactory
) -> None:
    agent_id = await _seed_retired_static_agent(
        harness, display_name="Retired Agent", access_profile_id="no_auto_approval"
    )

    agents = await harness.authority.list_agents(operator_id=harness.operator_id)
    [agent] = agents
    assert agent.agent_id == agent_id
    assert agent.display_name == "Retired Agent"
    assert agent.status is AgentStatus.DISABLED
    assert agent.credential_kind is CredentialKind.STATIC
    assert agent.credential_status is CredentialBindingStatus.REVOKED

    other = await harness_factory(subject="other-operator")
    assert await other.authority.list_agents(operator_id=other.operator_id) == ()


async def test_retained_static_agent_access_profile_remains_immutable(harness_factory: HarnessFactory) -> None:
    harness = await harness_factory(access_profiles=("no_auto_approval", "haku_v1"))
    agent_id = await _seed_retired_static_agent(
        harness, display_name="Retained Profile Agent", access_profile_id="haku_v1"
    )

    with pytest.raises(AgentAccessProfileManagedByDeploymentError):
        await harness.authority.set_access_profile(
            operator_id=harness.operator_id, agent_id=agent_id, access_profile_id="no_auto_approval"
        )


if __name__ == "__main__":
    pytest_bazel.main()
