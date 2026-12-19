module

import Operations.AlignedScalarFixture
import Operations.ArithmeticScan

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

-- Two independent footprints can still expose different stores on abrupt
-- completion. Test both the uninitialized read and initialized but immutable
-- assignment, under the same budget in each order.
private def abrupt (frozen : Bool) : IO Unit := do
  let text := if frozen then
    "const saved = 10; export const area = 6 * 7; const posted = (saved = saved + 1);"
    else "export const area = 6 * 7; const before = saved; const saved = 10;"
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs", [21,4,37], text)])
  let pair ← IO.ofExcept (checkProbePair p p)
  let rows := AlignedScalarRows.sourceRows pair
  let alt := if frozen then [21,37,4] else [4,21,37]
  unless ArithmeticScan.probe rows alt do throw (IO.userError "expected independent addresses")
  let other := alt.map (AlignedScalarRows.row pair)
  let api ← IO.ofExcept (EntryExports.resolve p.entry pair.before.linked)
  let some area := api.lookup "area" | throw (IO.userError "missing product")
  for run in [runUnits 128, Machine.runUnits 128] do
    let .throw (.error kind _) l := run rows pair.before.ready | throw (IO.userError "source did not throw")
    let .throw (.error kind' _) r := run other pair.before.ready | throw (IO.userError "candidate did not throw")
    unless kind == (if frozen then .type else .reference) && kind == kind' &&
        (l.cellAt area).bind (·.value) == some (.num 42) && ((r.cellAt area).bind (·.value)).isNone do
      throw (IO.userError "expected product initialization only in the source's abrupt store")

public def main : IO Unit := do
  abrupt false
  abrupt true
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs", [7,42],
    "function f() {} export const area = 6 * 7;")])
  let pair ← IO.ofExcept (checkProbePair p p)
  let rows := AlignedScalarRows.sourceRows pair
  unless ArithmeticScan.probe rows [7,42] && !ArithmeticScan.probe rows [42,7] do
    throw (IO.userError "unsupported row lost its barrier")
