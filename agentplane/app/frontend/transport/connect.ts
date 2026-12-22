import type { DescService } from "@bufbuild/protobuf";
import { createClient, type CallOptions, type Client } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { fetchWithLogin, type Fetcher } from "./client";
import { followFrames, type FrameHandlers } from "./stream_reader";

export function binaryClient<S extends DescService>(
  service: S,
  baseUrl: string,
  fetcher: Fetcher = fetchWithLogin
): Client<S> {
  return createClient(service, createConnectTransport({ baseUrl, useBinaryFormat: true, fetch: fetcher }));
}

/** Rebuild the request from the last applied checkpoint on every connection. */
export function followConnect<T>(
  open: (options: CallOptions) => AsyncIterable<T>,
  { onOpen, ...handlers }: FrameHandlers<T> & { onOpen?: () => void }
): () => void {
  return followFrames<T>(async (signal, deliver) => {
    for await (const frame of open({ signal, onHeader: onOpen })) await deliver(frame);
  }, handlers);
}
