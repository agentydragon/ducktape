# Rust pipeline over the Excalidraw corpus

`:debundle` runs [`spec/`](spec) through the Rust gate; `:analysis` holds its
saved analysis. `spec/` is a frozen copy of the Excalidraw spec as the Rust gate
accepted it on 2026-12-05. It is deleted with `rust_pipeline/`. Extend the Lean
spec in [`excalidraw/spec`](../../excalidraw/spec) instead; this copy changes
only to keep the Rust gate green.
