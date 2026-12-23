# Frontend primitives

`Markdown` and `CodeBlock` render untrusted prose and read-only code.
`CodeBlock` and `InlineCode` fetch CodeMirror on first use, showing plain text until it arrives.
`JsonView` pretty-prints structured values with the same code widget;
`HighlightedText` displays pre-serialized JSON or plain text.
`Disclosure`, `DisclosureCard`, `DisclosureBody` and `ClampedBlock` coordinate
nested headings and expandable content. A collapsed preview bounds its children in CSS
from first layout, including while a lazy code editor mounts or rewraps. Measurement
controls the expansion button. These primitives also serve non-transcript
views, alongside tooltips and resizable panes.

The [transcript package](transcript/README.md) composes these primitives into message
presentation and virtualized history, with retained expansion state, scrolling,
geometry and diagnostics. Applications supply their own decoding and grouping policies.

## Tabler icons

Import each icon by its default export from a subpath such as
`@tabler/icons-react/dist/esm/icons/IconCheck.mjs`. The package barrel has exhausted
esbuild's memory on RBE at about 8.7 GB.

Add `//util/frontend:tabler_icons` to the importing `ts_library`'s `srcs`.
Include [that declaration](tabler_icons.d.ts) in the app's `tsconfig.json` for
editors and type-aware lint. The wildcard covers the otherwise untyped subpaths.
Build the app bundle to catch a misspelled icon name.
