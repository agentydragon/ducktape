# Stable member reads (`An = Ae.Excalifont`)

Goal: move a declaration whose initializer reads `o.k` (`o` a binding initialized to an allocation-only record literal) ahead of units it follows. Blocks Excalidraw `constants` (`DEFAULT_FONT_FAMILY = FONT_FAMILY.Excalifont`, minified `An=Ae.Excalifont`). Real proofs only: no `sorry`, axioms or new trusted premises.

Paths are relative to `devinfra/js/debundle/lean/`.

## Where it stops today

- Excalidraw `operations_resolved_selected --host-profile browser-page` at `lean-computed-keys` (#22018) head (bbr `2f2d7f0e-e8ad-4c22-a7cc-5d554646b90e`): `constants` (82 units) refused with `unit 2044 may throw ahead of units it follows in the source`. Unit 2044 is `An=Ae.Excalifont`. Without a host profile (bbr `ebf91873-6598-43aa-810e-6ffa61002da3`) the same filter stops earlier, at unit 2027 (a `navigator`/`window` read).
- The refusal comes from `throwingAdvance?` ([`Hoisted.lean`](../../../EsmSplit/Approaches/Operations/Hoisted.lean)). It runs before `checkLinkedSchedules` and admits only `quietAhead`, `allocs` and `pureInitializer?` units, so a member read never reaches the proof.

## The invariant already exists

[`PrefixProjection.lean`](../../../EsmSplit/CoreJS/PrefixProjection.lean) is the heap invariant plus frame lemma, applied to whole linked unit lists:

- **Invariant** `Holds p s`: each fact `(c, .numbers fs)` says cell `c` holds `.obj a`, `s.objAt a = some o`, and `o.props.lookup (.str k) = some (.data (.num x) true true true)` for every `(k, x) ∈ fs`.
- **Established** by a record declaration `.decl _ x (.obj ps)` with `ps = fs.map numericField`, distinct keys (`RecordOrigin.numericRecord_origin`).
- **Frame**: allocation-only units keep it (`allocOnly_extends` → `Extends.objs/cells`, `Shape.transport`). Any other unit forgets every fact (`empty`).
- **Read**: `.get (.var x) (.str k)` with a fact → stand-in `.seq .undef (.num x)`, equal at every fuel (`getProp_ownData`, own data property, so no prototype walk or getter). The stand-in is pure (`pureInitializer?`, [`LinkedPivotCheck.lean`](../../../EsmSplit/CoreJS/LinkedPivotCheck.lean)), so the ordinary local-pivot proof moves it.
- **Plugged in** at `checkLinkedSchedules` ([`LinkedPivotCertificate.lean`](../../../EsmSplit/CoreJS/LinkedPivotCertificate.lean)): when `checkRuns` refuses and the source holds such a read, both unit lists are projected (`prepareExact`, exact `runUnits` equality for every world and fuel) and `checkRuns` runs on the projections. Normal completion and `ThrowsAt` carry over through `RunsAgree.of_runs`.

`FONT_FAMILY` is all-numeric with distinct keys, and the units between it and `An` in both orders (2038–2043: `bi={[ui]:100,[pn]:1e3}`, `Z0=e=>{…case Ae.Excalifont:…}`, `ta`/`We` literal records, `kl=1`, `Si=20`; all `var` declarators of one statement) are allocation-only, so the fact should survive. Unverified until step 1 runs.

**Rejected: a per-move stable-read pivot** (OwnData through `CheckedRegion` of the read binding's region, the shape of `prefix_key`). `checkRegion` requires every pre unit to be isolated from that region or its owner. `Z0` (2039, `getFontFamilyFallbacks`, `case Ae.Excalifont:`) sits between `Ae` and `An` and captures `Ae`'s cell, so the pivot would still be refused. Projection crosses `Z0` through `Extends` without any region condition.

## (a) Invariant and lemmas

Step 2 generalizes `.numbers` to primitive literal fields; steps 3–4 reuse it.

```lean
-- RecordOrigin.lean
def Expr.primitive? : Expr → Option Val  -- .undef .null .bool .num .str

/-- Static distinct keys; values allocation-only; facts for literal-valued keys. -/
theorem literalRecord_origin (fs : List (String × Expr)) (fresh : (fs.map Prod.fst).Nodup)
    (allocs : ∀ f ∈ fs, f.2.allocOnly = true) {s t : State W}
    (run : evalExpr n env (.obj (fs.map property)) s = .ok v t) :
    ∃ a o, v = .obj a ∧ a.region = s.region ∧ t.objAt a = some o ∧
      ∀ k e x, fs.lookup k = some e → e.primitive? = some x →
        o.props.lookup (.str k) = some (.data x true true true)

-- PrefixProjection.lean
| fields (fs : List (String × Val))   -- replaces `numbers`; Holds as above with `x`
def padded (e : Expr) : Expr := .seq .undef e   -- costs two evaluator steps, like `o.k`

private theorem read_padded (h : Holds p s) (lk : env.vars.lookup o = some c)
    (fact : p.entries.lookup c = some (.fields fs)) (field : fs.lookup k = some x)
    (lit : e.primitive? = some x) (n : Nat) :
    evalExpr n env (.get (.var o) (.str (.text k))) s = evalExpr n env (padded e) s

-- LinkedPivotCheck.lean: `pureInitializer?` admits `padded e` for any `e.primitive?`.

-- LinkedPivotInit.lean (step 4): an isolated unit keeps the whole region,
-- `isolated_cellAt` becomes a corollary.
theorem isolated_region {q n : Nat} (hq : q ≠ 0) {u : LinkedUnit} (safe : IsolatedUnit q u)
    {s t : State w} {f : Flow} (access : Access [] (Outside q) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) :
    t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]?

-- PrefixProjection.lean (step 4)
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

Step-4 `step` for a unit the projection does not recognize: keep the facts of each closed region `q` the unit is isolated from (`unitEnvOk`, capture nodes outside `q`; proof `isolated_region` + `isolated_access`), forget the rest. A recognized unit keeps `q` closed if isolated from it (`isolated_access`) or if it owns `q` (`OwnsRegion.access`); otherwise `q` leaves `closed` but its facts stay (`Extends`). Candidate regions: declaring regions of record facts, checked once on the probe state (`accessOk ready [] (outsideRegion q)`, `Access.linkState`).

## (b) What it plugs into

- `throwingAdvance?`: pre-filter only; soundness stays with the linked proof.
- `PrefixProjection.prepareExact` → `checkLinkedSchedules` fallback → `checkRuns` → `checkMove` → `checkedLocal?`/`pureInitializer?` + `pivotAgree` (`completionChecked` via `pureInitializer?`).
- `RecordOrigin.numericRecord_origin`, `ClassParents.getProp_ownData`, `allocOnly_extends`.
- Step 4 reuses `IsolatedUnit`, `unitEnvOk`, `isolatedFrame`/`evaluatorFrames`, `isolated_access`, `OwnsRegion.access` (`LinkedPivotReads.lean`, `LinkedPivotCheck.lean`).

## (c) Fragment

Admitted:

- Initializer `o.k`: `.get (.var o) (.str (.text k))`, non-computed string key.
- `o`'s declarer: `.decl _ o (.obj ps)` with every key a static string (`.str (.text _)`), keys distinct, values allocation-only; a fact for `k` only when its value is a primitive literal (step 1: all values numbers).
- Steps 1–3: every unit between the declarer and the read in **each** order is allocation-only (`Extends`) or a recognized projection step. Step 4: or isolated from `o`'s region while that region is closed.
- Step 3: `o.k` as a leaf inside an object or array literal (`DEFAULT_ELEMENT_PROPS = {roughness: ROUGHNESS.artist, …}`), via `padded` admitted by `allocOnly`/`ready`/`total`/`readsNow`.

Refused (fact never made, or forgotten):

- **Writes** `o.k = v`, `o = …`, `delete o.k`, `Object.defineProperty(o, …)`, `Object.freeze(o)`: the unit is not allocation-only; it captures `o`'s cell, so it is not isolated (step 4) and the facts go.
- **Escapes** `f(o)`, `window.x = o`: as writes. An allocation-only escape (`x = {o}`, `Z0 = () => o.k`) keeps facts (`Extends`) but ends closedness, so a later unrecognized unit forgets them.
- **Getters/setters/methods**: `get k(){}` is not `allocOnlyProps`; a method value is not primitive, so no fact for that key.
- **Proxies/exotic objects**: the fact ties the cell to the address the literal allocated; nothing else gets one.
- **`__proto__: x`** lowers to `.proto` (`FromESTree.lean:350`) → not a record. Computed `["__proto__"]`, spreads, other computed keys → no record fact (a computed key may equal `k`).
- **Missing key / prototype lookup** (`o.toString`, `o.hasOwnProperty`): no field → refused; `Object.prototype` is host state.
- `o[k]`, `o?.k`, `o.k.j`, non-primitive field values, reads of bindings declared by non-literal initializers (`COLOR_PALETTE` if its literal calls code).

## (d) Size and PR split

Each PR adds a fixture under `approaches/operations/fixtures/` per [bug reproductions](../../../../docs/bug_reproductions.md), with a negative case for each refusal it touches.

1. **`lean-stable-read-gate`**: `throwingAdvance?` admits `.decl _ _ (.get (.var _) (.str _))` (`Hoisted.lean` ~+8). Fixture `stable_member_read`: `report(); var sizes = {small: 1, large: 2}; var chosen = sizes.large;` moved ahead of `report`; negatives `sizes.large = 3` between, getter record, missing key. README ~+10. ~100 lines total. Acceptance: Excalidraw selected run with `--host-profile browser-page` gets past `An`; record the next refusal. If projection still refuses `An`, find out why and fix it in this PR.
2. **`lean-literal-record-facts`**: `.numbers` → `.fields` (primitive values, mixed allocation-only records), `literalRecord_origin`, `padded` for strings/booleans/null/undefined, `pureInitializer?` and `ExactProjectedSwap.checkClosed` cases. `RecordOrigin.lean` ~+80, `PrefixProjection.lean` ~+60/−30, `LinkedPivotCheck.lean` ~+30. ~250 lines.
3. **`lean-nested-member-reads`**: `padded` in the fragment; `Leaf` with a 2-step cost for `o.k`. `Fragment.lean` ~+15, `Frame.lean` (`allocOnly_keeps`) ~+25, `ReadyInitializer.lean` ~+25, `ReadyCompletion.lean` ~+40, local/frame cases (`decl_local`, `ExpressionFrame`) ~+30, `PrefixProjection.lean` ~+50. ~250 lines. Independent of 2 except for string leaves.
4. **`lean-region-framed-facts`**: the step-4 transport above. `LinkedPivotInit.lean` ~+30, `PrefixProjection.lean` ~+250 (new import of `LinkedPivotReads`/`LinkedPivotCheck`; check for cycles), fixture with an effectful unit between record and read. ~350 lines. Needed for reads across unrecognized units, e.g. `COLOR_PALETTE.black` read from another module.

1 lands first. 2 and 3 can run in parallel after it; 4 after 2.

Other `constants` blockers after `An`, from upstream `constants.ts` (order in the bundle unverified), not in this plan: `MIME_TYPES = {…, ...IMAGE_MIME_TYPES}` (spread), `ALLOWED_PASTE_MIME_TYPES` (`Object.values`, spread), `LIBRARY_DISABLED_TYPES = new Set(…)`, `EXPORT_SOURCE = window.… || window.location.origin`. `constants` does not extract on this plan alone.

## (e) Risks

- **The projection may not fire on Excalidraw.** Any unrecognized unit between `Ae` and `An` in either order forgets the fact. Step 1 measures this first.
- **Fact limit** (`defaultFactLimit = 32`): newer facts evict older ones; a far read refuses. Step 4 may need a larger limit or region-keyed eviction. Measure before changing it.
- **Closedness is fragile**: any reader closure (`Z0`) ends it. Lifting that needs frames over a region _set_ (`Outside Q`), i.e. generalizing `evaluatorFrames` beyond `Unprotected r R`. That is large and not planned.
- **Cost**: step 4 adds a capture check per unit per closed region on both lists, and an `accessOk` per candidate region. Keep the candidate set bounded and profile against the 30 s budget.
- **Fuel**: stand-ins must cost exactly what they replace (`padded`), or `RunsAgree.1` (∀ fuel) fails.
- **Duplicate/computed keys**: `literalRecord_origin` needs distinct static keys. Lifting it needs the last-definition rule (`keyedProps`).
