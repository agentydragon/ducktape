module

public import SplitPlan.Planner

@[expose] public section

/-!
# Binding and export planning (untrusted)

`mkPlan` places statements and derives `import`/`export` glue from the names each module uses.
Import order follows the authored priority, or the first statement in each module when no priority
is given. It does not infer an evaluation schedule. A glue export keeps clear of the names the
module's own `export` statements publish. Nothing here is proved. `Valid B S (mkPlan B S)` is what
is checked.
-/

namespace SplitPlan

/-- Stable-enough insertion sort on a numeric key (structural recursion, so the kernel can run it). -/
def insertBy {α : Type} (key : α → Nat) (x : α) : List α → List α
  | [] => [x]
  | y :: ys => if key x ≤ key y then x :: y :: ys else y :: insertBy key x ys

def sortBy {α : Type} (key : α → Nat) (l : List α) : List α :=
  l.foldr (insertBy key) []

/-- Distinct elements, in order of first occurrence. -/
def dedup {α : Type} [Ord α] (l : List α) : List α :=
  (l.foldl
      (fun (acc : List α × Std.TreeSet α) x =>
        if acc.2.contains x then acc else (x :: acc.1, acc.2.insert x))
      ([], ∅)).1.reverse

/-- The `k`-th other name for `u`. -/
def aliasName (u : Name) (k : Nat) : Name :=
  s!"{u}${k}"

/-- The first of `u$k`, `u$(k+1)`, … that is not taken. `fuel`: more than there are taken names. -/
def freshFrom (u : Name) (taken : NameSet) : Nat → Nat → Name
  | 0, _ => u
  | fuel + 1, k =>
    if taken.contains (aliasName u k) then freshFrom u taken fuel (k + 1) else aliasName u k

/-- A public name for a glue export of `u`: `u`, or the first of `u$1`, `u$2`, … when `u` is taken. -/
def freshName (u : Name) (taken : NameSet) : Name :=
  if taken.contains u then freshFrom u taken (taken.size + 1) 1 else u

/-- Glue exports of the bindings `needed` from a module whose own `export` statements publish `pub`.
A binding they already publish, including under an alias, needs none. -/
def glueExports (pub : List (Name × Option Name)) (needed : List Name) : List ESTree.ExportBinding :=
  let own : NameSet := (localExports pub).foldl (fun acc e => acc.insert e.localName) ∅
  ((needed.filter fun u => !own.contains u).foldl
        (fun (acc : List ESTree.ExportBinding × NameSet) u =>
          let p := freshName u acc.2
          ({ publicName := p, localName := u } :: acc.1, acc.2.insert p))
        ([], pub.foldl (fun acc e => acc.insert e.1) ∅)).1.reverse

/-- For each entry of the spec, its statements that exist in a bundle of `unitCount`, ascending. -/
def ModuleAssignment.picked (S : ModuleAssignment) (unitCount : Nat) : List (ModName × List Nat) :=
  S.modules.map fun (m, ids) =>
    (m, ((ids.filter (· < unitCount)).foldl (·.insert ·) (∅ : Std.TreeSet Nat)).toList)

/-- Attach glue exports using the same summary array as import planning. -/
def attachExports (arr : Array UnitSummary) (imported : Std.TreeMap ModName (List Name))
    (base : List PlannedModule) : List PlannedModule :=
  base.map fun md =>
    { md with exports := glueExports (md.publishedFrom arr) (dedup (imported.getD md.name []).reverse) }

theorem attachExports_eq (B : UnitSummaries) (imported : Std.TreeMap ModName (List Name))
    (base : List PlannedModule) :
    attachExports B.toArray imported base = base.map fun md =>
      { md with exports := glueExports (md.published B) (dedup (imported.getD md.name []).reverse) } := rfl

/-- Attach glue based on the actual named imports. The consumed-name map stays
local to this calculation. -/
def finishPlan (arr : Array UnitSummary) (S : ModuleAssignment) (base : List PlannedModule) :
    ModulePlan :=
  -- a module exports exactly the names other modules import from it
  let imported : Std.TreeMap ModName (List Name) :=
    base.foldl
      (fun acc o =>
        o.imports.foldl (fun acc e => acc.insert e.1 (e.2.reverse ++ acc.getD e.1 [])) acc)
      ∅
  let withExports := attachExports arr imported base
  { entry := S.entry, mods := withExports }

