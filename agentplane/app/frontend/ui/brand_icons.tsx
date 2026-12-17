import { useComputedColorScheme } from "@mantine/core";
import type { CSSProperties, JSX } from "react";

import {
  GMAIL_ICON_DATA_URI,
  GOOGLE_CALENDAR_ICON_DATA_URI,
  GRAFANA_ICON_DATA_URI,
  HEADLAMP_ICON_ON_DARK_DATA_URI,
  HEADLAMP_ICON_ON_LIGHT_DATA_URI,
  LANGFUSE_ICON_DATA_URI,
} from "./brand_icon_data";

// Gmail's and Google Calendar's own multicolor app icons. They identify links and previews for the
// app, where a generic mail or calendar glyph would be ambiguous. Their
// data URIs are generated at build time (BUILD.bazel's `brand_icon_data`), so the bundle makes no
// runtime fetch to google.com. Decorative: the link text carries the accessible name.
const inline: CSSProperties = { width: "1.15em", height: "1.15em", marginRight: "0.3em", verticalAlign: "text-bottom" };

export function GmailIcon(): JSX.Element {
  return <img src={GMAIL_ICON_DATA_URI} alt="" style={inline} />;
}

export function GoogleCalendarIcon(): JSX.Element {
  return <img src={GOOGLE_CALENDAR_ICON_DATA_URI} alt="" style={inline} />;
}

/**
 * Headlamp's lamp mark, `size` wide (a CSS length or pixels). Like Headlamp's own UI, it swaps variants with the theme.
 * `style` overrides the default, e.g. to set `vertical-align` when the icon sits inside running text.
 */
export function HeadlampIcon({ size, style }: { size: number | string; style?: CSSProperties }): JSX.Element {
  const dark = useComputedColorScheme("light") === "dark";
  const src = dark ? HEADLAMP_ICON_ON_DARK_DATA_URI : HEADLAMP_ICON_ON_LIGHT_DATA_URI;
  return <img src={src} alt="" style={{ width: size, height: "auto", ...style }} />;
}

/** Grafana's mark, sized in pixels for menu items. */
export function GrafanaIcon({ size }: { size: number }): JSX.Element {
  return <img src={GRAFANA_ICON_DATA_URI} alt="" width={size} style={{ height: "auto" }} />;
}

/**
 * Langfuse's mark is cropped to its bounds and ~1.6x wider than tall: `size` wide makes it look small next to the square
 * icons and `size` tall too big, so it is 1.25x `size` wide.
 */
export function LangfuseIcon({ size }: { size: number }): JSX.Element {
  return <img src={LANGFUSE_ICON_DATA_URI} alt="" width={size * 1.25} style={{ height: "auto" }} />;
}
