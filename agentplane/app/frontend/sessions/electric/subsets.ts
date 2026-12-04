/** Page sizes and the subset forms the proxy admits. */
import { snakeToCamel, type ColumnMapper, type SubsetParams } from "@electric-sql/client";

// Rows per page: each page before the oldest row a reader holds.
export const PAGE = 30;

// The tail a reader opens on: several pages up front, so opening a thread reads like a couple of
// screens of history rather than one short page that immediately asks for another.
export const INITIAL_ROWS: number = PAGE * 3;

// The proxy's bounds on one subset read.
export const SUBSET_ROWS = 200;

export const SUBSET_BODIES = 100;

// Bodies read ahead of the reader go in reads this size: a body has no size a reader can see before
// reading it, so a read that is not the reader's own stays short.
export const AHEAD_BODIES = 20;

// Every entity subset reads positions newest first; Electric requires an order wherever there is a limit.
export const NEWEST_FIRST = "entity_index DESC";

// The subset forms the proxy admits, besides the pages and the bodies.
export const VIEW_STATE: SubsetParams = { where: "entity_kind = 'view_state'", orderBy: NEWEST_FIRST, limit: 1 };

export const PENDING_COMMANDS: SubsetParams = {
  where: "entity_kind = 'command' AND pending = true",
  orderBy: NEWEST_FIRST,
  limit: SUBSET_ROWS,
};

// Subsets are sent as written: the proxy admits them by their exact form, and Electric's client
// would otherwise rewrite what it takes for identifiers, `ANY` among them.
export const columns: ColumnMapper = { decode: snakeToCamel, encode: (column) => column };

export function batches<T>(values: readonly T[], size: number): T[][] {
  return Array.from({ length: Math.ceil(values.length / size) }, (_, index) =>
    values.slice(index * size, (index + 1) * size)
  );
}

export function commandsById(ids: readonly string[]): SubsetParams {
  const array = ids.map((id) => `"${id.replaceAll("\\", "\\\\").replaceAll('"', '\\"')}"`).join(",");
  return {
    where: "entity_kind = 'command' AND entity_id = ANY($1)",
    params: { "1": `{${array}}` },
    orderBy: NEWEST_FIRST,
    limit: ids.length,
  };
}

export interface BodyId {
  ownerId: string;
  generation: string;
}

export function bodyKey(ownerId: string, generation: string): string {
  return `${ownerId}\u0000${generation}`;
}

export function bodySubset(references: readonly BodyId[]): SubsetParams {
  return {
    where: references
      .map((_, index) => `(owner_id = $${2 * index + 1} AND generation = $${2 * index + 2})`)
      .join(" OR "),
    params: Object.fromEntries(
      references.flatMap((reference, index) => [
        [String(2 * index + 1), reference.ownerId],
        [String(2 * index + 2), reference.generation],
      ])
    ),
  };
}
