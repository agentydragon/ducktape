# Stable member reads: remaining work

Goal: move a declaration whose initializer reads `o.k` (`o` bound to an allocation-only record literal) ahead of units it follows, across any unit that cannot reach `o`'s region. Real proofs only: no `sorry`, axioms or new trusted premises.

Current behavior: [README](../README.md), the `o.k` paragraphs. The projection forgets every fact at an unrecognized unit between the record and the read. An intrinsic Set constructor can establish `Extends` under `standard-globals`. Carrying facts through an opaque constructor needs evidence about the records its arguments and callbacks can reach.

Paths are relative to `devinfra/js/debundle/lean/`.

## Step 4: region-framed facts (`lean-region-framed-facts`)

Keep a fact across an unrecognized unit when that unit is isolated from the fact's region. Needed for reads across effectful units, e.g. `COLOR_PALETTE.black` read from another module. Est. ~350 lines: `LinkedPivotInit.lean` ~+30, `PrefixProjection.lean` ~+250 (new import of `LinkedPivotReads`/`LinkedPivotCheck`; check for cycles), fixture with an effectful unit between record and read.

`RecordOrigin.literalRecord_origin` must also return `a.region = s.region`.

```lean
-- LinkedPivotInit.lean: an isolated unit keeps the whole region,
-- `isolated_cellAt` becomes a corollary.
theorem isolated_region {q n : Nat} (hq : q ≠ 0) {u : LinkedUnit} (safe : IsolatedUnit q u)
    {s t : State w} {f : Flow} (access : Access [] (Outside q) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) :
    t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]?

-- PrefixProjection.lean
structure Facts where
  live : Addr → Bool
  entries : List (Addr × Shape)
  closed : List Nat   -- regions q with `Access [] (Outside q)`
structure Holds (p : Facts) (s : State w) : Prop where
  live : …; entry : …   -- `.fields` entries add `a.region = c.region`
  closed : ∀ q ∈ p.closed, Access [] (Outside q) s

/-- Facts whose cell and record lie in region `q` depend on region `q` only. -/
private theorem Holds.region {s t : State w} (h : Holds p s) (q : Nat) (hq : q ∈ p.closed)
    (heap : t.heap[q]? = s.heap[q]?) (cells : t.cells[q]? = s.cells[q]?)
    (closed : ∀ r ∈ p.closed, Access [] (Outside r) t) : Holds (p.restrict q) t
```

`step` for an unrecognized unit: keep the facts of each closed region `q` the unit is isolated from (`unitEnvOk`, capture nodes outside `q`; proof `isolated_region` + `isolated_access`), forget the rest. A recognized unit keeps `q` closed if isolated from it (`isolated_access`) or if it owns `q` (`OwnsRegion.access`); otherwise `q` leaves `closed` but its facts stay (`Extends`). Candidate regions: declaring regions of record facts, checked once on the probe state (`accessOk ready [] (outsideRegion q)`, `Access.linkState`). Reuses `IsolatedUnit`, `unitEnvOk`, `isolatedFrame`/`evaluatorFrames`, `isolated_access`, `OwnsRegion.access`.

Refusals step 4 keeps: a write (`o.k = v`, `o = …`, `delete o.k`, `Object.defineProperty(o, …)`, `Object.freeze(o)`) or escape (`f(o)`, `window.x = o`) captures `o`'s cell, so the unit is not isolated and facts go. An allocation-only escape (`x = {o}`, `Z0 = () => o.k`) keeps facts but ends closedness.

**Rejected: a per-move stable-read pivot** (OwnData through `CheckedRegion` of the read binding's region, the `prefix_key` shape). `checkRegion` requires every pre unit to be isolated from that region or its owner; Excalidraw `Z0` (`getFontFamilyFallbacks`, `case Ae.Excalifont:`) sits between `Ae` and `An` and captures `Ae`'s cell. Projection crosses `Z0` through `Extends` without a region condition.

## Excalidraw `constants` beyond this plan

- **"Already exposes the region of unit 2097"** (`LinkedPivotCheck.checkPivot`): after the projection proves `An=Ae.Excalifont`, the linked pivot check refused `constants` (2026-12-04 runs) because a pointer in the linked state reaches `z8={name:"default",defaultTab:T8}` (`DEFAULT_SIDEBAR`). Nested reads and primitive-field facts left it unchanged. Not covered here; needs its own investigation.
- Later `constants` declarations, bundle order (`chunk-PN7KOLDJ.js`): `MIME_TYPES` (spread), `ALLOWED_PASTE_MIME_TYPES` (`Object.values`, spread), `EXPORT_SOURCE = window.… || window.location.origin`, `LIBRARY_DISABLED_TYPES = new Set(…)`, `DEFAULT_ELEMENT_PROPS`.
- `DEFAULT_ELEMENT_PROPS` (`Ee`) reads `COLOR_PALETTE.black`/`.transparent` (`q`), whose literal calls code (`gray: gt("gray", pt)`), so `q` gets no fact even under step 4. Needs facts for the primitive fields of a record whose other fields run code.

## Risks

- **Fact limit** (`defaultFactLimit = 32`): a failed projection can retry with facts for advancing member reads ranked first. The cap still applies, so many relevant cells or an earlier invalidation can still leave a read unproved.
- **Closedness is fragile**: any reader closure (`Z0`) ends it. Lifting that needs frames over a region _set_ (`Outside Q`), i.e. `evaluatorFrames` beyond `Unprotected r R`. Large, not planned.
- **Cost**: a capture check per unit per closed region on both lists, plus an `accessOk` per candidate region. Bound the candidate set; profile against the 30 s budget.
- **Fuel**: stand-ins must cost exactly what they replace (`padded`), or `RunsAgree.1` (∀ fuel) fails.
- **Duplicate/computed keys**: `literalRecord_origin` needs distinct static keys; lifting it needs the last-definition rule (`keyedProps`).
