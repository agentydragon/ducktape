"""Sandbox Controller fixtures backed by the Environments record store."""

from __future__ import annotations

import asyncio
import json
import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass
from typing import Any

import asyncpg
from python.runfiles import Runfiles

from agentplane import sandbox_resource
from agentplane.testing.postgres_url import go_postgres_url
from util.db_url import render_postgresql_url

# recordstore.Channel in agentplane/controlplane/environments/internal/recordstore/store.go.
_CHANNEL = "sandbox_record_changes"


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
        return await self._write(namespace, name, "create", spec, identity_uid=identity_uid)

    async def get(self, namespace: str, name: str) -> dict[str, Any] | None:
        return await self._record(namespace, name, "get")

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
        return await self._write(namespace, name, "delete")

    async def _write(
        self,
        namespace: str,
        name: str,
        operation: str,
        patch: dict[str, Any] | None = None,
        *,
        identity_uid: str | None = None,
    ) -> dict[str, Any]:
        record = await self._record(namespace, name, operation, patch, identity_uid)
        if record is None:
            raise LookupError(f"no Sandbox {namespace}/{name} is recorded")
        return record

    async def _record(
        self,
        namespace: str,
        name: str,
        operation: str,
        patch: dict[str, Any] | None = None,
        identity_uid: str | None = None,
    ) -> dict[str, Any] | None:
        runfiles = Runfiles.Create()
        assert runfiles is not None
        binary = runfiles.Rlocation(
            "ducktape/agentplane/controlplane/environments/testing/record_fixture/record_fixture_/record_fixture"
        )
        assert binary is not None
        process = await asyncio.create_subprocess_exec(
            binary,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            env={
                **os.environ,
                "ENVIRONMENTS_TEST_DATABASE_URL": go_postgres_url(self.database_url)
                + "&search_path=environment_records",
            },
        )
        request = {
            "operation": operation,
            "namespace": namespace,
            "name": name,
            "patch": patch,
            "identityUID": identity_uid,
        }
        output, _ = await process.communicate(json.dumps(request).encode())
        if process.returncode:
            raise RuntimeError(f"Sandbox {operation} failed for {namespace}/{name}")
        record: dict[str, Any] | None = json.loads(output)
        if record is not None:
            record.update(apiVersion=sandbox_resource.SANDBOX_API_VERSION, kind=sandbox_resource.SANDBOX_KIND)
        return record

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
