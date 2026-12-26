"""Content-addressed raw record and usage-observation storage."""

from dataclasses import asdict, dataclass
from uuid import NAMESPACE_URL, UUID, uuid5

from sqlalchemy import select
from sqlalchemy.dialects.postgresql import insert as pg_insert
from sqlalchemy.orm import Session as DbSession

from ai_session_archive.database import RecordPayloadRow, UsageObservationRow
from ai_session_archive.record_json import ParsedRecordJson, RecordJsonParseError
from ai_session_archive.usage_observations import UsageObservation

PARSER_VERSION = "jsonl-v1"


@dataclass(frozen=True)
class ParsedRecord:
    raw_bytes: bytes
    byte_offset: int
    sha256: str
    json: ParsedRecordJson | RecordJsonParseError
    usage: tuple[UsageObservation, ...]


def payload_id(sha256: str) -> UUID:
    return uuid5(NAMESPACE_URL, f"ai-session-record:{PARSER_VERSION}:{sha256}")


def store_payloads(db: DbSession, records: list[ParsedRecord]) -> None:
    """Store payloads missing from `record_payloads`; `payload_id` names each stored row."""
    by_hash: dict[str, ParsedRecord] = {}
    for record in records:
        if record.sha256 in by_hash and by_hash[record.sha256].raw_bytes != record.raw_bytes:
            raise RuntimeError("record SHA-256 collision detected")
        by_hash[record.sha256] = record
    if not by_hash:
        return
    new_ids = set(
        db.scalars(
            pg_insert(RecordPayloadRow)
            .values(
                [
                    {
                        "id": payload_id(record.sha256),
                        "sha256": record.sha256,
                        "parser_version": PARSER_VERSION,
                        "raw_bytes": record.raw_bytes,
                        "parse_error": record.json.parse_error
                        if isinstance(record.json, RecordJsonParseError)
                        else None,
                        "timestamp": record.json.timestamp if isinstance(record.json, ParsedRecordJson) else None,
                        "kind": record.json.kind if isinstance(record.json, ParsedRecordJson) else None,
                    }
                    for record in sorted(by_hash.values(), key=lambda record: record.sha256)
                ]
            )
            .on_conflict_do_nothing()
            .returning(RecordPayloadRow.id)
        )
    )
    if existing := [sha256 for sha256 in by_hash if payload_id(sha256) not in new_ids]:
        for sha256, raw_bytes in db.execute(
            select(RecordPayloadRow.sha256, RecordPayloadRow.raw_bytes).where(
                RecordPayloadRow.sha256.in_(existing), RecordPayloadRow.parser_version == PARSER_VERSION
            )
        ).tuples():
            if raw_bytes != by_hash[sha256].raw_bytes:
                raise RuntimeError("record SHA-256 collision detected")
    for sha256, record in by_hash.items():
        if payload_id(sha256) in new_ids:
            for index, observation in enumerate(record.usage):
                db.add(
                    UsageObservationRow(payload_id=payload_id(sha256), observation_index=index, **asdict(observation))
                )
    db.flush()
