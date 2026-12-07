# Stable member reads: remaining work

Goal: move a declaration whose initializer reads `o.k` (`o` bound to an allocation-only record literal) ahead of units it follows, across any unit that cannot reach `o`'s region. Real proofs only: no `sorry`, axioms or new trusted premises.

Current behavior: [operations README](../README.md). For a single receiver with a flat, primitive-valued literal initializer, the checker can retain the exact fields across an effectful unit whose scope and reachable heap exclude the receiver's region. An intrinsic Set constructor can also establish `Extends` under `standard-globals`.

## Remaining region checks

- A hoisted closure can capture the receiver before its declaration runs. The initial whole-region check then fails even when the opaque call cannot reach that closure. Build a closed envelope excluding both the record and the closure, then check the actual callback roots and captures against it. `checkWindow` in `KeptPivot.lean` already verifies such envelopes for moving allocations.
- A constructor or call may read only primitive fields from the record and pass the resulting primitives to other code. Its source scope still includes the receiver. Establish the reads in argument evaluation order, then apply the opaque-call frame to the remaining callee and arguments. Preserve any callee or earlier argument effects before substituting a read.
- Two-hop reads need provenance for the child object as well as the parent. The existing region check retains primitive properties of flat literals. A nested record needs a proof that both objects belong to the region being preserved.

**Rejected: a per-move stable-read pivot** (OwnData through `CheckedRegion` of the read binding's region, the `prefix_key` shape). `checkRegion` requires every pre unit to be isolated from that region or its owner; Excalidraw `Z0` (`getFontFamilyFallbacks`, `case Ae.Excalifont:`) sits between `Ae` and `An` and captures `Ae`'s cell. Projection crosses `Z0` through `Extends` without a region condition.

## Excalidraw `constants` beyond this plan

- **"Already exposes the region of unit 2097"** (`LinkedPivotCheck.checkPivot`): after the projection proves `An=Ae.Excalifont`, the linked pivot check refused `constants` (2026-12-04 runs) because a pointer in the linked state reaches `z8={name:"default",defaultTab:T8}` (`DEFAULT_SIDEBAR`). Nested reads and primitive-field facts left it unchanged. Needs its own investigation.
- Later `constants` declarations, bundle order (`chunk-PN7KOLDJ.js`): `MIME_TYPES` (spread), `ALLOWED_PASTE_MIME_TYPES` (`Object.values`, spread), `EXPORT_SOURCE = window.… || window.location.origin`, `LIBRARY_DISABLED_TYPES = new Set(…)`, `DEFAULT_ELEMENT_PROPS`.
- `DEFAULT_ELEMENT_PROPS` (`Ee`) reads `COLOR_PALETTE.black`/`.transparent` (`q`), whose literal calls code (`gray: gt("gray", pt)`), so `q` gets no fact even with region framing. Needs facts for the primitive fields of a record whose other fields run code.

## Risks

- **Fact limit** (`defaultFactLimit = 32`): newer facts evict older ones; a far read refuses. The region proof retains an entry only when it was present before the effectful unit.
- **Cost**: the current retry tracks one receiver of the refused pivot in each linked schedule. Measure larger sets of regions or receivers against the existing split budget.
- **Fuel**: stand-ins must cost exactly what they replace (`padded`), or `RunsAgree.1` (∀ fuel) fails.
- **Duplicate/computed keys**: `literalRecord_origin` needs distinct static keys; lifting it needs the last-definition rule (`keyedProps`).
