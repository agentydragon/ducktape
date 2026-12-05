# Unreachable observers in the linked pivot check

Goal: rows pointing into pivot region `r` stop blocking a move when no unit running in the exchanged window (`pre ++ crossed`) can reach them. Excalidraw `constants`: "cannot exchange units 2019 and 2020; the linked state already exposes the region of unit 2097" (`z8 = {name:"default", defaultTab:T8}`).

Paths relative to `devinfra/js/debundle/lean/`.

## Why masking can't do it

`checkMaskedMove?` (`EsmSplit/CoreJS/LinkedPivotCertificate.lean`) empties one observer row `q`, proves the window on the masked state, restores `q` via `runUnits_restore` (`HiddenRegion.lean`). Restoring `q` needs `Access [] (Outside q)` on the state still holding the other rows. Any cycle `q₁ → q₂ → q₁` among observers breaks every restore order. Stored closures carry their whole defining scope (`Code.nodes = env.nodes`, untrimmed), so a module's hoisted functions and its scope cells form one strongly connected component. Raising the 32-region cap of `observerClosure?` can't help.

Fix: frame the window with a non-maximal envelope instead of masking.

## Reachability notion

- Nodes: `HeapNode.obj a`, `HeapNode.cell a`; edges `Edge` (`Reachability.lean`): object → proto, property values, accessors, closure-captured env cells (`Code.nodes`: the full stored `env.nodes`), promise slots; cell → its value.
- Envelope `A` (node-granular, computed): `allowed n := K.contains n.addr.region || N.contains n`.
  - `K`: whole regions: every window unit's region `u.id + 1` (fresh allocations land there).
  - `N`: nodes closed under `Edge` from roots: `ready.world.handed`, intrinsic roots (`objectProto`, `functionProto`, per-kind instance protos, `arrayProto`, `arrayIteratorProto`, `regexpProto`, `promiseProto`), each window unit's captured nodes `(u.env.capture u.stmt.free).nodes`, and every edge out of the `K` rows.
- Unreachable observer: a row with an edge into `r` outside `A`. Ex. `main.js`'s hoisted `TH` reading `z8` is in no window unit's closure.
- Requirement: no node of region `r` in `A`; `r ∉ K`.

## Lemma statements

1. Allocation-region frame (refactor; no behavior change). `ReachFrame` gains `G : Nat → Prop`, the regions computations may run in:

   ```lean
   structure ReachFrame (G : Nat → Prop) (r : Nat) (R) (cells) (A) (P) (m : M W α) : Prop where
     replace : ∀ s H C, Access cells A s → s.region ≠ r → G s.region → m (s.put r H C) = (m s).put r H C
     preserves : ∀ s, Access cells A s → s.region ≠ r → G s.region → (m s).Preserves r R s
     accessible : ∀ s, Access cells A s → s.region ≠ r → G s.region → (m s).Accessible cells A P
   ```

   Every `outside : ∀ a, a.region ≠ r → A (.obj a)` / `(.cell a)` hypothesis becomes `∀ a, G a.region → A …`. Today's frames are `G := fun _ => True` with the maximal envelope.

2. Generic evaluator frame (`EvaluatorFrame.lean`):

   ```lean
   theorem evaluatorFramesIn (hr : r ≠ 0) (away : Away r R A)
       (fresh : ∀ a, G a.region → A (.obj a) ∧ A (.cell a)) (roots : IntrinsicRoots A) (n : Nat) :
       EvaluatorFrames W G n r R A
   ```

   `evaluatorFrames` = `evaluatorFramesIn` at `A := Unprotected r R`, `G := True`.

3. Unreachable observer pivot (`LinkedPivotCheck.lean`):

   ```lean
   structure KeptPivot (ready : State w) (pre crossed : List LinkedUnit) (pivot : LinkedUnit) (A : HeapNode → Prop) : Prop where
     access : Access [] A ready
     away : Away (pivot.id + 1) (fun _ => False) A
     roots : IntrinsicRoots A
     scope : ∀ u ∈ pre ++ crossed, u.id ≠ pivot.id ∧ (∀ i, A (.obj ⟨u.id+1, i⟩) ∧ A (.cell ⟨u.id+1, i⟩)) ∧
       ∀ node ∈ (u.env.capture u.stmt.free).nodes, A node
   ```

   `keptPivot_move`: `PivotLocal` pivot + `KeptPivot` ⇒ `pre ++ crossed ++ [pivot] ++ suffix` and `pre ++ [pivot] ++ crossed ++ suffix` have the same successful final states (via `runUnits_pivot_normal`, already generic in `allowed`, with `G := (· ∈ window regions)`). `keptAgree`: with `completionChecked`, the same uncaught exceptions (`checkedReads_throw` generalized from `Outside q` to `A`: `isolated_rows`, `isolated_throw`, `view_put` take the envelope).

   `CheckedPivot` becomes `KeptPivot` at `A := Outside r`.

## Check

- `ready` is fixed for a whole schedule. Build the outgoing edge index (`Std.HashMap HeapNode (Array HeapNode)`, or row-indexed arrays) once per `checkLinkedSchedules`, lazily, only on the first refusal of `pivotFrameOk`.
- Per refused pivot: BFS from roots, abort on the first node in region `r`, giving the refusal with the path (root → … → region `r`), so the next refusal names who can reach it.
- Trust: the BFS only proposes `A`; soundness is `accessOk ready [] allowed` (existing `accessOk_iff`) plus `unitEnvOk`-style capture and region checks. No BFS correctness proof.
- Replaces the `observerRegions`/`observerClosure?` fallback in `checkMove`; also for `checkRows?` and the reading-pivot path (`CheckedReads`) in a follow-up.

## Size and cost

- Refactor (1): 17 frame files, ~330 `ReachFrame` mentions, ~26 `outside` hypotheses; mechanical.
- (2): ~60 lines. (3) + check: ~250 lines. Fixtures: 2 Node tests.
- Runtime: one edge index build O(heap), per fallback pivot O(reachable). `accessOk` scans every row; restrict to `K` rows plus `N` if profiling shows it.

## Fixtures

- Accept: allocating declaration moved while a later module's hoisted function reads it; identical Node output.
- Refuse: a crossed unit calls that hoisted function.

## Open

- pr-shepherd's observer-row dump for 2097: confirm the observer is the `main.js` component, not region 0.
