import { Code, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { expect, it } from "vitest";
import { EventKind, HistoryService } from "../../../history_service/api/history_service_pb";
import { rpcFetch } from "../../testing/connect_fetch";
import { historyArchive } from "./history_archive";

function fixture() {
  const archive = historyArchive();
  const client = createClient(
    HistoryService,
    createConnectTransport({
      baseUrl: "http://test/upstream/history",
      fetch: rpcFetch(archive.routes),
      useBinaryFormat: true,
    })
  );
  return { archive, client };
}

it("pages from the requested end and reports only gaps in the scanned window", async () => {
  const { archive, client } = fixture();
  archive.interleavedEvents(); // Retained cursors 8, 10, 15 and 18.
  const tail = await client.readSessionObservations({ limit: 2 });
  expect(tail.lastCursor).toBe(18n);
  expect(tail.observations.map((o) => o.cursor)).toEqual([15n, 18n]);
  expect(tail.settled).toMatchObject([{ first: 16n, last: 17n }]);
  const older = await client.readSessionObservations({ beforeCursor: 15n, limit: 2 });
  expect(older.observations.map((o) => o.cursor)).toEqual([8n, 10n]);
  expect(older.settled).toMatchObject([
    { first: 9n, last: 9n },
    { first: 11n, last: 14n },
  ]);
  const newer = await client.readSessionObservations({ afterCursor: 8n, limit: 2 });
  expect(newer.observations.map((o) => o.cursor)).toEqual([10n, 15n]);
  expect(newer.settled).toEqual(older.settled);
});

it("keeps whole intersecting gaps on short pages and handles empty bounds", async () => {
  const { client } = fixture();
  expect(await client.readSessionObservations({ beforeCursor: 3n, limit: 1 })).toMatchObject({
    lastCursor: 34n,
    observations: [],
    settled: [{ first: 1n, last: 30n }],
  });
  for (const bounds of [{ beforeCursor: 0n }, { afterCursor: 34n }]) {
    expect(await client.readSessionObservations({ ...bounds, limit: 1 })).toMatchObject({
      observations: [],
      settled: [],
    });
  }
  await expect(client.readSessionObservations({ afterCursor: 0n, beforeCursor: 34n, limit: 1 })).rejects.toMatchObject({
    code: Code.InvalidArgument,
  });
});

it("keeps payloads and native evidence in sync with the selected archive", async () => {
  const { archive, client } = fixture();
  const page = await client.readSessionObservations({ afterCursor: 0n, limit: 1 });
  expect(page.observations).toMatchObject([{ cursor: 31n, kind: EventKind.HARNESS_STDERR }]);
  const { cursor } = page.observations[0];
  const gap = await client.readSessionEvents({ select: { case: "afterCursor", value: cursor }, limit: 1 });
  expect(gap.entries.map((entry) => entry.cursor)).toEqual([34n]);
  expect(gap.removed).toMatchObject([{ first: 32n, last: 33n }]);
  const raw = await client.readSessionEvents({ select: { case: "afterCursor", value: cursor - 1n }, limit: 1 });
  expect(raw.entries).toMatchObject([{ cursor, event: { observation: { case: "harnessStderr" } } }]);
  expect((await client.readEntityEvidence({ limit: 1 })).observations).toMatchObject([
    { observationCursor: cursor, hasNative: true },
  ]);
  expect((await client.readEntityEvidence({ afterCursor: cursor, limit: 1 })).observations).toEqual([]);
  const request = { observationCursor: cursor, limit: 1 };
  const { frames } = await client.readNativeFrames(request);
  expect(frames.map((frame) => frame.entry)).toEqual(raw.entries);
  expect((await client.readNativeFrames({ ...request, afterSequence: frames[0].sourceSequence })).frames).toEqual([]);
  archive.failedTurn(false);
  expect((await client.readEntityEvidence({ limit: 1 })).observations).toEqual([]);
  expect((await client.readNativeFrames(request)).frames).toEqual([]);
});

it("counts only matching payloads toward the event limit", async () => {
  const { archive, client } = fixture();
  archive.pendingCommands();
  const page = await client.readSessionEvents({ limit: 1, kinds: [EventKind.COMMAND_FAILED] });
  expect(page.entries.map((entry) => entry.cursor)).toEqual([27n]);
  expect(page.lastCursor).toBe(28n);
});
