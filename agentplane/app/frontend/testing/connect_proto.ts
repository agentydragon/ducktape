/** The Connect binary protocol adds a five-byte data-frame header around each message. */
export function connectProtoFrame(message: Uint8Array): Uint8Array {
  const frame = new Uint8Array(message.byteLength + 5);
  frame[0] = 0;
  new DataView(frame.buffer).setUint32(1, message.byteLength, false);
  frame.set(message, 5);
  return frame;
}

/** A unary Connect protobuf response. */
export function connectProtoResponse(message: Uint8Array): Response {
  return new Response(new Uint8Array(message), { headers: { "content-type": "application/proto" } });
}
