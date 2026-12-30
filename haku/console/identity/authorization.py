"""PostgreSQL application service for Haku Agent management."""

from __future__ import annotations

import datetime
from collections.abc import Collection
from uuid import UUID

from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from haku.console.database_schema import Agent, AgentNameReservation, CredentialBinding
from haku.console.identity.agent import AgentStatus, CredentialKind
from haku.console.identity.agent_management import (
    AccessProfileUnavailableError,
    AgentAccessProfileManagedByDeploymentError,
    AgentNotFoundError,
    OperatorAgent,
)


class PostgresAgentAuthority:
    """Own operator Agent management. Construction is side-effect free; startup owns the database migration."""

    def __init__(self, sessions: async_sessionmaker[AsyncSession], *, access_profiles: Collection[str]) -> None:
        # The engine/sessionmaker is created once in create_app and shared across every store.
        self._sessions = sessions
        self._access_profiles = tuple(dict.fromkeys(access_profiles))
        if not self._access_profiles:
            raise ValueError("at least one access profile must be configured")

    def available_access_profiles(self) -> tuple[str, ...]:
        return self._access_profiles

    async def _require_access_profile_id(self, access_profile_id: str) -> None:
        if access_profile_id not in self._access_profiles:
            raise AccessProfileUnavailableError(f"Unknown access profile: {access_profile_id}")

    async def list_agents(self, *, operator_id: UUID) -> tuple[OperatorAgent, ...]:
        async with self._sessions() as session:
            rows = (
                await session.execute(
                    select(Agent, AgentNameReservation.display_name, CredentialBinding)
                    .join(
                        AgentNameReservation, AgentNameReservation.reservation_id == Agent.current_name_reservation_id
                    )
                    .join(CredentialBinding, CredentialBinding.agent_id == Agent.agent_id)
                    .where(
                        Agent.owner_operator_id == operator_id,
                        Agent.status.in_((AgentStatus.ACTIVE, AgentStatus.DISABLED)),
                    )
                    .order_by(AgentNameReservation.display_name_key, CredentialBinding.generation.desc())
                )
            ).all()

        agents: list[OperatorAgent] = []
        seen: set[UUID] = set()
        for agent, display_name, binding in rows:
            if agent.agent_id in seen:
                continue
            seen.add(agent.agent_id)
            agents.append(
                OperatorAgent(
                    agent_id=agent.agent_id,
                    display_name=display_name,
                    status=agent.status,
                    credential_kind=binding.kind,
                    credential_status=binding.status,
                    created_at=agent.created_at,
                    activated_at=agent.activated_at,
                    last_seen_at=agent.last_seen_at,
                    access_profile_id=agent.access_profile_id,
                )
            )
        return tuple(agents)

    async def set_access_profile(self, *, operator_id: UUID, agent_id: UUID, access_profile_id: str) -> OperatorAgent:
        await self._require_access_profile_id(access_profile_id)
        await self._set_access_profile(operator_id, agent_id, access_profile_id)
        agents = await self.list_agents(operator_id=operator_id)
        for agent in agents:
            if agent.agent_id == agent_id:
                return agent
        raise AgentNotFoundError

    async def _set_access_profile(self, operator_id: UUID, agent_id: UUID, access_profile_id: str) -> None:
        async with self._sessions.begin() as session:
            agent = await session.get(Agent, agent_id, with_for_update=True)
            if (
                agent is None
                or agent.owner_operator_id != operator_id
                or agent.status not in {AgentStatus.ACTIVE, AgentStatus.DISABLED}
            ):
                raise AgentNotFoundError
            latest_binding = await session.scalar(
                select(CredentialBinding)
                .where(CredentialBinding.agent_id == agent_id)
                .order_by(CredentialBinding.generation.desc())
                .limit(1)
                .with_for_update()
            )
            if latest_binding is None:
                raise AgentNotFoundError
            if latest_binding.kind is CredentialKind.STATIC:
                raise AgentAccessProfileManagedByDeploymentError
            agent.access_profile_id = access_profile_id
            agent.updated_at = datetime.datetime.now(datetime.UTC)
