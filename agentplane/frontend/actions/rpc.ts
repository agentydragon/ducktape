// Native Actions are reflected gRPC methods: the Action Service admits each under its service's `action_group` and
// the method's own name, and records its arguments and result as the method's proto JSON. The frontend reads both
// with the generated descriptors, so a renderer is typed by the method it presents.
import {
  fromJson,
  getOption,
  isFieldSet,
  type DescEnum,
  type DescMessage,
  type DescMethod,
  type DescService,
  type JsonValue,
  type MessageShape,
} from "@bufbuild/protobuf";

import { action_group } from "../../proto/action_pb";

/** A generated unary method, typed with its request and response messages. */
export type UnaryMethod<I extends DescMessage = DescMessage, O extends DescMessage = DescMessage> = DescMethod & {
  methodKind: "unary";
  input: I;
  output: O;
};

export type MethodInput<M extends UnaryMethod> = MessageShape<M["input"]>;
export type MethodOutput<M extends UnaryMethod> = MessageShape<M["output"]>;

/** The Action group a reflected service's methods are admitted under. */
export function actionGroup(service: DescService): string {
  const group = getOption(service, action_group);
  if (!group) throw new Error(`${service.typeName} has no action_group option.`);
  return group;
}

/** A parse in the shape the preview registry consumes; zod schemas have the same `safeParse`. */
export interface Decoder<T> {
  safeParse(value: unknown): { success: true; data: T } | { success: false };
}

/** Recorded proto JSON as the generated message. Fields or enum values this build does not know fail to decode, so the
 * view falls back to the recorded data. */
export function messageDecoder<D extends DescMessage>(schema: D): Decoder<MessageShape<D>> {
  return {
    safeParse(value) {
      try {
        // Recorded arguments and results are JSON: they come from the ActionRequest's Struct and Value fields.
        return { success: true, data: fromJson(schema, value as JsonValue) };
      } catch {
        return { success: false };
      }
    },
  };
}

/** Every field and oneof of a message, by its generated property name. */
export type MessageMembers<D extends DescMessage> = Exclude<keyof MessageShape<D>, "$typeName" | "$unknown">;

/** Which of a request's members a compact card shows. Typed over all of them, so a new proto field does not compile
 * until its renderer says whether the card shows it. */
export type ShownMembers<D extends DescMessage> = Readonly<Record<MessageMembers<D>, boolean>>;

/** A native read that its compact card and notification can offer for decision without full review. */
export interface NativeRead<M extends UnaryMethod> {
  method: M;
  /** The decoded arguments when the compact views show every argument set; `undefined` sends the request to full
   * review. */
  decidable(args: unknown): MethodInput<M> | undefined;
  /** What the read covers: a notification's decision text, and the compact card's row unless its renderer draws one. */
  scope(args: MethodInput<M>): string;
}

export function nativeRead<M extends UnaryMethod>(
  method: M,
  shown: ShownMembers<M["input"]>,
  scope: (args: MethodInput<M>) => string
): NativeRead<M> {
  const decoder = messageDecoder<M["input"]>(method.input);
  const members = method.input.members.filter((member) => !shown[member.localName as MessageMembers<M["input"]>]);
  return {
    method,
    scope,
    decidable(args) {
      const parsed = decoder.safeParse(args);
      if (!parsed.success) return undefined;
      const hidden = members.some((member) =>
        member.kind === "oneof"
          ? member.fields.some((field) => isFieldSet(parsed.data, field))
          : isFieldSet(parsed.data, member)
      );
      return hidden ? undefined : parsed.data;
    },
  };
}

/** An enum value's own name ("RUNNING" for `OPERATING_MODE_RUNNING`); `undefined` when unset or unknown. */
export function enumValueName(schema: DescEnum, value: number): string | undefined {
  return value === 0 ? undefined : schema.value[value]?.localName;
}
