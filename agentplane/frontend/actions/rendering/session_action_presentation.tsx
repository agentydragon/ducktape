import type { DescMethod, DescService } from "@bufbuild/protobuf";
import { Text } from "@mantine/core";
import type { ReactNode } from "react";

import { supportsSessionReadProfile } from "../presentation";
import {
  messageDecoder,
  rpcEntry,
  type MethodInput,
  type MethodOutput,
  type NativeRead,
  type UnaryMethod,
} from "../rpc";
import { type ActionPresentation, expandsForRejectedArguments } from "./presentation";
import { type ArgumentsPreview, defineMessagePreview, type PreviewProps } from "./entry";
import { defineMessageResultPreview, type ResultPreview, type ResultPreviewProps } from "./result_entry";

export function presentation(label: string, args: ArgumentsPreview, result: ResultPreview): ActionPresentation {
  return { fallbackLabel: label, pane: { opened: args }, details: { arguments: args, nativeResult: result } };
}

/** A read whose closed compact card shows every argument `args` accepts, decided there under a read profile. */
export function compactSessionRead(label: string, args: ArgumentsPreview, result: ResultPreview): ActionPresentation {
  return {
    fallbackLabel: label,
    pane: { collapsed: args },
    details: { arguments: args, nativeResult: result },
    compactCardExpands: expandsForRejectedArguments(args.schema),
    offersCardDecisionButtons: (input, profile) => {
      if (!supportsSessionReadProfile(profile) || !args.schema.safeParse(input).success) return false;
      return profile ? "with-profile" : true;
    },
  };
}

/** How a native RPC's Action reads on its cards, typed by the RPC's request and response. */
export interface RpcView<M extends UnaryMethod> {
  label: string;
  args: (props: PreviewProps<MethodInput<M>>) => ReactNode;
  result: (props: ResultPreviewProps<MethodOutput<M>>) => ReactNode;
}

/** A presentation and the RPC it presents. */
export interface RpcPresentation {
  method: DescMethod;
  presentation: ActionPresentation;
}

/** A native read decided on its closed compact card when the card shows every argument the request sets. Without
 * `args`, the card shows the read's scope, the same text its notification decides on. */
export function rpcRead<M extends UnaryMethod>(
  read: NativeRead<M>,
  view: Omit<RpcView<M>, "args"> & Partial<Pick<RpcView<M>, "args">>
): RpcPresentation {
  const args = defineMessagePreview<M["input"]>(
    read.method.input,
    view.args ?? (({ args }) => <Text size="sm">{read.scope(args)}</Text>)
  );
  return {
    method: read.method,
    presentation: {
      fallbackLabel: view.label,
      pane: { collapsed: args },
      details: {
        arguments: args,
        nativeResult: defineMessageResultPreview<M["output"]>(read.method.output, view.result),
      },
      compactCardExpands: (input) => read.decidable(input) === undefined,
      offersCardDecisionButtons: (input, profile) => {
        if (!supportsSessionReadProfile(profile) || read.decidable(input) === undefined) return false;
        return profile ? "with-profile" : true;
      },
    },
  };
}

/** A native call decided in full review unless its entire decision preview fits on the closed card. */
export function rpcCall<M extends UnaryMethod>(
  method: M,
  view: RpcView<M> & { compactDecision?: (args: MethodInput<M>) => boolean }
): RpcPresentation {
  const args = defineMessagePreview<M["input"]>(method.input, view.args);
  const result = defineMessageResultPreview<M["output"]>(method.output, view.result);
  if (!view.compactDecision) return { method, presentation: presentation(view.label, args, result) };

  const decoder = messageDecoder<M["input"]>(method.input);
  const canDecide = view.compactDecision;
  return {
    method,
    presentation: {
      fallbackLabel: view.label,
      pane: { collapsed: args },
      details: { arguments: args, nativeResult: result },
      compactCardExpands: expandsForRejectedArguments(args.schema),
      offersCardDecisionButtons: (input, profile) => {
        const parsed = decoder.safeParse(input);
        if (!parsed.success || !canDecide(parsed.data) || !supportsSessionReadProfile(profile)) return false;
        return profile ? "with-profile" : true;
      },
    },
  };
}

/** One service's Action presentations, keyed by registry group and method name. `other`
 * holds the group's Actions that are not reflected RPCs. */
export function rpcPresentationGroup(
  service: DescService,
  entries: readonly RpcPresentation[],
  other: readonly (readonly [string, ActionPresentation])[] = []
): [string, ReadonlyMap<string, ActionPresentation>] {
  const renderers = new Map(other);
  for (const { method, presentation } of entries) {
    if (method.parent !== service)
      throw new Error(`${method.parent.typeName}.${method.name} is not on ${service.typeName}.`);
    renderers.set(method.name, presentation);
  }
  return rpcEntry(service, renderers);
}
