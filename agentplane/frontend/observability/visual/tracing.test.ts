/// <reference types="node" />
import type {} from "./tracing.fixture";
import { BinaryReader, WireType } from "@bufbuild/protobuf/wire";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, visual } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 60000 });

// The BUILD target's page_url.
const ORIGIN = "https://agentplane.test:9443";
const SESSION_PATH = "/upstream/app/agentplane.app.AppService/CreateSession";
const SAME_ORIGIN = `${ORIGIN}${SESSION_PATH}?private=synthetic-private-value`;
const CROSS_ORIGIN = "https://unrelated.test/trace-probe";
const SPAN_NAME = `POST ${SESSION_PATH}`;

type Field = Uint8Array | bigint;
type Message = Map<number, Field[]>;

/** The varint and length-delimited fields of one protobuf message, which is all OTLP spans use here. */
function decode(bytes: Uint8Array): Message {
  const reader = new BinaryReader(bytes);
  const message: Message = new Map();
  while (reader.pos < reader.len) {
    const [number, type] = reader.tag();
    let value: Field;
    if (type === WireType.LengthDelimited) value = reader.bytes();
    else if (type === WireType.Varint) value = BigInt(reader.int64());
    else {
      reader.skip(type, number);
      continue;
    }
    message.set(number, [...(message.get(number) ?? []), value]);
  }
  return message;
}

function submessages(message: Message, field: number): Message[] {
  return (message.get(field) ?? []).flatMap((value) => (value instanceof Uint8Array ? [decode(value)] : []));
}

function bytes(message: Message, field: number): Uint8Array {
  const [value] = message.get(field) ?? [];
  return value instanceof Uint8Array ? value : new Uint8Array();
}

/** OTLP `KeyValue` list at `field`, each `AnyValue` by key. */
function attributes(message: Message, field: number): Map<string, Message> {
  return new Map(
    submessages(message, field).map((entry) => [new TextDecoder().decode(bytes(entry, 1)), submessages(entry, 2)[0]!])
  );
}

function stringValue(value: Message | undefined): string | undefined {
  return value && new TextDecoder().decode(bytes(value, 1));
}

function intValue(value: Message | undefined): bigint | undefined {
  const [number] = value?.get(3) ?? [];
  return typeof number === "bigint" ? number : value && 0n;
}

/** Each exported span named `name`, with its resource's attributes. */
function exportedSpans(requests: Buffer[], name: string) {
  const hex = (value: Uint8Array) => Buffer.from(value).toString("hex");
  return requests.flatMap((request) =>
    submessages(decode(request), 1).flatMap((resourceSpans) => {
      const resource = attributes(submessages(resourceSpans, 1)[0] ?? new Map(), 1);
      return submessages(resourceSpans, 2)
        .flatMap((scope) => submessages(scope, 2))
        .filter((span) => new TextDecoder().decode(bytes(span, 5)) === name)
        .map((span) => ({
          resource,
          traceId: hex(bytes(span, 1)),
          spanId: hex(bytes(span, 2)),
          span: attributes(span, 9),
        }));
    })
  );
}

visual("test_fetch_spans_export_redacted_and_propagate_only_to_the_app_origin", desktop, async (page) => {
  const exports: Buffer[] = [];
  const exportTypes: (string | undefined)[] = [];
  await page.route(`${ORIGIN}/telemetry/v1/traces`, (route) => {
    exports.push(route.request().postDataBuffer() ?? Buffer.alloc(0));
    exportTypes.push(route.request().headers()["content-type"]);
    return route.fulfill({ body: "", contentType: "application/x-protobuf" });
  });
  const traceparents = new Map<string, string | undefined>();
  await page.route(
    (url) => url.href === SAME_ORIGIN,
    (route) => {
      traceparents.set(SAME_ORIGIN, route.request().headers().traceparent);
      return route.fulfill({ json: {} });
    }
  );
  await page.route(CROSS_ORIGIN, (route) => {
    traceparents.set(CROSS_ORIGIN, route.request().headers().traceparent);
    return route.fulfill({ headers: { "access-control-allow-origin": ORIGIN }, json: {} });
  });
  await page.evaluate(() => window.browserTracing.ready);

  await page.evaluate(
    async ([same, cross]) => {
      await fetch(new Request(same, { method: "POST", body: "synthetic-environment-uid" }));
      await fetch(cross);
    },
    [SAME_ORIGIN, CROSS_ORIGIN] as const
  );
  expect(traceparents.has(CROSS_ORIGIN)).toBe(true);
  expect(traceparents.get(CROSS_ORIGIN)).toBeUndefined();
  const [, traceId, spanId] = traceparents.get(SAME_ORIGIN)?.split("-") ?? [];

  // A fetch span ends a moment after its response, once the browser reports the resource timing.
  await expect
    .poll(async () => {
      await page.evaluate(() => window.browserTracing.flush());
      return exportedSpans(exports, SPAN_NAME).length;
    })
    .toBeGreaterThan(0);
  expect(new Set(exportTypes)).toEqual(new Set(["application/x-protobuf"]));
  const body = Buffer.concat(exports);
  for (const secret of ["synthetic-environment-uid", "synthetic-private-value"]) {
    expect(body.includes(secret), secret).toBe(false);
  }
  for (const exported of exportedSpans(exports, SPAN_NAME)) {
    expect(stringValue(exported.resource.get("service.name"))).toBe("agentplane-web");
    expect([exported.traceId, exported.spanId]).toEqual([traceId, spanId]);
    expect(stringValue(exported.span.get("url.full"))).toBe(SESSION_PATH);
    expect(stringValue(exported.span.get("server.address"))).toBe("");
    expect(intValue(exported.span.get("server.port"))).toBe(0n);
  }
});
