#!/usr/bin/env python3
import argparse
import asyncio
import json
import logging
import re
import subprocess
import time
from datetime import datetime
from pathlib import Path
from typing import cast

import yaml
from python.runfiles import Runfiles
from telethon import TelegramClient
from telethon.errors import TakeoutInitDelayError
from telethon.helpers import TotalList
from telethon.tl import functions, types
from telethon.tl.custom import Message
from telethon.tl.types import Channel, Chat, User
from tqdm import tqdm
from tqdm.asyncio import tqdm as atqdm  # Aliased: same name as the sync `tqdm` used for media.
from tqdm.contrib.logging import logging_redirect_tqdm

# Concrete entity types `client.get_entity()` / `dialog.entity` may return.
type Entity = User | Chat | Channel

logger = logging.getLogger(__name__)

_MEDIA_PARALLELISM = 5
# A download running longer than this is logged, then again every interval.
_SLOW_DOWNLOAD_LOG_INTERVAL_S = 15


def _load_credentials(secret: str) -> tuple[int, str]:
    # `secret` is a runfiles path (Bazel `$(rlocationpath ...)`) or an absolute filesystem path.
    secret_path = Runfiles.CreateOrRaise().Rlocation(secret)
    if secret_path is None:
        raise FileNotFoundError(f"{secret=} not found in runfiles")
    plaintext = subprocess.run(["sops", "-d", secret_path], check=True, capture_output=True, text=True).stdout
    data = yaml.safe_load(plaintext)
    return int(data["api_id"]), data["api_hash"]


def _json_default(obj: object) -> object:
    if isinstance(obj, datetime):
        return obj.isoformat()
    if isinstance(obj, bytes):
        return obj.hex()
    return str(obj)


async def _resolve_entity(client: TelegramClient, name: str) -> Entity:
    # Try direct lookup first (handles @username, numeric IDs, t.me/... links).
    try:
        entity = await client.get_entity(name)
    except ValueError, TypeError:
        entity = None
    if isinstance(entity, (User, Chat, Channel)):
        return entity
    matches: list[Entity] = [d.entity async for d in client.iter_dialogs() if d.title == name]
    if len(matches) == 1:
        return matches[0]
    if not matches:
        raise ValueError(f"no entity matching {name!r} (tried username/ID and dialog titles)")
    raise ValueError(f"{len(matches)} dialogs match title {name!r}; use a username or ID instead")


def _entity_slug(entity: Entity) -> str:
    if isinstance(entity, (User, Channel)) and entity.username:
        return entity.username
    label = entity.first_name if isinstance(entity, User) else entity.title
    if not label:
        return str(entity.id)
    return re.sub(r"[^\w-]+", "_", label).strip("_") or str(entity.id)


def _filename_for(msg: Message) -> str:
    # `msg.id` prefix guarantees uniqueness across the export; the original
    # document name (when present) is preserved for human readability.
    f = msg.file
    if f.name:
        return f"{msg.id}_{f.name}"
    return f"{msg.id}{f.ext or ''}"


def _expected_size(msg: Message) -> int | None:
    """Byte count Telegram reports for the media `download_media` fetches, or `None` if unknown."""
    if msg.document is not None:
        return int(msg.document.size)
    if msg.photo is None:
        return None
    # `download_media` takes the largest size; a progressive size lists cumulative byte counts.
    sizes = [
        s.size if isinstance(s, types.PhotoSize) else s.sizes[-1]
        for s in msg.photo.sizes
        if isinstance(s, (types.PhotoSize, types.PhotoSizeProgressive))
    ]
    return max(sizes, default=None)


def _is_downloaded(dest: Path, expected_size: int | None) -> bool:
    # Telethon writes straight to `dest`, so an interrupted download leaves a truncated file there.
    return expected_size is not None and dest.is_file() and dest.stat().st_size == expected_size


async def _download_one(client: TelegramClient, msg: Message, dest: Path, sem: asyncio.Semaphore) -> None:
    async with sem:
        started = last_logged = time.monotonic()

        def log_slow_progress(received: int, total: int) -> None:
            nonlocal last_logged
            now = time.monotonic()
            if now - last_logged >= _SLOW_DOWNLOAD_LOG_INTERVAL_S:
                last_logged = now
                logger.info("%s: %d of %d MiB after %ds", dest.name, received >> 20, total >> 20, now - started)

        # Telethon's stub types `download_media` as taking `types.Message`; `iter_messages` yields
        # `custom.Message`, which it accepts at runtime.
        await client.download_media(cast(types.Message, msg), file=str(dest), progress_callback=log_slow_progress)
        if (elapsed := time.monotonic() - started) >= _SLOW_DOWNLOAD_LOG_INTERVAL_S:
            logger.info("%s: done after %ds", dest.name, elapsed)


