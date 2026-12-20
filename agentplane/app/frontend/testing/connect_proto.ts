import { encodeEnvelope } from "@connectrpc/connect/protocol";

/** An uncompressed data envelope for a live Connect stream. */
export function connectProtoFrame(message: Uint8Array): Uint8Array {
  return encodeEnvelope(0, message);
}

/** A unary Connect protobuf response. */
export function connectProtoResponse(message: Uint8Array): Response {
  return new Response(new Uint8Array(message), { headers: { "content-type": "application/proto" } });
}
