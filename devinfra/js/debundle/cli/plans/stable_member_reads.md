# Stable member reads

Use [reached reads](../PLAN.md#checker-structure) and their
[field controls](../../checker/Checker/Reached/Test/FieldsTest.lean) for current work.
The projection and recursive evaluator below describe the earlier design.
The [machine migration](https://github.com/agentydragon/ducktape/pull/26909)
removed the recursive evaluator.

## Historical projection design

Goal: move a declaration whose initializer reads `o.k` (`o` bound to an allocation-only record literal) ahead of units it follows, across any unit that cannot reach `o`'s region. Real proofs only: no `sorry`, axioms or new trusted premises.

After a refusal on the original rows, the [linked checker](../../checker/Checker/Schedule.lean) can make one projected comparison. For each order, [receiver preparation](../../EsmSplit/CoreJS/RecordReceiver.lean) collects direct and factory facts at crossing reads. It indexes earlier calls by callee cell and factory uses by receiver cell. A later call cannot justify an earlier read. [Projection](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/PrefixProjection.lean) prepares the rows once per side. Where substitutions disagree, both sides emit the original row.

For a flat, primitive-valued literal, the projection checks a closed region set. It excludes the receiver and all linked regions that can reach it. Hoisted closures outside that set may capture the receiver. Each executing unit must fit inside the set, including its captures and anything already handed to the host.

The projection covers `new` of a global constructor when its arguments can be reduced to allocations and primitive data reads. The global lookup, argument order, and constructor call stay in place. The [Set machine frame](../../EsmSplit/CoreJS/SetConstructorFrame.lean) preserves existing objects and cells, output, region, and host state at every budget after the arguments have been evaluated. A changed adder or iterator can still stop construction. The projection separately needs the promised stable global Set binding and a preservation proof for the actual argument evaluation. [Machine argument frames](../../EsmSplit/CoreJS/Machine/Frame/MachineArgumentFrame.lean) compose ordinary operands and dense arrays under the real continuation. The stable-binding Set rule passes the state left by the final operand to the constructor. The prefix checker still demands a recursive `evalExpr` result, and its cooked arguments compare recursive `evalArgs` runs. These budgets differ: a list containing one String literal succeeds at depth 2 but needs 6 machine steps on an empty stack. Migrate the consuming certificate to the machine before removing `allocOnly_keeps`. See the [removal plan](../PLAN.md#stage-c).

## Remaining region checks

- A linked region may contain both an inaccessible closure and an independent binding that the next unit uses. `checkWindow` in `KeptPivot.lean` has a record-level fallback for moving allocations. The machine proof may also need that precision.
- Calls and constructors with effectful callee or argument expressions need a proof at the state reached after those effects. The global-constructor rule only cooks arguments with an allocation-only replacement.
- Two-hop reads need provenance for the child object as well as the parent. The existing region check retains primitive properties of flat literals. A nested record needs a proof that both objects belong to the region being preserved.

**Rejected: a per-move stable-read pivot** (OwnData through `CheckedRegion` of the read binding's region, the `prefix_key` shape). `checkRegion` requires every pre unit to be isolated from that region or its owner; Excalidraw `Z0` (`getFontFamilyFallbacks`, `case Ae.Excalifont:`) sits between `Ae` and `An` and captures `Ae`'s cell. Projection crosses `Z0` through `Extends` without a region condition.

## Excalidraw `constants` beyond this plan

- **"Already exposes the region of unit 2097"** (`LinkedPivotCheck.checkPivot`): after the projection proves `An=Ae.Excalifont`, the linked pivot check refused `constants` (2026-12-04 runs) because a pointer in the linked state reaches `z8={name:"default",defaultTab:T8}` (`DEFAULT_SIDEBAR`). Nested reads and primitive-field facts left it unchanged. Needs its own investigation.
- Later `constants` declarations, bundle order (`chunk-PN7KOLDJ.js`): `MIME_TYPES` (spread), `ALLOWED_PASTE_MIME_TYPES` (`Object.values`, spread), `EXPORT_SOURCE = window.… || window.location.origin`, `LIBRARY_DISABLED_TYPES = new Set(…)`, `DEFAULT_ELEMENT_PROPS`.
- `DEFAULT_ELEMENT_PROPS` (`Ee`) reads `COLOR_PALETTE.black`/`.transparent` (`q`), whose literal calls code (`gray: gt("gray", pt)`), so `q` gets no fact even with region framing. Needs facts for the primitive fields of a record whose other fields run code.

## Risks

- **Fact lifetime**: the projection tracks one fact per linked cell. A new declaration replaces or invalidates the fact for that cell. Unrelated declarations no longer evict it. A step that may affect other cells still clears the table. Projection can restore a watched receiver only while its frame proof holds.
- **Cost**: measure receiver preparation against the split budget. Keep the [two-record test and its alias-write refusal](../tests/runtime/nested_member_read_test.mjs) in one projected comparison.
- **Fuel**: padding evaluator depth does not preserve machine budgets. In [ProjectionBudgetTest](../../EsmSplitTest/ProjectionBudgetTest.lean) a folded string finishes at four ticks while the original addition exhausts. Prove the crossing on the actual rows.
- **Duplicate/computed keys**: `literalRecord_origin` needs distinct static keys; lifting it needs the last-definition rule (`keyedProps`).
