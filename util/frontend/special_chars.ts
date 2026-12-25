// Hidden Unicode characters, and the markers every code view shows in their place.

// Render Unicode bidi controls, default-ignorable code points (including zero-width characters),
// and C0/C1 controls as widgets. Newlines and tabs remain normal layout characters. The document
// itself is never rewritten, so copying from the read-only editor retains the original value.
// The controls are `\p{Cc}` less tab, LF and CR: a class of escapes such as `\u0000-\u001F` is what
// `no-control-regex` rejects.
export const VISIBLE_SPECIAL_CHARS: RegExp =
  /(?![\t\n\r])\p{Cc}|[\p{Bidi_Control}\p{Default_Ignorable_Code_Point}\u2028\u2029\uFFF9-\uFFFC]/gu;
const BIDI_CONTROLS = /\p{Bidi_Control}/u;
const CONTROL_NAMES: ReadonlyMap<number, string> = new Map([
  [0x0000, "NUL"],
  [0x0001, "SOH"],
  [0x0002, "STX"],
  [0x0003, "ETX"],
  [0x0004, "EOT"],
  [0x0005, "ENQ"],
  [0x0006, "ACK"],
  [0x0007, "BEL"],
  [0x0008, "BS"],
  [0x000b, "VT"],
  [0x000c, "FF"],
  [0x000e, "SO"],
  [0x000f, "SI"],
  [0x0010, "DLE"],
  [0x0011, "DC1"],
  [0x0012, "DC2"],
  [0x0013, "DC3"],
  [0x0014, "DC4"],
  [0x0015, "NAK"],
  [0x0016, "SYN"],
  [0x0017, "ETB"],
  [0x0018, "CAN"],
  [0x0019, "EM"],
  [0x001a, "SUB"],
  [0x001b, "ESC"],
  [0x001c, "FS"],
  [0x001d, "GS"],
  [0x001e, "RS"],
  [0x001f, "US"],
  [0x007f, "DEL"],
  [0x00ad, "SHY"],
  [0x061c, "ALM"],
  [0x200b, "ZWSP"],
  [0x200c, "ZWNJ"],
  [0x200d, "ZWJ"],
  [0x200e, "LRM"],
  [0x200f, "RLM"],
  [0x202a, "LRE"],
  [0x202b, "RLE"],
  [0x202c, "PDF"],
  [0x202d, "LRO"],
  [0x202e, "RLO"],
  [0x2060, "WJ"],
  [0x2066, "LRI"],
  [0x2067, "RLI"],
  [0x2068, "FSI"],
  [0x2069, "PDI"],
  [0xfeff, "BOM"],
]);

function codePointLabel(code: number): string {
  return CONTROL_NAMES.get(code) ?? `U+${code.toString(16).toUpperCase().padStart(4, "0")}`;
}

export interface SpecialCharMarker {
  className: string;
  ariaLabel: string;
  title: string;
  text: string;
}

export function specialCharMarker(code: number, description: string | null): SpecialCharMarker {
  const codePoint = `U+${code.toString(16).toUpperCase().padStart(4, "0")}`;
  const isBidi = BIDI_CONTROLS.test(String.fromCodePoint(code));
  const isControl = code <= 0x001f || (code >= 0x007f && code <= 0x009f);
  const kind = isBidi
    ? "bidirectional control"
    : isControl
      ? "control character"
      : code === 0x2028
        ? "line separator"
        : code === 0x2029
          ? "paragraph separator"
          : "default-ignorable character";
  const label = codePointLabel(code);
  return {
    className: `cm-ui-special-char ${isBidi ? "cm-ui-special-char-bidi" : isControl ? "cm-ui-special-char-control" : "cm-ui-special-char-ignorable"}`,
    ariaLabel: `${kind}: ${description ?? label}, ${codePoint}`,
    title: `${kind}: ${label} (${codePoint})`,
    text: `⟦${label}⟧`,
  };
}

export function renderSpecialChar(code: number, description: string | null, _placeholder: string): HTMLElement {
  const { className, ariaLabel, title, text } = specialCharMarker(code, description);
  const marker = document.createElement("span");
  marker.className = className;
  marker.setAttribute("aria-label", ariaLabel);
  marker.title = title;
  marker.textContent = text;
  return marker;
}
