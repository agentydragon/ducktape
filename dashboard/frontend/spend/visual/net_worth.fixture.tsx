import "@mantine/core/styles.css";

import { NetWorthPage } from "../net_worth";
import { mount } from "./mount";

type DateTick = { label: string; x: number };
const dateTicks = new WeakMap<HTMLCanvasElement, Map<string, number>>();

/** The date labels that Chart.js last painted on `canvas`, with their x positions on the page. */
const readDateTicks = (canvas: HTMLCanvasElement): DateTick[] =>
  [...(dateTicks.get(canvas) ?? [])].map(([label, x]) => ({ label, x }));

const context = CanvasRenderingContext2D.prototype;
const { clearRect, fillText } = context;
context.clearRect = function (...args) {
  dateTicks.delete(this.canvas);
  clearRect.apply(this, args);
};
context.fillText = function (label, x, y, ...rest) {
  if (/^(Sep|Oct) [0-9]{1,2}(, 2026)?$/.test(label)) {
    const ticks = dateTicks.get(this.canvas) ?? new Map<string, number>();
    const point = this.getTransform().transformPoint(new DOMPoint(x, y));
    ticks.set(label, this.canvas.getBoundingClientRect().left + point.x / devicePixelRatio);
    dateTicks.set(this.canvas, ticks);
  }
  fillText.call(this, label, x, y, ...rest);
};

const mounts = { mountNetWorth: () => mount(<NetWorthPage />), readDateTicks };

declare global {
  interface Window {
    netWorth: typeof mounts;
  }
}
window.netWorth = mounts;
