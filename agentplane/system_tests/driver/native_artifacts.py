"""Export Session evidence independently of which turns a scenario finished observing."""

import asyncio
import json

from google.protobuf.json_format import MessageToDict

from agentplane.app.testing.client import Client
from agentplane.app.testing.history_reads import SessionEventReader
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


async def capture(client: Client, *, environment_uid: str) -> None:
    destination = undeclared_outputs_dir() / "vm-artifacts" / "native" / environment_uid
    destination.mkdir(parents=True, exist_ok=True)
    async with asyncio.timeout(30):
        async for session_view in client.session_views(environment_uid=environment_uid):
            (destination / f"{session_view.id}.json").write_text(session_view.model_dump_json(indent=2) + "\n")
            watermark = (await client.session_summary(session_view.id)).committed_cursor
            if watermark == 0:
                continue
            reader = SessionEventReader(client, session_view.id, after_cursor=0)
            with (destination / f"{session_view.id}.jsonl").open("w") as output:
                while reader.cursor < watermark:
                    await reader.read_page()
                    output.seek(0)
                    output.truncate()
                    for entry in reader.entries:
                        if entry.cursor > watermark:
                            break
                        # Keep stderr and lifecycle failures alongside frames so early exits are diagnosable.
                        output.write(json.dumps(MessageToDict(entry)) + "\n")
                    output.flush()
                    if reader.cursor < watermark:
                        await reader.wait_for_next_page()