def _prepare_export_dir(out_dir: Path, entity: Entity) -> Path:
    """Create the export + media dirs and write entity.json; return the media dir.

    Synchronous on purpose: run via `asyncio.to_thread` from the async exporter so the blocking
    filesystem setup doesn't stall the event loop (ASYNC240).
    """
    media_dir = out_dir / "media"
    media_dir.mkdir(parents=True, exist_ok=True)
    (out_dir / "entity.json").write_text(
        json.dumps(entity.to_dict(), default=_json_default, indent=2, ensure_ascii=False)
    )
    return media_dir


async def _export(takeout: TelegramClient, client: TelegramClient, entity: Entity, out_dir: Path) -> None:
    media_dir = await asyncio.to_thread(_prepare_export_dir, out_dir, entity)

    desc = _entity_slug(entity)
    page = await takeout.get_messages(entity, limit=0)
    if not isinstance(page, TotalList):
        raise TypeError(f"expected a message count from get_messages(limit=0), got {page=}")
    total = page.total
    sem = asyncio.Semaphore(_MEDIA_PARALLELISM)
    media_tasks: list[asyncio.Task[None]] = []
    messages: list[dict] = []

    async for msg in atqdm(takeout.iter_messages(entity, wait_time=0), total=total, desc=desc, unit="msg"):
        msg_data = msg.to_dict()
        # Link-preview media is not backed up; the preview's URL and text stay in `messages.json`.
        if msg.file is not None and msg.web_preview is None:
            fname = _filename_for(msg)
            msg_data["_media_file"] = fname
            if not _is_downloaded(media_dir / fname, _expected_size(msg)):
                media_tasks.append(asyncio.create_task(_download_one(client, msg, media_dir / fname, sem)))
        messages.append(msg_data)

    # Before the media downloads, so a stuck download cannot cost the messages.
    await asyncio.to_thread(
        (out_dir / "messages.json").write_text,
        json.dumps(messages, default=_json_default, indent=2, ensure_ascii=False),
    )

    if media_tasks:
        with tqdm(total=len(media_tasks), desc=f"{desc} media", unit="file") as bar:
            for task in asyncio.as_completed(media_tasks):
                await task
                bar.update(1)


async def _abort_dangling_takeout(client: TelegramClient) -> None:
    session = client.session
    if session is None or session.takeout_id is None:
        return
    if isinstance(session.takeout_id, int):
        await client(
            functions.InvokeWithTakeoutRequest(
                session.takeout_id, functions.account.FinishTakeoutSessionRequest(success=False)
            )
        )
    session.takeout_id = None


async def async_main(args: argparse.Namespace) -> None:
    api_id, api_hash = _load_credentials(args.secret)
    async with TelegramClient(args.session, api_id, api_hash) as client:
        try:
            await _abort_dangling_takeout(client)
            resolved = [await _resolve_entity(client, name) for name in args.entities]
            async with client.takeout(
                contacts=False, users=True, chats=True, megagroups=True, channels=True, files=True, max_file_size=2**31
            ) as takeout:
                for entity in resolved:
                    await _export(takeout, client, entity, args.output / _entity_slug(entity))
        except TakeoutInitDelayError as e:
            raise SystemExit(f"error: takeout rate limited, retry in {e.seconds}s") from e


def main() -> None:
    parser = argparse.ArgumentParser(description="Backup Telegram chats via Takeout API")
    parser.add_argument("--secret", required=True, help="Runfiles or absolute path of SOPS-encrypted telegram-api.yaml")
    parser.add_argument("--session", default="session")
    parser.add_argument("--output", type=Path, default=Path("backup"))
    parser.add_argument(
        "entities",
        nargs="+",
        help="@usernames, numeric IDs, t.me/... links, or exact dialog titles (groups/channels/users)",
    )
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    logging.getLogger("telethon").setLevel(logging.WARNING)
    with logging_redirect_tqdm():
        asyncio.run(async_main(parser.parse_args()))


if __name__ == "__main__":
    main()
