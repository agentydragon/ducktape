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

# recordstore.Channel in agentplane/controlplane/environments/internal/recordstore/store.go.
_CHANNEL = "sandbox_record_changes"
# The database's time in RFC 3339 seconds, as the record store's own timestamps are.
_NOW = """SELECT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')"""


@dataclass(frozen=True)
class SandboxRecords:
    """The Sandbox rows of the Environments database at `database_url`, which an Environments process migrated."""

    database_url: str

    async def initialize(self) -> None:
        connection = await asyncpg.connect(render_postgresql_url(self.database_url, "postgresql"))
        try:
            await connection.execute("CREATE SCHEMA IF NOT EXISTS environment_records")
        finally:
            await connection.close()

    async def create(
        self, namespace: str, name: str, spec: dict[str, Any], *, identity_uid: str | None = None
    ) -> dict[str, Any]:
        """Record a new Sandbox under a new UID with generation 1, as EnvironmentService creates one; return it."""
        async with self._transaction() as connection:
            created_at = await connection.fetchval(_NOW)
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
                """INSERT INTO sandbox_record
                    (uid, namespace, name, object, resource_version, acting_identity_name, acting_identity_uid)
                VALUES ($1, $2, $3, $4::json, nextval('sandbox_record_version'), $5, $6)
                RETURNING resource_version::text""",
                sandbox["metadata"]["uid"],
                namespace,
                name,
                json.dumps(sandbox),
                _identity_name(spec, identity_uid) if identity_uid is not None else None,
                identity_uid,
            )
            await _project_spec(connection, sandbox)
            await connection.execute("SELECT pg_notify($1, $2)", _CHANNEL, f"{namespace}/{name}")
        return _with_version(sandbox, version)

    async def get(self, namespace: str, name: str) -> dict[str, Any] | None:
        """The named Sandbox's record, or None when there is none."""
        connection = await asyncpg.connect(
            render_postgresql_url(self.database_url, "postgresql"),
            server_settings={"search_path": "environment_records"},
        )
        try:
            row = await connection.fetchrow(
                "SELECT object, resource_version::text FROM sandbox_record WHERE namespace = $1 AND name = $2",
                namespace,
                name,
            )
        finally:
            await connection.close()
        return None if row is None else _with_version(json.loads(row["object"]), row["resource_version"])

    async def publish_runtime(self, uid: str, incarnation: str, peer_uri: str, boot_id: str) -> None:
        """Publish the fixture controller's accepted Runtime and notify assignment watchers."""
        async with self._transaction() as connection:
            await connection.execute(
                """
                INSERT INTO runtime_assignment
                  (environment_uid, generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id)
                VALUES ($1, 1, $2, '127.0.0.1', 9090, $3, 'SERVING', $4)
                ON CONFLICT (environment_uid) DO UPDATE SET
                  generation = runtime_assignment.generation + 1, incarnation_uid = EXCLUDED.incarnation_uid,
                  expected_peer_uri = EXCLUDED.expected_peer_uri, admission = 'SERVING', accepted_boot_id = EXCLUDED.accepted_boot_id
                WHERE runtime_assignment.accepted_boot_id IS DISTINCT FROM EXCLUDED.accepted_boot_id
                   OR runtime_assignment.incarnation_uid IS DISTINCT FROM EXCLUDED.incarnation_uid
                """,
                uid,
                incarnation,
                peer_uri,
                boot_id,
            )
            await connection.execute(
                "SELECT pg_notify($1, namespace || '/' || name) FROM sandbox_record WHERE uid = $2", _CHANNEL, uid
            )

    async def patch_spec(
        self, namespace: str, name: str, patch: dict[str, Any], *, identity_uid: str | None = None
    ) -> dict[str, Any]:
        """Merge `patch` (JSON merge patch semantics) into the recorded spec, as a requester writes it; a changed spec
        takes the next generation."""
        return await self._write(namespace, name, "spec", patch, identity_uid=identity_uid)

    async def patch_status(self, namespace: str, name: str, patch: dict[str, Any]) -> dict[str, Any]:
        """Merge `patch` (JSON merge patch semantics) into the recorded status, as the Sandbox Controller writes it."""
        return await self._write(namespace, name, "status", patch)

    async def request_deletion(self, namespace: str, name: str) -> dict[str, Any]:
        """Mark the Sandbox deleted at the database's time, with the next generation, as EnvironmentService does. Its
        record stays until `remove`; a Sandbox already marked stays as it is."""
        async with self._transaction() as connection:
            row = await _locked(connection, namespace, name)
            sandbox = json.loads(row["object"])
            if "deletionTimestamp" in sandbox["metadata"]:
                return _with_version(sandbox, row["resource_version"])
            sandbox["metadata"]["deletionTimestamp"] = await connection.fetchval(_NOW)
            sandbox["metadata"]["generation"] += 1
            version = await _update(connection, sandbox)
        return _with_version(sandbox, version)

    async def _write(
        self, namespace: str, name: str, part: str, patch: dict[str, Any], *, identity_uid: str | None = None
    ) -> dict[str, Any]:
        async with self._transaction() as connection:
            row = await _locked(connection, namespace, name)
            sandbox = json.loads(row["object"])
            changed = _merge(sandbox.get(part, {}), patch)
            if changed == sandbox.get(part, {}) and identity_uid is None:
                return _with_version(sandbox, row["resource_version"])
            sandbox[part] = changed
            if part == "spec":
                sandbox["metadata"]["generation"] += 1
            version = await _update(connection, sandbox, identity_uid=identity_uid)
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
        connection = await asyncpg.connect(
            render_postgresql_url(self.database_url, "postgresql"),
            server_settings={"search_path": "environment_records"},
        )
        try:
            async with connection.transaction():
                yield connection
        finally:
            await connection.close()


