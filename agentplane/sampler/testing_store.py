"""Inspect the sampler database and control retry deadlines in blackbox tests."""

import gzip
import json
from compression import zstd
from dataclasses import dataclass
from itertools import batched
from typing import Any

from sqlalchemy import bindparam, text
from sqlalchemy.ext.asyncio import AsyncEngine

from agentplane.proto import event_log_pb2
from agentplane.sampler.api import sampler_pb2
from agentplane.sampler.internal.executorintent import executor_intent_pb2
from agentplane.sampler.internal.intentrecord import intent_record_pb2


@dataclass(frozen=True)
class SessionSnapshot:
    cursor: int
    blocked: bool
    active_turn_id: str | None


@dataclass(frozen=True)
class CommandSnapshot:
    outcome: sampler_pb2.CommandOutcome
    failure_reason: str | None


@dataclass(frozen=True)
class IntentSnapshot:
    id: str
    request: dict[str, Any]
    result: intent_record_pb2.ProviderResult | None
    body: dict[str, Any] | None = None


@dataclass(frozen=True)
class ExecutorIntentSnapshot:
    id: str
    request: executor_intent_pb2.Request
    result: executor_intent_pb2.Result | None


@dataclass(frozen=True)
class ToolIntentSnapshot:
    id: str
    request: intent_record_pb2.ToolRequest
    result: intent_record_pb2.ToolResult | None


@dataclass(frozen=True)
class CellIntentSnapshot:
    id: str
    request: intent_record_pb2.CellRequest
    result: intent_record_pb2.CellResult | None


@dataclass(frozen=True)
class ProviderCalls:
    """An intent's `provider_http` journal records: the response head of each provider call, and each continuation
    of an earlier provider response that a call sent."""

    intent_id: str
    heads: list[dict[str, Any]]
    continuations: list[dict[str, Any]]


@dataclass(frozen=True)
class ProcessSnapshot:
    id: str
    conversation_id: str
    status: str
    buffered_output: bytes
    conversation_owner: str | None


def _loads(value: str | bytes | bytearray | memoryview | None) -> Any:
    if value is None:
        return None
    if isinstance(value, memoryview):
        value = value.tobytes()
    return json.loads(value)


def _json(value: str | bytes | bytearray | memoryview | None) -> dict[str, Any] | None:
    decoded = _loads(value)
    if decoded is None:
        return None
    assert isinstance(decoded, dict)
    return decoded


def _content_references(kind: str, payload: dict[str, Any]) -> list[str]:
    """References in sampler's sourced context, typed Responses and Anthropic storage records only."""
    refs: list[str] = []

    def add(value: Any) -> None:
        if value is None:
            return
        assert isinstance(value, str), f"invalid {kind} content reference: {value!r}"
        assert value, f"empty {kind} content reference"
        refs.append(value)

    if kind == "sampler_context_record":
        add(payload["native_id"])
    elif kind == "openai_request":
        add(payload.get("instructions_ref"))
        for value in payload.get("tool_refs", []):
            add(value)
    elif kind == "anthropic_message":
        mode = payload.get("content_mode")
        if mode == "array":
            for value in payload.get("blocks", []):
                add(value)
    elif kind == "anthropic_request":
        add(payload["system_id"])
        for value in payload["tools"]:
            add(value)
    return refs


