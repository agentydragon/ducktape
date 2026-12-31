// Native Action fixtures built from the generated messages, so a proto field rename or removal fails to compile.
import {
  create,
  getOption,
  toJson,
  type DescMessage,
  type JsonObject,
  type MessageInitShape,
} from "@bufbuild/protobuf";

import { action_group } from "../../../proto/action_pb";
import type { UnaryMethod } from "../rpc";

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
  const group = getOption(method.parent, action_group);
  if (!group) throw new Error(`${method.parent.typeName} has no action_group option.`);
  return { group, name: method.name, rpcMethod: `/${method.parent.typeName}/${method.name}` };
}

/** A native Action invocation: its identity and arguments built from the RPC's request message. */
export function rpcInvocation<M extends UnaryMethod>(
  method: M,
  init: MessageInitShape<M["input"]>
): { group: string; name: string; rpcMethod: string; args: JsonObject } {
  return { ...rpcAction(method), args: rpcArguments<M>(method, init) };
}
