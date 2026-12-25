import { useComputedColorScheme } from "@mantine/core";
import type { CSSProperties, JSX } from "react";
import "./icon_size.css";

import {
  GMAIL_ICON_DATA_URI,
  GOOGLE_CALENDAR_ICON_DATA_URI,
  GRAFANA_ICON_DATA_URI,
  HEADLAMP_ICON_ON_DARK_DATA_URI,
  HEADLAMP_ICON_ON_LIGHT_DATA_URI,
  LANGFUSE_ICON_DATA_URI,
} from "./brand_icon_data";

// Brand marks, sized like every other icon by `icon_size.css` (`agentplane-brand-icon`). Their data URIs are generated
// at build time (BUILD.bazel's `brand_icon_data`), so the bundle makes no runtime fetch to the brand's site.
// Decorative: the link text carries the accessible name.

// Gmail's and Google Calendar's own multicolor app icons identify links and previews for the app, where a generic
// mail or calendar glyph would be ambiguous.
const INLINE: CSSProperties = { marginRight: "0.3em" };

export function GmailIcon(): JSX.Element {
  return <img className="agentplane-brand-icon" src={GMAIL_ICON_DATA_URI} alt="" style={INLINE} />;
}

export function GoogleCalendarIcon(): JSX.Element {
  return <img className="agentplane-brand-icon" src={GOOGLE_CALENDAR_ICON_DATA_URI} alt="" style={INLINE} />;
}

/**
 * Headlamp's lamp mark. Like Headlamp's own UI, it swaps variants with the theme. `style` adds spacing when the icon
 * sits inside running text.
 */
export function HeadlampIcon({ style }: { style?: CSSProperties }): JSX.Element {
  const dark = useComputedColorScheme("light") === "dark";
  const src = dark ? HEADLAMP_ICON_ON_DARK_DATA_URI : HEADLAMP_ICON_ON_LIGHT_DATA_URI;
  return <img className="agentplane-brand-icon" src={src} alt="" style={style} />;
}

export function GrafanaIcon(): JSX.Element {
  return <img className="agentplane-brand-icon" src={GRAFANA_ICON_DATA_URI} alt="" />;
}

/** Langfuse's mark, cropped to its bounds (~1.6x wider than tall), so it fills the icon square's width. */
export function LangfuseIcon(): JSX.Element {
  return <img className="agentplane-brand-icon" src={LANGFUSE_ICON_DATA_URI} alt="" />;
}
