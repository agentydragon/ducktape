module

public import SplitPlan.Bundle
public import SplitPlan.ModuleOrder

@[expose] public section

/-!
# The split program, and when it is valid

A `ModuleAssignment` says which statements go to which module. A `ModulePlan` is the split program:
for each module, the statements it holds (ids into the bundle), its `import` declarations
in source order, and its `export` list. These imports and exports are the glue between the modules.
The bundle's own `export` statements are statements like any other, and keep their names
(`UnitSummary.exports`). The splitter uses these statement IDs to select ESTree nodes for each output module.

`Valid B S P` is a conjunction of decidable checks (`Planner.lean` decides them).
`Correct.lean` proves what it implies
for *every* bundle, spec and plan.
-/

namespace SplitPlan

/-! ## ModuleAssignment: what the user writes -/

structure ModuleAssignment where
  entry : ModName
  /-- Each module with the bundle positions of the units it holds. -/
  modules : List (ModName × List Nat)
  /-- Import priority. When given, the entry imports every other module in this order and
  every module orders its imports by it. When empty, imports follow where each module's code
  first appeared in the bundle. -/
  order : List ModName := []
  /-- The modules run in exactly this order, the entry last: in `order` when it is given, else in the order of their
  first statements. `mkPlan` then adds the imports that make ES evaluation follow it (`Split.nest`). -/
  sequential : Bool := false
  /-- Allow entry body units to live behind the public entry when glue would expose private cells. -/
  privateEntryBody : Bool := false
  deriving Repr

/-- Modules that list statement `i`. A faithful spec has exactly one. -/
def ModuleAssignment.claimants (S : ModuleAssignment) (i : Nat) : List ModName :=
  (S.modules.filter fun (_, ids) => ids.contains i).map (·.1)

/-! ## ModulePlan: the split program -/

structure PlannedModule where
  name : ModName
  /-- statement ids, in the order they appear in the module body -/
  stmts : List Nat
  /-- one `import { names } from "./src"` per entry, in source order; no names = `import "./src"`.
  A name is a top-level binding of `src`, under the name it has there and in the bundle. -/
  imports : List (ModName × List Name)
  /-- glue exports, `export { local as public }` each: (public name, local name) -/
  exports : List (Name × Name)
  /-- Public bindings retained by a file's entry independently of statement ownership.
  Unlike glue exports these may name imports from a moved declaration. -/
  entryExports : List (Name × Name) := []
  deriving Repr

structure ModulePlan where
  entry : ModName
  mods : List PlannedModule
  deriving Repr

def ModulePlan.find (P : ModulePlan) (m : ModName) : Option PlannedModule :=
  P.mods.find? (·.name == m)

def ModulePlan.visit (P : ModulePlan) :
    Nat → ModName → List ModName × List ModName → List ModName × List ModName :=
  visitImports fun m => ((P.find m).map fun md => md.imports.map (·.1)).getD []

def ModulePlan.evalOrder (P : ModulePlan) : List ModName :=
  (P.visit (P.mods.length + 1) P.entry ([], [])).2

/-- The order in which the split program runs bundle statements. -/
def ModulePlan.execOrder (P : ModulePlan) : List Nat :=
  P.evalOrder.flatMap fun m => ((P.find m).map (·.stmts)).getD []

/-! ## Name resolution through imports -/

def PlannedModule.declares (B : UnitSummaries) (m : PlannedModule) (u : Name) : Bool :=
  m.stmts.any fun i => (B.stmt i).defs.contains u

/-- Original exports, whether represented by source statements or held at the file entry. -/
def PlannedModule.publishedFrom (arr : Array UnitSummary) (m : PlannedModule) : List (Name × Option Name) :=
  (m.stmts.flatMap fun i => (arr.getD i default).exports) ++
    m.entryExports.map fun (pub, loc) => (pub, some loc)

def PlannedModule.published (B : UnitSummaries) (m : PlannedModule) : List (Name × Option Name) :=
  m.publishedFrom B.toArray

