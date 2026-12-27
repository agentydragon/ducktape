module

public import CoreJS.Syntax.Basic
public import SplitPlan.Plan

@[expose] public section

namespace CoreJS

/-- A module of a plan as a module of the model. -/
def moduleOf (ss : List Stmt) (B : SplitPlan.UnitSummaries) (P : SplitPlan.ModulePlan) (m : SplitPlan.PlannedModule) :
    Module
    where
  name := m.name
  imports :=
    m.imports.map fun (source, names) =>
      let exports := P.namedExports B source
      { source, names := names.map fun u =>
          { imported := SplitPlan.exportNameFor exports u, localName := u } }
  body := m.stmts.filterMap fun i => (ss[i]?).map (i, ·)
  exports := m.namedExports B

/-- Look up an executable statement by its original source identity. A missing
row is metadata (or an unsupported source unit) and contributes no CoreJS
statement. Unlike `moduleOf`, this does not treat a compact row index as an
original source identity. -/
def indexedNumbered (lookup : Nat → Option Stmt) (id : Nat) : Option (Nat × Stmt) :=
  (lookup id).map fun stmt => (id, stmt)

/-- Share the file's summary array across modules and their import edges.
The caller supplies a lookup for executable rows, which can have gaps. -/
def moduleOfIndexed (lookup : Nat → Option Stmt) (summaries : Array SplitPlan.UnitSummary)
    (P : SplitPlan.ModulePlan) (m : SplitPlan.PlannedModule) : Module where
  name := m.name
  imports :=
    m.imports.map fun (sourceName, names) =>
      let exports := ((P.find sourceName).map (·.namedExportsFrom summaries)).getD []
      { source := sourceName, names := names.map fun u =>
          { imported := SplitPlan.exportNameFor exports u, localName := u } }
  body := m.stmts.filterMap (indexedNumbered lookup)
  exports := m.namedExportsFrom summaries

/-- For any executable row lookup, the indexed module uses exactly the
original model's imports and exports, including public aliases. -/
theorem moduleOfIndexed_eq (lookup : Nat → Option Stmt) (B : SplitPlan.UnitSummaries)
    (P : SplitPlan.ModulePlan) (m : SplitPlan.PlannedModule) :
    moduleOfIndexed lookup B.toArray P m =
      { moduleOf [] B P m with body := m.stmts.filterMap fun i => (lookup i).map (i, ·) } := rfl

/-- The split of the bundle `ss` by the plan `P`. `B` has the footprints; of them only what the `export` statements
publish is used. -/
def splitProgram (ss : List Stmt) (B : SplitPlan.UnitSummaries) (P : SplitPlan.ModulePlan) : Program where
  entry := P.entry
  modules := P.mods.map (moduleOf ss B P)

/-- The source-ID-aware version of `splitProgram`, for frontends whose
executable units keep source ordinals with holes for non-executable metadata.
The original dense constructor remains the compatibility path for lists whose
IDs start at zero and are consecutive. -/
def splitProgramIndexed (source : List (Nat × Stmt)) (B : SplitPlan.UnitSummaries) (P : SplitPlan.ModulePlan) :
    Program
    where
  entry := P.entry
  modules := P.mods.map (moduleOfIndexed (fun i => source.lookup i) B.toArray P)

end CoreJS

end
