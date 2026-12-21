/** A unary Connect protobuf response. */
export function connectProtoResponse(message: Uint8Array): Response {
  return new Response(new Uint8Array(message), { headers: { "content-type": "application/proto" } });
}