/-- Every name the module exports: by its own `export` statements, then by its glue. -/
def PlannedModule.publicNames (B : UnitSummaries) (m : PlannedModule) : List Name :=
  (m.published B).map (·.1) ++ m.exports.map (·.1)

/-- The public name and local binding for each export backed by a binding. -/
def localExports (published : List (Name × Option Name)) : List (Name × Name) :=
  published.filterMap fun (pub, loc) => loc.map (pub, ·)

def PlannedModule.namedExportsFrom (arr : Array UnitSummary) (m : PlannedModule) : List (Name × Name) :=
  m.exports ++ localExports (m.publishedFrom arr)

def PlannedModule.namedExports (B : UnitSummaries) (m : PlannedModule) : List (Name × Name) :=
  m.namedExportsFrom B.toArray

/-- The module publishes its binding `u`, possibly under another name. -/
def PlannedModule.exportsLocal (B : UnitSummaries) (m : PlannedModule) (u : Name) : Bool :=
  (m.namedExports B).any (·.2 == u)

/-- The public name an importer asks for. Multiple exports of one binding use the first. -/
def exportNameFor (exports : List (Name × Name)) (u : Name) : Name :=
  ((exports.find? (·.2 == u)).map (·.1)).getD u

def ModulePlan.namedExports (B : UnitSummaries) (P : ModulePlan) (src : ModName) : List (Name × Name) :=
  ((P.find src).map (·.namedExports B)).getD []

def ModulePlan.exportsName (B : UnitSummaries) (P : ModulePlan) (src : ModName) (u : Name) : Bool :=
  (P.find src).any (·.exportsLocal B u)

def ModulePlan.declaresIn (B : UnitSummaries) (P : ModulePlan) (src : ModName) (u : Name) : Bool :=
  (P.find src).any (·.declares B u)

inductive Binding
  /-- the declaration of the name in this module -/
  | declared (m : ModName)
  /-- not declared anywhere in the program: a global such as `console` -/
  | global
  /-- an import that does not lead to a declaration -/
  | unbound
  deriving DecidableEq, Repr

/-- What the bundle's single scope means by `u`. -/
def ModulePlan.declaredIn (B : UnitSummaries) (P : ModulePlan) (u : Name) : Binding :=
  match P.mods.find? (·.declares B u) with
  | some m => .declared m.name
  | none => .global

/-- What `u` means inside module `m`: its own declaration; else the `import` that names it,
provided that module exports a declaration of it; else a global. -/
def ModulePlan.resolve (B : UnitSummaries) (P : ModulePlan) (m : PlannedModule) (u : Name) : Binding :=
  if m.declares B u then .declared m.name
  else
    match m.imports.find? (·.2.contains u) with
    | none => .global
    | some (src, _) =>
      if P.declaresIn B src u && P.exportsName B src u then .declared src else .unbound

/-! ## The checks -/

/-- The plan puts every statement where the spec says, in the modules the spec names. -/
def Faithful (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) : Prop :=
  P.entry = S.entry ∧
    P.mods.map (·.name) = S.modules.map (·.1) ∧
    (P.mods.map (·.name)).Nodup ∧
    (∀ i ∈ List.range B.length, (S.claimants i).length = 1) ∧
    (∀ m ∈ P.mods, ∀ i ∈ List.range B.length, i ∈ m.stmts ↔ S.claimants i = [m.name]) ∧
    (∀ m ∈ P.mods, ∀ i ∈ m.stmts, i < B.length) ∧
    (∀ ms ∈ S.modules, ∀ i ∈ ms.2, i < B.length)

