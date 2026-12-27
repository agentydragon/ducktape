import { Button } from "@mantine/core";
import {
  type JSX,
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from "react";
import { flushSync } from "react-dom";

import IconArrowDown from "@tabler/icons-react/dist/esm/icons/IconArrowDown.mjs";
import { DISCLOSURE_STICKY_Z_INDEX } from "../disclosure";
import { HistoryGeometry, type RowDescriptor } from "./history_geometry";
import { HistoryViewport, type ReadingPosition } from "./history_viewport";
import type { HistoryDiagnostics } from "./history_diagnostics";

export interface HistoryItem<T> extends RowDescriptor {
  readonly value: T;
  /** Stable content identities let a reading anchor survive regrouping into another row. */
  readonly anchorKeys?: readonly string[];
  readonly dataAttributes?: Record<string, string>;
  readonly presentation?: { kind: string; entityCount: number };
}

export interface VirtualizedHistoryProps<T> {
  /** Include the captured version when switching versions must reset measurements and reader intent. */
  scopeId: string;
  rows: readonly HistoryItem<T>[];
  renderRow: (value: T) => ReactNode;
  label: string;
  showJumpToLatest: boolean;
  /** While the tail is missing, prefetch within one screen of the end and keep the reading anchor. */
  loadNewer?: () => void;
  position?: ReadingPosition;
  /** `load` runs whenever the reader nears the oldest row, possibly again before `loading` renders,
   * so it must ignore calls while a page is in flight. While earlier rows exist or load, `placeholder`
   * is the first row: it stands in for them, shaped like them, and shows the wait while `loading`.
   * It stays in place between pages, so a reader reaching the top finds it there. */
  earlier?: { available: boolean; loading: boolean; load: () => void; placeholder: JSX.Element };
  tail?: ReactNode;
  onClick?: React.MouseEventHandler<HTMLDivElement>;
  diagnostics?: HistoryDiagnostics;
}

/** The first row while earlier rows exist or load. The viewport never anchors the reader on it, so
 * the rows below stay where they are as a page arrives above them. */
const EARLIER: unique symbol = Symbol("earlier");
const EARLIER_ROW: HistoryItem<typeof EARLIER> = {
  key: "\u0000earlier",
  revision: "",
  value: EARLIER,
  dataAttributes: { "data-history-earlier": "" },
  presentation: { kind: "earlier", entityCount: 0 },
};

/** A scope change disposes measurements, observers, and queued scroll work together. */
export function VirtualizedHistory<T>(props: VirtualizedHistoryProps<T>): JSX.Element {
  return <HistoryViewportView key={props.scopeId} {...props} />;
}

function HistoryViewportView<T>({
  scopeId,
  rows,
  renderRow,
  label,
  showJumpToLatest,
  loadNewer,
  position,
  earlier,
  tail,
  onClick,
  diagnostics,
}: VirtualizedHistoryProps<T>): JSX.Element {
  const viewId = useId();
  const viewport = useRef<HTMLDivElement>(null);
  const contents = useRef<HTMLDivElement>(null);
  const tailContent = useRef<HTMLDivElement>(null);
  const [, redraw] = useReducer((value: number) => value + 1, 0);
  const loadOlder = useRef<() => void>(() => undefined);
  loadOlder.current = () => {
    if (earlier?.available) earlier.load();
  };
  const [geometry] = useState(() => new HistoryGeometry(scopeId));
  const [controller] = useState(
    () =>
      new HistoryViewport(
        scopeId,
        viewId,
        geometry,
        (synchronous) => {
          if (synchronous) flushSync(redraw);
          else redraw();
        },
        () => loadOlder.current(),
        diagnostics,
        position
      )
  );
  const placeholder = earlier && (earlier.available || earlier.loading) ? earlier.placeholder : null;
  const leading = placeholder !== null;
  // Scrolling re-renders without changing rows; geometry.plan() also reuses its plan then.
  const planned = useMemo<readonly HistoryItem<T | typeof EARLIER>[]>(
    () => (leading ? [EARLIER_ROW, ...rows] : rows),
    [leading, rows]
  );
  const plan = geometry.plan(planned, controller.width);
  const entities = useMemo(
    () => new Map(rows.flatMap((row) => (row.anchorKeys ?? []).map((key) => [key, row.key] as const))),
    [rows]
  );
  const presentations = useMemo(
    () => new Map(planned.map((row) => [row.key, row.presentation ?? { kind: "row", entityCount: 1 }])),
    [planned]
  );
  const mounted = controller.range(plan, entities);
  useLayoutEffect(() => {
    controller.mount(viewport.current!, contents.current!, tailContent.current!);
    const unregister = diagnostics?.register(viewId, () => controller.snapshot());
    return () => {
      unregister?.();
      controller.dispose();
    };
  }, [controller, viewId, diagnostics]);
  useLayoutEffect(() => {
    controller.commit(plan, entities, presentations, loadNewer);
  });
  useEffect(() => {
    diagnostics?.mark({
      kind: "older-state",
      loading: earlier?.loading ?? false,
      available: earlier?.available ?? false,
      rowCount: rows.length,
    });
  }, [earlier?.loading, earlier?.available, rows.length, diagnostics]);
  return (
    <div
      ref={viewport}
      role="region"
      aria-label={label}
      tabIndex={0}
      style={{
        isolation: "isolate",
        overflowY: "auto",
        overflowAnchor: "none",
        scrollbarGutter: "stable",
        flex: 1,
        minHeight: 0,
      }}
      onWheel={(event) =>
        controller.input(
          "wheel",
          event.deltaY < 0 ? "up" : "down",
          event.deltaY < 0
            ? event.currentTarget.scrollTop > 0
            : event.currentTarget.scrollTop < event.currentTarget.scrollHeight - event.currentTarget.clientHeight
        )
      }
      onKeyDown={(event) => controller.key(event.key)}
      onPointerDown={() => controller.pointerDown()}
      onPointerUp={() => controller.pointerUp()}
      onPointerCancel={() => controller.pointerUp()}
      onTouchStart={(event) => {
        if (event.touches[0]) controller.touchStart(event.touches[0].clientY);
      }}
      onTouchMove={(event) => {
        if (event.touches[0]) controller.touchMove(event.touches[0].clientY);
      }}
      onTouchEnd={() => controller.touchEnd()}
      onScroll={() => controller.scrolled()}
      onClickCapture={(event) => {
        if (!(event.target instanceof Element)) return;
        const target = event.target.closest<HTMLElement>("[aria-expanded], summary");
        if (target) controller.disclose(target);
      }}
      onClick={onClick}
    >
      <div ref={contents} style={{ height: plan.total, position: "relative" }}>
        {mounted.map((item) => {
          const row = planned[item.index];
          return (
            <div
              key={item.key}
              data-history-row-key={item.key}
              data-index={item.index}
              {...row.dataAttributes}
              style={{
                position: "absolute",
                top: item.start,
                left: 0,
                width: "100%",
                paddingBottom: "var(--mantine-spacing-xs)",
              }}
            >
              {row.value === EARLIER ? placeholder : renderRow(row.value)}
            </div>
          );
        })}
      </div>
      <div ref={tailContent}>{tail}</div>
      {showJumpToLatest && !controller.endVisible && (
        <div
          style={{
            position: "sticky",
            bottom: 0,
            height: 0,
            zIndex: DISCLOSURE_STICKY_Z_INDEX + 1,
            display: "flex",
            justifyContent: "center",
            alignItems: "flex-end",
            pointerEvents: "none",
          }}
        >
          <Button
            size="compact-xs"
            variant="default"
            radius="xl"
            mb="xs"
            leftSection={<IconArrowDown size={14} />}
            onClick={() => controller.follow()}
            style={{ pointerEvents: "auto" }}
          >
            Jump to latest
          </Button>
        </div>
      )}
    </div>
  );
}