/-- Make every module reachable for planner consumers that do not supply an
authored import list. Declared file layouts do not run this completion step. -/
def addOrphanImports (plan : ModulePlan) (rank : ModName → Nat) : ModulePlan :=
  -- a module nobody imports still has to run: the entry imports it for its effects
  let evalOrder := plan.evalOrder
  let orphans := plan.mods.filter fun md => !evalOrder.contains md.name
  { plan with
    mods := plan.mods.map fun md =>
      if md.name == plan.entry then
        let all := md.imports ++ orphans.map fun o => (o.name, [])
        { md with imports := sortBy (rank ∘ (·.1)) all }
      else md }

/-- Derive name imports and export glue for a placement. -/
def buildPlan (B : UnitSummaries) (S : ModuleAssignment) (entryExports : List ESTree.ExportBinding)
    (complete : ModulePlan → (ModName → Nat) → ModulePlan) :
    ModulePlan :=
  let arr := B.toArray
  let decl := B.declIdx
  let picked := S.picked B.length
  -- a module name means its first entry in the spec
  let stmtsOf : Std.TreeMap ModName (List Nat) := picked.foldr (fun e acc => acc.insert e.1 e.2) ∅
  -- the module that first claims each statement
  let modOf : Std.TreeMap Nat ModName :=
    picked.foldl
      (fun acc e => e.2.foldl (fun acc i => if acc.contains i then acc else acc.insert i e.1) acc) ∅
  let owner (u : Name) : Option Nat := (decl[u]?).bind (·.head?)
  let ordered := !S.order.isEmpty
  let rank (m : ModName) : Nat := if ordered then S.order.idxOf m else (stmtsOf.getD m []).headD 0
  let publicBindings (m : ModName) := if m == S.entry then entryExports else []
  -- what `m` imports for the names it mentions: one entry per module that holds one, by rank
  let named (m : ModName) : List (ModName × List Name) :=
    let bodyUses := (stmtsOf.getD m []).flatMap fun i =>
      let s := arr.getD i default
      s.eager ++ s.lazy
    -- Preserve first use order: body references precede export-only imports.
    let uses := dedup (bodyUses ++ (publicBindings m).map (·.localName))
    let needs : List (ModName × Name) :=
      uses.filterMap fun u => ((owner u).bind fun k => modOf[k]?).filter (· != m) |>.map (·, u)
    let byName : Std.TreeMap ModName (List Name) :=
      needs.foldl (fun acc e => acc.insert e.1 (e.2 :: acc.getD e.1 [])) ∅
    (sortBy rank (dedup (needs.map (·.1)))).map fun src => (src, (byName.getD src []).reverse)
  -- `first` (modules that `m` imports before any other, with the names it takes from them), then the rest of `named m`
  let leading (m : ModName) (first : List ModName) : List (ModName × List Name) :=
    let nm := named m
    first.map (fun o => (o, ((nm.find? (·.1 == o)).map (·.2)).getD [])) ++
      nm.filter fun e => !first.contains e.1
  let imports (m : ModName) : List (ModName × List Name) :=
    -- An authored entry priority controls its import list; this orders imports but does not
    -- recursively construct a schedule for the other modules.
    if ordered && m == S.entry then
      leading m (S.order.filter fun o => o != m && stmtsOf.contains o)
    else named m
  let base : List PlannedModule :=
    S.modules.map fun (m, _) =>
      { name := m, stmts := stmtsOf.getD m [], imports := imports m, exports := [],
        entryExports := publicBindings m }
  complete (finishPlan arr S base) rank

/-- File layouts supply their own side-effect imports. -/
def mkPlanWithImports (B : UnitSummaries) (S : ModuleAssignment) (entryExports : List ESTree.ExportBinding) :
    ModulePlan :=
  buildPlan B S entryExports fun plan _ => plan

/-- Places statements as the spec says, derives glue from the consumed names,
and orders imports by where their source first appeared. -/
def mkPlan (B : UnitSummaries) (S : ModuleAssignment) : ModulePlan :=
  buildPlan B S [] addOrphanImports

end SplitPlan

end