/-- Every `import` names real exports of a real other module, each a binding that module declares; no name is bound
twice in a module; every glue `export` names a local declaration. With `ExportsUnique`, an ES engine would link these
files without error. (An `export` statement may publish a name its module imports; importing it from there is not
allowed, so that every import leads to the statement that declares the name in one step.) -/
def Linkable (B : UnitSummaries) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods,
    (∀ e ∈ m.imports,
        e.1 ≠ m.name ∧
          (P.find e.1).isSome = true ∧
          ∀ u ∈ e.2, P.declaresIn B e.1 u = true ∧ P.exportsName B e.1 u = true) ∧
      (m.imports.map (·.1)).Nodup ∧
      (m.imports.flatMap (·.2)).Nodup ∧
      (∀ e ∈ m.imports, ∀ u ∈ e.2, m.declares B u = false) ∧
      (∀ e ∈ m.exports, m.declares B e.2 = true)

/-- No module exports a name twice: its own `export` statements and its glue publish different names.
(`export { X as u }` next to a glue export of a local `u` would be a duplicate export, or one name for two bindings.) -/
def ExportsUnique (B : UnitSummaries) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods, (m.publicNames B).Nodup

/-- Statements and the entry's public bindings still refer to the original declarations. -/
def Hygienic (B : UnitSummaries) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods,
    (∀ i ∈ m.stmts, ∀ u ∈ (B.stmt i).eager ++ (B.stmt i).lazy, P.resolve B m u = P.declaredIn B u) ∧
    (∀ e ∈ m.entryExports, P.resolve B m e.2 = P.declaredIn B e.2)

/-- Code that assigns a name sits in the module that declares it. ES imports are read-only:
assigning one throws a `TypeError`. (What a call to such code changes is `writes`, and is ordered by `conflict`.) -/
def AssignsHome (B : UnitSummaries) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods, ∀ i ∈ m.stmts, ∀ u ∈ (B.stmt i).assigns, m.declares B u = true

instance (B : UnitSummaries) (P : ModulePlan) : Decidable (AssignsHome B P) := by
  unfold AssignsHome; infer_instance

/-- The split program runs each bundle statement exactly once. -/
def Permutes (B : UnitSummaries) (P : ModulePlan) : Prop :=
  P.execOrder.Nodup ∧
    (∀ x ∈ P.execOrder, x < B.length) ∧ (∀ x ∈ List.range B.length, x ∈ P.execOrder)

/-- In the order the split program runs them, conflicting statements keep their bundle order. -/
def OrderOk (B : UnitSummaries) (P : ModulePlan) : Prop :=
  P.execOrder.Pairwise fun a b => a < b ∨ B.conflict a b = false

/-- An inverted conflict in the executable check's bundle order witnesses rejection.
This does not say that the conflicting JavaScript statements actually fail to commute. -/
theorem inverted_conflict_rejected (B : UnitSummaries) (P : ModulePlan) (earlier later : Nat)
    (horder : earlier < later) (hpositions : [later, earlier].Sublist P.execOrder)
    (hconflict : UnitSummaries.conflictT B.toArray B.readsTab earlier later = true) : ¬OrderOk B P := by
  intro hok
  have hrel : later < earlier ∨ B.conflict later earlier = false := by
    exact (List.pairwise_cons.mp (hok.sublist hpositions)).1 earlier (by simp)
  have hc : B.conflict later earlier = true := by
    rw [UnitSummaries.conflict_symm, ← UnitSummaries.conflictT_eq]
    exact hconflict
  rcases hrel with hlt | hfalse
  · omega
  · rw [hc] at hfalse
    contradiction

/-- Placement, lexical scope and coverage with a caller-specified scheduling
obligation. The ordinary planner uses its conservative conflict ordering. -/
def ValidWithOrder (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) (order : Prop) : Prop :=
  UniqueDefs B ∧
    ReadsClosed B ∧
    Faithful B S P ∧
    Linkable B P ∧ ExportsUnique B P ∧ Hygienic B P ∧ AssignsHome B P ∧ Permutes B P ∧ order

abbrev Valid (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) : Prop :=
  ValidWithOrder B S P (OrderOk B P)

end SplitPlan

end
