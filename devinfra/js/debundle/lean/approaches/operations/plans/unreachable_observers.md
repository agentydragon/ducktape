# Unreachable observers in the linked pivot check

Goal: rows pointing into pivot region `r` stop blocking a move when no unit running in the exchanged window (`pre ++ crossed`) can reach them. Excalidraw `constants`: "cannot exchange units 2019 and 2020; the linked state already exposes the region of unit 2097" (`z8 = {name:"default", defaultTab:T8}`).

Paths relative to `devinfra/js/debundle/lean/`.

## Why masking can't do it

`checkMaskedMove?` (`EsmSplit/CoreJS/LinkedPivotCertificate.lean`) empties one observer row `q`, proves the window on the masked state, restores `q` via `runUnits_restore` (`HiddenRegion.lean`). Restoring `q` needs `Access [] (Outside q)` on the state still holding the other rows. Any cycle `q₁ → q₂ → q₁` among observers breaks every restore order. A hoisted function stores the cells of the names it closes over (`makeFunc`: `env.capture f.closes`), so mutually recursive functions (a React component graph) form such cycles. Raising the 32-region cap of `observerClosure?` can't help.

`z8` reads `T8`, so it takes the reading-pivot path (`checkReads` → `checkPivot`, `LinkedPivotReads.lean`), which had no observer fallback at all.

Fix: frame the window with a non-maximal envelope instead of masking.

## Reachability notion

- Nodes: `HeapNode.obj a`, `HeapNode.cell a`; edges `Edge` (`Reachability.lean`): object → proto, property values, accessors, closure-captured cells (`Code.nodes`), promise slots; cell → its value.
- Envelope `A` (`keptAllowed r K N`): node outside region `r`, and in region 0 (intrinsics), a whole region of `K`, or a node of `N`.
  - `K`: every window unit's region `u.id + 1` (fresh allocations land there).
  - `N`: closure under `Edge` from every record of region 0 and of `K`, `ready.world.handed`, and each window unit's captures `(u.env.capture u.stmt.free).nodes`.
- Unreachable observer: a row with an edge into `r` outside `A`. Ex. `main.js`'s hoisted `TH` reading `z8`: no window unit reaches it.

## Lemma statements

1. Allocation-region frame (#22143). `ReachFrame G r R cells A P m`: premises `Runs G r s.region := s.region ≠ r ∧ G s.region`. `outside` hypotheses: `∀ a, Runs G r a.region → A …`. Existing frames: `G := fun _ => True`.
2. `evaluatorFramesIn (away : Away r R A) (fresh : ∀ a, Runs G r a.region → A (.obj a) ∧ A (.cell a)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) : EvaluatorFrames W G n r R A` (#22143). `evaluatorFrames` = instance at `Unprotected r R`.
3. `KeptPivot ready pre crossed pivot A` (`KeptPivot.lean`): `access : Access [] A ready`; `away : A node → node.addr.region ≠ pivot.id + 1`; `intrinsic`; `scope : ∀ u ∈ pre ++ crossed, u.id ≠ pivot.id ∧ Admits A (u.id + 1) ∧ captures ⊆ A` (`Admits A g`: every record of region `g` in `A`).
   - `keptPivot_move`: `PivotLocal` pivot ⇒ same successful final states for `pre ++ crossed ++ [pivot] ++ suffix` and `pre ++ [pivot] ++ crossed ++ suffix` (frame with `G := Admits A`).
   - `CheckedReads … reads A` now holds a `KeptPivot`; `checkedReads_move`, `checkedReads_throw` are generic in `A`. Plain pivots are `reads = []`.
   - `CheckedPivot.kept`: the old check is `KeptPivot` at `A := Outside r`.

## Check

- `checkWindow`: `checkPivot` first (maximal envelope). On "already exposes": `keptEnvelope` proposes `K`, `N` by DFS from the roots, failing with the first reachable record that points into `r` (named in the refusal); `checkKept?` verifies.
- Trust: the DFS only proposes `A`; soundness is `accessOk ready [] (keptAllowed r K N)` (`accessOk_sound`) plus per-unit region and capture checks. No DFS correctness proof.
- Replaces `checkMaskedMove?` on the allocating path; used on the reading path. `observerClosure?` stays for `checkRows?` (rotations).

## Fixtures

- Accept: `fixtures/unreachable_observers`: three declarations move ahead of the prologue while `later.mjs`'s mutually recursive hoisted functions read two of them (allocating and reading pivots); identical Node output.
- Refuse: a crossed unit hands the hoisted observer to the host (`effect_exchange_test.mjs`).

## Open

- Inert window units (function declarations) still put their region in `K`, so their hoisted functions must not reach `r` even if no window unit calls them. Frame inert units with their own `G` if Excalidraw needs it.
- Performance: one DFS per refused pivot plus a full `accessOk` scan. Cache the edge index per schedule if profiling shows it.
