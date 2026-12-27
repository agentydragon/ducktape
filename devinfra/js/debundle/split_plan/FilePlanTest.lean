module

import SplitPlan.FilePlan
import SplitPlan.Planner

public section

open SplitPlan

def main : IO Unit := do
  let moved : Array UnitSummary := #[{ src := "let x = 1;", defs := ["x"] }]
  let spec : ModuleAssignment :=
    { entry := "entry.mjs", modules := [("entry.mjs", []), ("provider.mjs", [0])] }
  let aliases := [{ publicName := "first", localName := "x" }, { publicName := "second", localName := "x" }]
  for exports in [[], aliases] do
    let plan := planFile moved exports spec
    let some entry := plan.find spec.entry | throw (IO.userError "missing entry")
    let some provider := plan.find "provider.mjs" | throw (IO.userError "missing provider")
    unless entry.stmts.isEmpty && provider.stmts == [0] do
      throw (IO.userError "file plan changed authored statement ownership")
    unless plan.execOrder == (if exports.isEmpty then [] else [0]) do
      throw (IO.userError "file plan inferred an import for an unreferenced provider")
    let expectedImports := if exports.isEmpty then [] else [("provider.mjs", ["x"])]
    unless entry.namedExportsFrom moved == exports && entry.imports == expectedImports do
      throw (IO.userError "an export-only dependency changed the entry's aliases or imports")
    unless exports.isEmpty do
      let broken := { plan with mods := plan.mods.map fun m => { m with imports := [] } }
      if decide (Hygienic moved.toList broken) then
        throw (IO.userError "a missing export-only dependency passed resolution")

  -- The entry reads y before exporting x as z. The provider needs the entry's
  -- local z, which must be exported under a different, unoccupied name.
  let rows : Array UnitSummary := #[
    { src := "const x = () => z, y = 1;", defs := ["x", "y"], lazy := ["z"] },
    { src := "const z = y;", defs := ["z"], eager := ["y"] }]
  let plan := planFile rows [{ publicName := "z", localName := "x" }]
    { spec with modules := [("entry.mjs", [1]), ("provider.mjs", [0])] }
  let some entry := plan.find spec.entry | throw (IO.userError "missing entry")
  unless entry.imports == [("provider.mjs", ["y", "x"])] &&
      entry.namedExportsFrom rows == [{ publicName := "z$1", localName := "z" },
        { publicName := "z", localName := "x" }] do
    throw (IO.userError "body reference order or public alias reservation changed")

end
