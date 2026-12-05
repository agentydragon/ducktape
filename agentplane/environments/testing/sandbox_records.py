"""Sandbox records in an Environments database, written as its record store writes them.

Tests stand in for the Sandbox Controller through them: Environments keeps each Sandbox as one row, and a writer
notifies the change on the store's channel in the same transaction.
"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass
from typing import Any
from uuid import uuid4

import asyncpg

from agentplane import sandbox_resource
from util.db_url import render_postgresql_url

# recordstore.Channel in agentplane/environments/internal/recordstore/store.go.
_CHANNEL = "sandbox_record_changes"


@dataclass(frozen=True)
class SandboxRecords:
    """The Sandbox rows of the Environments database at `database_url`, which an Environments process migrated."""

    database_url: str

    async def create(self, namespace: str, name: str, spec: dict[str, Any]) -> dict[str, Any]:
        """Record a new Sandbox under a new UID with generation 1, as EnvironmentService creates one; return it."""
        async with self._transaction() as connection:
            # RFC 3339 in seconds, as the record store's own creation times are.
            created_at = await connection.fetchval(
                """SELECT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')"""
            )
            sandbox: dict[str, Any] = {
                "apiVersion": sandbox_resource.SANDBOX_API_VERSION,
                "kind": sandbox_resource.SANDBOX_KIND,
                "metadata": {
                    "name": name,
                    "namespace": namespace,
                    "uid": str(uuid4()),
                    "generation": 1,
                    "creationTimestamp": created_at,
                },
                "spec": spec,
                "status": {},
            }
            version = await connection.fetchval(
                """INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
                VALUES ($1, $2, $3, $4::jsonb, nextval('sandbox_record_version')) RETURNING resource_version::text""",
                sandbox["metadata"]["uid"],
                namespace,
                name,
                json.dumps(sandbox),
            )
            await connection.execute("SELECT pg_notify($1, $2)", _CHANNEL, f"{namespace}/{name}")
        return _with_version(sandbox, version)

    async def get(self, namespace: str, name: str) -> dict[str, Any] | None:
        """The named Sandbox's record, or None when there is none."""
        connection = await asyncpg.connect(render_postgresql_url(self.database_url, "postgresql"))
        try:
            row = await connection.fetchrow(
                "SELECT object, resource_version::text FROM sandbox_record WHERE namespace = $1 AND name = $2",
                namespace,
                name,
            )
        finally:
            await connection.close()
        return None if row is None else _with_version(json.loads(row["object"]), row["resource_version"])

    async def patch_spec(self, namespace: str, name: str, patch: dict[str, Any]) -> dict[str, Any]:
        """Merge `patch` (JSON merge patch semantics) into the recorded spec, as a requester writes it; a changed spec
        takes the next generation."""
        return await self._write(namespace, name, "spec", patch)

    async def patch_status(self, namespace: str, name: str, patch: dict[str, Any]) -> dict[str, Any]:
        """Merge `patch` (JSON merge patch semantics) into the recorded status, as the Sandbox Controller writes it."""
        return await self._write(namespace, name, "status", patch)

    async def _write(self, namespace: str, name: str, part: str, patch: dict[str, Any]) -> dict[str, Any]:
        async with self._transaction() as connection:
            row = await connection.fetchrow(
                "SELECT object, resource_version::text FROM sandbox_record WHERE namespace = $1 AND name = $2 FOR UPDATE",
                namespace,
                name,
            )
            if row is None:
                raise LookupError(f"no Sandbox {namespace}/{name} is recorded")
            sandbox = json.loads(row["object"])
            changed = _merge(sandbox.get(part, {}), patch)
            if changed == sandbox.get(part, {}):
                return _with_version(sandbox, row["resource_version"])
            sandbox[part] = changed
            if part == "spec":
                sandbox["metadata"]["generation"] += 1
            version = await connection.fetchval(
                """UPDATE sandbox_record SET object = $2::jsonb,
                    resource_version = GREATEST(nextval('sandbox_record_version'), resource_version + 1)
                WHERE uid = $1 RETURNING resource_version::text""",
                sandbox["metadata"]["uid"],
                json.dumps(sandbox),
            )
            await connection.execute("SELECT pg_notify($1, $2)", _CHANNEL, f"{namespace}/{name}")
        return _with_version(sandbox, version)

    async def remove(self, namespace: str, name: str, uid: str) -> None:
        """Delete the record of Sandbox incarnation `uid`, as the Sandbox Controller does once its teardown ended."""
        async with self._transaction() as connection:
            removed = await connection.fetchval(
                "DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2 AND uid = $3 RETURNING uid",
                namespace,
                name,
                uid,
            )
            if removed is None:
                raise LookupError(f"Sandbox {namespace}/{name} is not recorded as {uid}")
            await connection.execute("SELECT pg_notify($1, $2)", _CHANNEL, f"{namespace}/{name}")

    @asynccontextmanager
    async def _transaction(self) -> AsyncIterator[asyncpg.Connection]:
        connection = await asyncpg.connect(render_postgresql_url(self.database_url, "postgresql"))
        try:
            async with connection.transaction():
                yield connection
        finally:
            await connection.close()


def _with_version(sandbox: dict[str, Any], version: str) -> dict[str, Any]:
    sandbox["metadata"]["resourceVersion"] = version
    return sandbox


def _merge(target: Any, patch: Any) -> Any:
    """RFC 7386 JSON merge patch."""
    if not isinstance(patch, dict):
        return patch
    merged = dict(target) if isinstance(target, dict) else {}
    for key, value in patch.items():
        if value is None:
            merged.pop(key, None)
        else:
            merged[key] = _merge(merged.get(key), value)
    return merged
