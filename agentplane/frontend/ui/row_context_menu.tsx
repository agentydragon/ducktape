import { CopyButton, Menu, Portal } from "@mantine/core";
import { type HTMLAttributes, type JSX, type ReactNode, useEffect, useRef, useState } from "react";

import { IconLink } from "./icons";

type MenuPoint = { x: number; y: number };
const LONG_PRESS_MS = 500;
const TOUCH_SLOP_PX = 10;

/** Bind a row or link without replacing its regular click or touch scrolling. */
export function useRowContextMenu<T extends HTMLElement>(): {
  row: HTMLAttributes<T>;
  point: MenuPoint | null;
  close: () => void;
} {
  const [point, setPoint] = useState<MenuPoint | null>(null);
  const press = useRef<{ id: number; point: MenuPoint; timer: number } | null>(null);
  const suppressClick = useRef(false);
  const cancelPress = () => {
    if (press.current) window.clearTimeout(press.current.timer);
    press.current = null;
  };

  useEffect(() => cancelPress, []);

  const row: HTMLAttributes<T> = {
    "aria-haspopup": "menu",
    "aria-expanded": point !== null,
    onClickCapture(event) {
      if (!event.currentTarget.contains(event.target as Node) || !suppressClick.current) return;
      suppressClick.current = false;
      event.preventDefault();
      event.stopPropagation();
    },
    onContextMenu(event) {
      if (!event.currentTarget.contains(event.target as Node)) return;
      event.preventDefault();
      event.stopPropagation();
      if (press.current) suppressClick.current = true;
      cancelPress();
      setPoint({ x: event.clientX, y: event.clientY });
    },
    onPointerDown(event) {
      if (!event.currentTarget.contains(event.target as Node)) return;
      suppressClick.current = false;
      if (event.pointerType !== "touch" || !event.isPrimary) return;
      const control = (event.target as Element).closest("button, input, textarea, select, [role=switch]");
      if (control && control !== event.currentTarget) return;
      cancelPress();
      const at = { x: event.clientX, y: event.clientY };
      const timer = window.setTimeout(() => {
        press.current = null;
        suppressClick.current = true;
        setPoint(at);
      }, LONG_PRESS_MS);
      press.current = { id: event.pointerId, point: at, timer };
    },
    onPointerMove(event) {
      const active = press.current;
      if (
        active?.id === event.pointerId &&
        Math.hypot(event.clientX - active.point.x, event.clientY - active.point.y) > TOUCH_SLOP_PX
      )
        cancelPress();
    },
    onPointerUp: cancelPress,
    onPointerCancel: cancelPress,
    onKeyDown(event) {
      if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
      if (!event.currentTarget.contains(event.target as Node)) return;
      event.preventDefault();
      event.stopPropagation();
      const { left, bottom } = (event.target as HTMLElement).getBoundingClientRect();
      setPoint({ x: left, y: bottom });
    },
  };

  return { row, point, close: () => setPoint(null) };
}

export function RowContextMenu({
  point,
  close,
  children,
}: {
  point: MenuPoint | null;
  close: () => void;
  children: ReactNode;
}): JSX.Element {
  return (
    <Portal>
      <Menu opened={point !== null} onClose={close} position="bottom-start" shadow="md">
        <Menu.Target>
          <span
            aria-hidden="true"
            style={{ position: "fixed", left: point?.x, top: point?.y, width: 1, height: 1, pointerEvents: "none" }}
          />
        </Menu.Target>
        <Menu.Dropdown
          onKeyDown={(event) => {
            if (event.key !== "Escape") return;
            event.stopPropagation();
            close();
          }}
        >
          {point !== null && children}
        </Menu.Dropdown>
      </Menu>
    </Portal>
  );
}

/** Copies the absolute URL of a route while keeping the menu open for feedback. */
export function CopyLinkMenuItem({ href }: { href: string }): JSX.Element {
  return (
    <CopyButton value={new URL(href, window.location.href).href}>
      {({ copy, copied }) => (
        <Menu.Item leftSection={<IconLink aria-hidden="true" />} closeMenuOnClick={false} onClick={copy}>
          {copied ? "Copied link" : "Copy link"}
        </Menu.Item>
      )}
    </CopyButton>
  );
}