async def _locked(connection: asyncpg.Connection, namespace: str, name: str) -> asyncpg.Record:
    row = await connection.fetchrow(
        "SELECT object, resource_version::text FROM sandbox_record WHERE namespace = $1 AND name = $2 FOR UPDATE",
        namespace,
        name,
    )
    if row is None:
        raise LookupError(f"no Sandbox {namespace}/{name} is recorded")
    return row


async def _update(connection: asyncpg.Connection, sandbox: dict[str, Any], *, identity_uid: str | None = None) -> str:
    """Store `sandbox` over its row under the next resource version and notify the change; return that version."""
    version: str = await connection.fetchval(
        """UPDATE sandbox_record SET object = $2::json,
            acting_identity_name = CASE WHEN $4::uuid IS NOT NULL OR acting_identity_name = $3::text THEN $3 END,
            acting_identity_uid = CASE WHEN $4 IS NOT NULL THEN $4 WHEN acting_identity_name = $3 THEN acting_identity_uid END,
            resource_version = GREATEST(nextval('sandbox_record_version'), resource_version + 1)
        WHERE uid = $1 RETURNING resource_version::text""",
        sandbox["metadata"]["uid"],
        json.dumps(sandbox),
        _identity_name(sandbox["spec"], identity_uid),
        identity_uid,
    )
    await _project_spec(connection, sandbox)
    metadata = sandbox["metadata"]
    await connection.execute("SELECT pg_notify($1, $2)", _CHANNEL, f"{metadata['namespace']}/{metadata['name']}")
    return version


async def _project_spec(connection: asyncpg.Connection, sandbox: dict[str, Any]) -> None:
    """Republish the Dispatcher admission fields after the object update invalidates the spec."""
    metadata = sandbox["metadata"]
    spec = sandbox["spec"]
    await connection.execute(
        """INSERT INTO environment_spec (
            environment_uid, created_at, delete_requested_at, spec_generation, template_name, desired_running,
            wake_on_send, allow_service_account_resume, wake_generation, scope_runtime_state, bootstrap_utf8
        ) VALUES ($1, $2::text::timestamptz, $3::text::timestamptz, $4, $5, $6, $7, $8, $9, $10, $11)""",
        metadata["uid"],
        metadata.get("creationTimestamp"),
        metadata.get("deletionTimestamp"),
        metadata["generation"],
        spec.get("template", ""),
        spec.get("running", False),
        spec.get("wakeOnSend", False),
        (spec.get("resumePolicy") or {}).get("allowOwnServiceAccount", False),
        spec.get("wakeGeneration", 0),
        spec.get("scopeRuntimeState", False),
        spec.get("bootstrap", "").encode(),
    )


def _identity_name(spec: dict[str, Any], identity_uid: str | None) -> str | None:
    name = (spec.get("identity") or {}).get("name")
    if isinstance(name, str) and name:
        return name
    if identity_uid is not None:
        raise ValueError("an Identity UID requires spec.identity.name")
    return None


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
