import { Anchor, Code } from "@mantine/core";
import { createContext, type JSX, type ReactNode, useContext } from "react";
import { useQuery } from "@tanstack/react-query";
import { z } from "zod";

import type { GrocyReferenceSummary } from "../../../../action_service/api/contracts/operator_action_service_pb";
import { getGrocyReferenceSummaries } from "../client";
import { definePreview, type PreviewProps, useCompactPane } from "./entry";
import type { ActionOutcome, ActionPresentation } from "./presentation";
import type { ResultPreview } from "./result_entry";

export const GROCY_BASE: string = "https://grocy-sf.allegedly.works";
export const listArguments: z.ZodType<{ detail?: "brief" | "full" }> = z.strictObject({
  detail: z.enum(["brief", "full"]).optional(),
});
export const apiId: z.ZodType<number> = z.union([z.number().int(), z.string().regex(/^\d+$/).transform(Number)]);
export const reference: z.ZodType<string | number> = z.union([z.number().int(), z.string()]);

export function objectLink(path: string, id: number, name: string): JSX.Element {
  return (
    <Anchor href={`${GROCY_BASE}/${path}/${id}`} target="_blank" rel="noreferrer" inherit>
      {name}
    </Anchor>
  );
}

const review = createContext<string | undefined>(undefined);
const referenceRoutes = {
  products: ["product", "Product"],
  locations: ["location", "Location"],
  quantity_units: ["quantityunit", "Quantity unit"],
  product_groups: ["productgroup", "Product group"],
  shopping_lists: ["shoppinglist", "Shopping list"],
  stock_entries: ["stockentry", "Stock entry"],
} as const;

export type GrocyReferenceKind = keyof typeof referenceRoutes;

export function GrocyReview({ requestId, children }: { requestId?: string; children: ReactNode }): JSX.Element {
  return <review.Provider value={requestId}>{children}</review.Provider>;
}

export function useGrocyReferences(): ReadonlyMap<string, GrocyReferenceSummary> | undefined {
  return useGrocyRequestReferences(useContext(review));
}

export function useGrocyRequestReferences(requestId?: string): ReadonlyMap<string, GrocyReferenceSummary> | undefined {
  const query = useQuery({
    queryKey: ["action-integration-preview", "grocy", requestId],
    queryFn: ({ signal }) => getGrocyReferenceSummaries(requestId ?? "", signal),
    enabled: Boolean(requestId),
    retry: false,
    staleTime: 30_000,
  });
  return query.isSuccess ? query.data : undefined;
}

function GrocyReference({ kind, id }: { kind: GrocyReferenceKind; id: number }): JSX.Element {
  const refs = useGrocyReferences();
  const compact = useCompactPane();
  const [path, fallback] = referenceRoutes[kind];
  const name = refs?.get(`${kind}/${id}`)?.name || `${fallback} #${id}`;
  return compact ? <>{name}</> : objectLink(path, id, name);
}

export function displayRef(value: string | number, kind?: GrocyReferenceKind): ReactNode {
  if (typeof value === "string") return value;
  return kind ? <GrocyReference kind={kind} id={value} /> : <Code>{value}</Code>;
}

export const batchError: z.ZodType<{ kind: "error"; error: string }> = z.strictObject({
  kind: z.literal("error"),
  error: z.string(),
});
type Creation = { kind: "ok"; created_object_id?: number | null } | z.infer<typeof batchError>;
export const createResult: z.ZodType<Creation[]> = z.array(
  z.union([z.strictObject({ kind: z.literal("ok"), created_object_id: z.number().int().nullish() }), batchError])
);

type BatchRow = { kind: "ok" | "error" };

export function batchOutcome(schema: z.ZodType<BatchRow | BatchRow[]>): (value: unknown) => ActionOutcome | undefined {
  return (value) => {
    const parsed = schema.safeParse(value);
    if (!parsed.success) return undefined;
    const rows = Array.isArray(parsed.data) ? parsed.data : [parsed.data];
    const failures = rows.filter((row) => row.kind === "error").length;
    return failures === 0
      ? undefined
      : { label: failures === rows.length ? "All items failed" : "Partially completed", failed: true };
  };
}

export function grocyRequest<S extends z.ZodType>(
  label: string,
  schema: S,
  preview: (props: PreviewProps<z.infer<S>>) => ReactNode,
  result: ResultPreview,
  summary?: (props: PreviewProps<z.infer<S>>) => ReactNode
): ActionPresentation {
  const Preview = preview;
  const argumentsPreview = definePreview(schema, ({ args, requestId }) => (
    <GrocyReview requestId={requestId}>
      <Preview args={args} requestId={requestId} />
    </GrocyReview>
  ));
  const collapsed =
    summary &&
    definePreview(schema, function GrocySummary({ args, requestId }) {
      const Summary = summary;
      return (
        <GrocyReview requestId={requestId}>
          <Summary args={args} requestId={requestId} />
        </GrocyReview>
      );
    });
  return {
    fallbackLabel: label,
    pane: { collapsed, opened: argumentsPreview },
    details: { arguments: argumentsPreview, result, pendingPreviewOnly: true },
  };
}
