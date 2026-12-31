// Native Action fixtures built from the generated messages, so a proto field rename or removal fails to compile.
import { create, toJson, type DescMessage, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";

import type { UnaryMethod } from "../rpc";

// The Action Service mounts a service under groups its settings name. Renderers key native Actions by RPC method, so
// fixtures mount every service under one test group.
const TEST_GROUP = "test-rpc-mount";

/** A message as the Action Service records it: proto JSON with proto field names, defaults omitted. */
export function protoJson<D extends DescMessage>(schema: D, init: MessageInitShape<D>): JsonObject {
  return toJson(schema, create(schema, init), { useProtoFieldName: true }) as JsonObject;
}

export function rpcArguments<M extends UnaryMethod>(method: M, init: MessageInitShape<M["input"]>): JsonObject {
  return protoJson(method.input, init);
}

export function rpcResult<M extends UnaryMethod>(method: M, init: MessageInitShape<M["output"]>): JsonObject {
  return protoJson(method.output, init);
}

/** The Action identity the Action Service admits `method` under, with the RPC method it records. */
export function rpcAction(method: UnaryMethod): { group: string; name: string; rpcMethod: string } {
  return { group: TEST_GROUP, name: method.name, rpcMethod: `/${method.parent.typeName}/${method.name}` };
}

/** A native Action invocation: its identity and arguments built from the RPC's request message. */
export function rpcInvocation<M extends UnaryMethod>(
  method: M,
  init: MessageInitShape<M["input"]>
): { group: string; name: string; rpcMethod: string; args: JsonObject } {
  return { ...rpcAction(method), args: rpcArguments<M>(method, init) };
}