class Store:
    """Read-only queries for sampler assertions."""

    def __init__(self, engine: AsyncEngine):
        self.engine = engine
        self._content_cache: dict[str, tuple[str, Any]] = {}
        self._context_cache: dict[str, list[str]] = {}

    async def _context_record_ids(self, heads: list[str]) -> dict[str, list[str]]:
        unique = list(dict.fromkeys(head for head in heads if head))
        missing = [head for head in unique if head not in self._context_cache]
        if missing:
            query = text(
                "WITH RECURSIVE prefix(head_id, id, api, parent_id, content_id, item_count) AS ("
                " SELECT roots.head_id, c.id, c.api, c.parent_id, c.content_id, c.item_count"
                " FROM unnest(CAST(:heads AS text[])) AS roots(head_id)"
                " JOIN sampler_context c ON c.id=roots.head_id"
                " UNION ALL"
                " SELECT prefix.head_id, p.id, p.api, p.parent_id, p.content_id, p.item_count"
                " FROM prefix JOIN sampler_context p"
                " ON p.id=prefix.parent_id AND p.item_count=prefix.item_count-1 AND p.api=prefix.api"
                ") SELECT head_id, id, api, parent_id, content_id, item_count"
                " FROM prefix ORDER BY head_id, item_count"
            )
            async with self.engine.connect() as connection:
                rows = (await connection.execute(query, {"heads": missing})).all()
            by_head: dict[str, list[tuple[str, str, str | None, str, int]]] = {head: [] for head in missing}
            for row in rows:
                by_head[row.head_id].append((row.id, row.api, row.parent_id, row.content_id, row.item_count))
            for head, chain in by_head.items():
                assert chain, f"missing sampler context {head}"
                ids: list[str] = []
                previous_id: str | None = None
                previous_count = 0
                api = chain[0][1]
                for context_id, row_api, parent_id, content_id, count in chain:
                    assert row_api == api
                    assert parent_id == previous_id
                    assert count == previous_count + 1
                    ids.append(content_id)
                    previous_id, previous_count = context_id, count
                assert previous_id == head, f"incomplete sampler context {head}"
                self._context_cache[head] = ids
        return {head: list(self._context_cache[head]) for head in unique}

    async def _prefetch_content(self, root_ids: list[str]) -> None:
        level = list(dict.fromkeys(content_id for content_id in root_ids if content_id))
        while level:
            missing = [content_id for content_id in level if content_id not in self._content_cache]
            for batch in batched(missing, 500, strict=False):
                query = text("SELECT id, kind, payload FROM sampler_content WHERE id IN :ids").bindparams(
                    bindparam("ids", expanding=True)
                )
                async with self.engine.connect() as connection:
                    rows = (await connection.execute(query, {"ids": batch})).all()
                for row in rows:
                    payload = _loads(row.payload)
                    assert payload is not None
                    self._content_cache[row.id] = (row.kind, payload)
            absent = [content_id for content_id in missing if content_id not in self._content_cache]
            assert not absent, f"missing sampler content rows: {absent[:3]}"
            next_level: list[str] = []
            for content_id in level:
                kind, payload = self._content_cache[content_id]
                if kind in {"sampler_context_record", "openai_request", "anthropic_message", "anthropic_request"}:
                    assert isinstance(payload, dict), f"sampler content {content_id} is not an object"
                    next_level.extend(_content_references(kind, payload))
            level = list(dict.fromkeys(next_level))

    def _content(self, content_id: str, expected_kind: str | None = None) -> Any:
        kind, payload = self._content_cache[content_id]
        if expected_kind is not None:
            assert kind == expected_kind, f"sampler content {content_id} has kind {kind}, expected {expected_kind}"
        return payload

    def _restore_anthropic_record(self, content_id: str) -> dict[str, Any]:
        message = self._content(content_id, "anthropic_message")
        result = dict(message.get("fields", {}))
        mode = message["content_mode"]
        if mode == "array":
            result["content"] = [dict(self._content(ref)) for ref in message.get("blocks", [])]
        return result

    def _restore_record(self, api: str, content_id: str) -> dict[str, Any]:
        kind, payload = self._content_cache[content_id]
        if kind == "sampler_context_record":
            content_id = payload["native_id"]
        if api == "responses":
            return dict(self._content(content_id, "openai_item"))
        if api == "chat_completions":
            return dict(self._content(content_id, "chat_completions_message"))
        assert api == "anthropic_messages", f"unsupported sampler API {api}"
        return self._restore_anthropic_record(content_id)

    def _restore_request(self, request: dict[str, Any], record_ids: list[str]) -> dict[str, Any] | None:
        profile_id = request.get("profile_id")
        api = request.get("api")
        if not profile_id or not api:
            return None
        if api == "chat_completions":
            profile = self._content(profile_id, "chat_completions_request")
            return {**profile, "messages": [self._restore_record(api, key) for key in record_ids]}
        profile_kind = "openai_request" if api == "responses" else "anthropic_request"
        profile = self._content(profile_id, profile_kind)
        records = [self._restore_record(api, record_id) for record_id in record_ids]
        if api == "responses":
            body: dict[str, Any] = {}
            for field in (
                "model",
                "stream",
                "store",
                "include",
                "prompt_cache_key",
                "client_metadata",
                "reasoning",
                "parallel_tool_calls",
            ):
                if field in profile:
                    body[field] = profile[field]
            body["instructions"] = self._content(profile["instructions_ref"], "text")
            if profile.get("tool_refs"):
                body["tools"] = [self._content(ref, "openai_tool") for ref in profile["tool_refs"]]
            body["input"] = records
            return body

        body = dict(profile.get("fields", {}))
        body["system"] = self._content(profile["system_id"], "text")
        body["tools"] = [self._content(ref, "anthropic_tool") for ref in profile["tools"]]
        body["messages"] = records
        return body

    async def get_session(self, session_id: str) -> SessionSnapshot:
        async with self.engine.connect() as connection:
            row = (
                await connection.execute(
                    text("SELECT cursor, blocked, active_turn FROM sampler_session WHERE id=:session_id"),
                    {"session_id": session_id},
                )
            ).one()
        return SessionSnapshot(cursor=row.cursor, blocked=row.blocked, active_turn_id=row.active_turn)

    async def get_command(self, session_id: str, command_id: str) -> CommandSnapshot:
        async with self.engine.connect() as connection:
            row = (
                await connection.execute(
                    text(
                        "SELECT outcome, failure_reason FROM sampler_command WHERE session_id=:session_id AND id=:command_id"
                    ),
                    {"session_id": session_id, "command_id": command_id},
                )
            ).one()
        return CommandSnapshot(outcome=row.outcome, failure_reason=row.failure_reason)

    async def transcript_items(self, session_id: str) -> list[dict[str, Any]]:
        """Append-only conversation transcript, retained across compaction."""
        async with self.engine.connect() as connection:
            row = (
                await connection.execute(
                    text(
                        "SELECT c.api, c.transcript_context_id FROM sampler_conversation c "
                        "JOIN sampler_session s ON s.conversation_id=c.id WHERE s.id=:session_id"
                    ),
                    {"session_id": session_id},
                )
            ).one()
        if row.transcript_context_id is None:
            return []
        return await self._records(row.api, row.transcript_context_id)

    async def active_context(self, session_id: str) -> list[dict[str, Any]]:
        """The active native model context, exposed as its record list for assertions."""
        async with self.engine.connect() as connection:
            row = (
                await connection.execute(
                    text(
                        "SELECT c.api, c.active_context_id, c.transcript_context_id FROM sampler_conversation c "
                        "JOIN sampler_session s ON s.conversation_id=c.id WHERE s.id=:session_id"
                    ),
                    {"session_id": session_id},
                )
            ).one()
        context_id = row.active_context_id or row.transcript_context_id
        if context_id is None:
            return []
        return await self._records(row.api, context_id)

    async def _records(self, api: str, context_id: str) -> list[dict[str, Any]]:
        ids = (await self._context_record_ids([context_id]))[context_id]
        await self._prefetch_content(ids)
        return [self._restore_record(api, content_id) for content_id in ids]

    async def resident_generation(self, session_id: str) -> int | None:
        async with self.engine.connect() as connection:
            generation = await connection.scalar(
                text(
                    "SELECT c.generation FROM sampler_conversation c "
                    "JOIN sampler_session s ON s.conversation_id=c.id "
                    "WHERE s.id=:session_id AND s.active_turn IS NULL "
                    "AND c.owner IS NOT NULL AND c.lease_until>clock_timestamp()"
                ),
                {"session_id": session_id},
            )
        return None if generation is None else int(generation)

    async def has_live_cell(self, session_id: str) -> bool:
        async with self.engine.connect() as connection:
            found = await connection.scalar(
                text(
                    "SELECT EXISTS(SELECT 1 FROM sampler_cell c "
                    "JOIN sampler_session s ON s.conversation_id=c.conversation_id "
                    "WHERE s.id=:session_id AND c.status='live')"
                ),
                {"session_id": session_id},
            )
        return bool(found)

    async def unblocked_intents(self, session_id: str) -> list[IntentSnapshot]:
        """Inspect the intents in a single-Session test after confirming it can continue."""
        assert not (await self.get_session(session_id)).blocked
        return await self.intents()

    async def assert_abandoned_attempts(
        self, command_id: str, kind: str, intents: list[IntentSnapshot], *, count: int
    ) -> list[IntentSnapshot]:
        """One failed provider step accounts for every intent of this kind in the fixture."""
        async with self.engine.connect() as connection:
            rows = (
                await connection.execute(
                    text(
                        "SELECT a.intent_id::text AS id, s.kind, a.step_id, a.attempt_no, "
                        "COALESCE(a.budget_at_retry,s.budget) AS budget, a.predecessor_id::text AS previous_id, "
                        "a.retry_not_before IS NOT NULL AS scheduled "
                        "FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) "
                        "WHERE s.command_id=:command_id ORDER BY a.attempt_no"
                    ),
                    {"command_id": command_id},
                )
            ).all()
        attempts = [intent for intent in intents if intent.request.get("kind") == kind]
        assert len(rows) == len(attempts) == count
        assert {row.id for row in rows} == {intent.id for intent in attempts}
        assert all(intent.result is not None and intent.result.HasField("abandoned") for intent in attempts)
        previous_id = None
        for number, row in enumerate(rows, start=1):
            assert row.kind == kind
            assert row.step_id == rows[0].step_id
            assert row.attempt_no == number
            assert row.budget == 3
            assert row.previous_id == previous_id
            assert row.scheduled == (number < count)
            previous_id = row.id
        return attempts

    async def tool_execution_kinds(self, session_id: str, call_id: str) -> set[str]:
        async with self.engine.connect() as connection:
            kinds = await connection.scalars(
                text(
                    "SELECT e.effect_kind FROM sampler_tool_execution e "
                    "JOIN sampler_session s USING (conversation_id) "
                    "WHERE s.id=:session_id AND e.call_id=:call_id AND e.cell_id IS NOT NULL"
                ),
                {"session_id": session_id, "call_id": call_id.encode()},
            )
            return set(kinds)

    async def intents(self) -> list[IntentSnapshot]:
        """Sampling and compaction intents, whose requests are JSON or provider recipes; other kinds are in
        `executor_intents`, `tool_intents` and `cell_intents`."""
        async with self.engine.connect() as connection:
            rows = (
                await connection.execute(
                    text(
                        "SELECT i.id::text, COALESCE(i.request_json,r.request_json)::text AS request, "
                        "i.result_proto AS result FROM sampler_intent i "
                        "LEFT JOIN sampler_provider_attempt a ON a.intent_id=i.id "
                        "LEFT JOIN sampler_request_recipe r USING (step_id,recipe_id) "
                        "WHERE i.request_proto IS NULL ORDER BY i.id"
                    )
                )
            ).all()
        parsed: list[tuple[str, dict[str, Any], intent_record_pb2.ProviderResult | None]] = []
        context_heads: list[str] = []
        content_roots: list[str] = []
        for row in rows:
            request = _json(row.request)
            assert request is not None
            result = None if row.result is None else intent_record_pb2.ProviderResult.FromString(row.result)
            parsed.append((row[0], request, result))
            if request.get("context_id"):
                context_heads.append(request["context_id"])
            if request.get("profile_id"):
                content_roots.append(request["profile_id"])
                content_roots.extend(request.get("prefix_ids", []))
                content_roots.extend(request.get("suffix_ids", []))
        contexts = await self._context_record_ids(context_heads)
        for ids in contexts.values():
            content_roots.extend(ids)
        await self._prefetch_content(content_roots)
        intents = []
        for intent_id, request, result in parsed:
            record_ids = [
                *request.get("prefix_ids", []),
                *contexts.get(request.get("context_id", ""), []),
                *request.get("suffix_ids", []),
            ]
            body = self._restore_request(request, record_ids)
            intents.append(IntentSnapshot(id=intent_id, request=request, result=result, body=body))
        return intents

    async def executor_intents(self) -> list[ExecutorIntentSnapshot]:
        async with self.engine.connect() as connection:
            rows = (
                await connection.execute(
                    text(
                        "SELECT id::text, request_proto, result_proto FROM sampler_intent "
                        "WHERE effect_kind='executor' ORDER BY id"
                    )
                )
            ).all()
        return [
            ExecutorIntentSnapshot(
                id=row.id,
                request=executor_intent_pb2.Request.FromString(row.request_proto),
                result=None if row.result_proto is None else executor_intent_pb2.Result.FromString(row.result_proto),
            )
            for row in rows
        ]

    async def tool_intents(self) -> list[ToolIntentSnapshot]:
        async with self.engine.connect() as connection:
            rows = (
                await connection.execute(
                    text(
                        "SELECT id::text, request_proto, result_proto FROM sampler_intent "
                        "WHERE effect_kind='tool' ORDER BY id"
                    )
                )
            ).all()
        return [
            ToolIntentSnapshot(
                id=row.id,
                request=intent_record_pb2.ToolRequest.FromString(row.request_proto),
                result=None if row.result_proto is None else intent_record_pb2.ToolResult.FromString(row.result_proto),
            )
            for row in rows
        ]

    async def cell_intents(self) -> list[CellIntentSnapshot]:
        async with self.engine.connect() as connection:
            rows = (
                await connection.execute(
                    text(
                        "SELECT id::text, request_proto, result_proto FROM sampler_intent "
                        "WHERE effect_kind='cell' ORDER BY id"
                    )
                )
            ).all()
        return [
            CellIntentSnapshot(
                id=row.id,
                request=intent_record_pb2.CellRequest.FromString(row.request_proto),
                result=None if row.result_proto is None else intent_record_pb2.CellResult.FromString(row.result_proto),
            )
            for row in rows
        ]

    async def process(self, session_id: int) -> ProcessSnapshot | None:
        """The process the model knows by unified exec `session_id` (unique in this fixture)."""
        async with self.engine.connect() as connection:
            row = (
                await connection.execute(
                    text(
                        "SELECT p.id, p.conversation_id::text, p.status, p.buffered_output, c.owner::text "
                        "FROM sampler_process p JOIN sampler_conversation c ON c.id=p.conversation_id "
                        "WHERE p.model_session_id=:session_id"
                    ),
                    {"session_id": session_id},
                )
            ).one_or_none()
        if row is None:
            return None
        return ProcessSnapshot(
            id=row.id,
            conversation_id=row.conversation_id,
            status=row.status,
            buffered_output=row.buffered_output,
            conversation_owner=row.owner,
        )

    async def queued_notifications(self, session_id: str) -> list[str]:
        async with self.engine.connect() as connection:
            texts = (
                await connection.scalars(
                    text(
                        "SELECT n.text FROM sampler_notification n "
                        "JOIN sampler_session s ON s.conversation_id=n.conversation_id "
                        "WHERE s.id=:session_id ORDER BY n.sequence"
                    ),
                    {"session_id": session_id},
                )
            ).all()
        return list(texts)

    async def events(self, session_id: str, after: int, *, limit: int = 256) -> list[event_log_pb2.EventEntry]:
        async with self.engine.connect() as connection:
            await connection.execute(text("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"))
            bounds = (
                await connection.execute(
                    text(
                        "SELECT COALESCE(p.reclaimed_through, 0), s.cursor FROM sampler_session s "
                        "LEFT JOIN sampler_journal_protection p ON p.session_id=s.id WHERE s.id=:session_id"
                    ),
                    {"session_id": session_id},
                )
            ).one_or_none()
            if bounds is None:
                return []
            floor, tail = bounds
            if after < floor:
                raise ValueError(f"Requested after {after}, journal reclaimed through {floor}")
            entries = (
                await connection.execute(
                    text(
                        "SELECT sequence, sequence, entry, FALSE FROM sampler_event "
                        "WHERE session_id=:session_id AND sequence BETWEEN :first AND :last "
                        "UNION ALL "
                        "SELECT first_sequence, last_sequence, payload, TRUE FROM sampler_event_block "
                        "WHERE session_id=:session_id AND first_sequence BETWEEN :oldest_block AND :last "
                        "AND last_sequence >= :first ORDER BY 1"
                    ),
                    {
                        "session_id": session_id,
                        "first": after + 1,
                        "last": after + limit,
                        "oldest_block": max(1, after + 2 - 256),
                    },
                )
            ).all()
        decoded = []
        for first, last, entry, is_block in entries:
            raw = bytes(entry)
            if not is_block:
                if raw.startswith(b"\x1f\x8b"):
                    raw = gzip.decompress(raw)
                decoded.append(event_log_pb2.EventEntry.FromString(raw))
                continue
            assert raw.startswith(b"APB\x01")
            decoded_size = int.from_bytes(raw[4:8], "big")
            assert 4 <= decoded_size <= 8 << 20
            raw = zstd.decompress(raw[8:])
            assert len(raw) == decoded_size
            offset = 0
            for cursor in range(first, last + 1):
                size = int.from_bytes(raw[offset : offset + 4], "big")
                offset += 4
                assert size > 0
                assert offset + size <= len(raw)
                if after < cursor <= after + limit:
                    decoded.append(event_log_pb2.EventEntry.FromString(raw[offset : offset + size]))
                offset += size
            assert offset == len(raw)
        assert [entry.cursor for entry in decoded] == list(range(after + 1, min(after + limit, tail) + 1))
        return decoded

    async def boundary_payloads(self, session_id: str, boundary: str) -> dict[str, list[Any]]:
        """Each operation's JSON `boundary` journal records, keyed by the operation's ID, operations in the order of
        their first record."""
        fragments: dict[str, bytearray] = {}
        payloads: dict[str, list[Any]] = {}
        after = 0
        while entries := await self.events(session_id, after, limit=1000):
            after = entries[-1].cursor
            for entry in entries:
                record = entry.event.boundary_record
                if not entry.event.HasField("boundary_record") or record.boundary != boundary:
                    continue
                fragments.setdefault(record.record_id, bytearray()).extend(record.payload)
                if record.fragment_index + 1 < record.fragment_count:
                    continue
                payloads.setdefault(record.correlation_id, []).append(json.loads(fragments.pop(record.record_id)))
        assert not fragments, f"incomplete {boundary} records {list(fragments)=}"
        return payloads

    async def provider_calls(self, session_id: str) -> list[ProviderCalls]:
        """Each intent's `provider_http` journal records, intents in the order of their first record."""
        calls = []
        for intent_id, payloads in (await self.boundary_payloads(session_id, "provider_http")).items():
            call = ProviderCalls(intent_id=intent_id, heads=[], continuations=[])
            for payload in payloads:
                if "previous_response_id" in payload:
                    call.continuations.append(payload)
                elif "http_status" in payload:
                    call.heads.append(payload)
                else:
                    raise AssertionError(f"unknown provider_http record {payload=}")
            calls.append(call)
        return calls


async def expire_retry_window(store: Store, command_id: str) -> None:
    async with store.engine.begin() as connection:
        await connection.execute(
            text(
                "UPDATE sampler_provider_attempt a SET capacity_retry_until=clock_timestamp()-interval '1 second' "
                "FROM sampler_model_step s WHERE a.step_id=s.step_id AND s.command_id=:command_id AND a.attempt_no=1"
            ),
            {"command_id": command_id},
        )


async def end_lease(store: Store, session_id: str) -> None:
    """End the Session's ownership lease now instead of waiting for a dead owner's to run out.

    `postgres/lease` tests cover a lease running out on its own.
    """
    async with store.engine.begin() as connection:
        await connection.execute(
            text(
                "UPDATE sampler_conversation c SET lease_until=clock_timestamp() "
                "FROM sampler_session s WHERE s.id=:session_id AND c.id=s.conversation_id"
            ),
            {"session_id": session_id},
        )


# The protobuf-generated stubs import google.protobuf directly.
# gazelle:include_dep @pypi//protobuf
