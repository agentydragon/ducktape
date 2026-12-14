module

public import EsmSplit.Bundle
public import EsmSplit.ModuleOrder

@[expose] public section

/-!
# The split program, and when it is valid

A `ModuleAssignment` says which statements go to which module. A `ModulePlan` is the split program:
for each module, the statements it holds (ids into the bundle), its `import` declarations
in source order, and its `export` list. These imports and exports are the glue between the modules.
The bundle's own `export` statements are statements like any other, and keep their names
(`UnitSummary.exports`). The splitter uses these statement IDs to select ESTree nodes for each output module.

`Valid B S P` is a conjunction of decidable checks (`Fast.lean` decides them).
`Correct.lean` proves what it implies
for *every* bundle, spec and plan.
-/

namespace EsmSplit

/-! ## ModuleAssignment: what the user writes -/

inductive UnitRef
  /-- the statement that declares this name -/
  | name (u : Name)
  /-- the statement at this position in the bundle (for statements that declare nothing) -/
  | stmt (i : Nat)
  deriving Repr

structure ModuleAssignment where
  entry : ModName
  modules : List (ModName × List UnitRef)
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

def UnitRef.claims (B : Bundle) (i : Nat) : UnitRef → Bool
  | .name u => (B.stmt i).defs.contains u
  | .stmt k => k == i

/-- Modules whose unit refs pick statement `i`. A faithful spec has exactly one. -/
def ModuleAssignment.claimants (S : ModuleAssignment) (B : Bundle) (i : Nat) : List ModName :=
  (S.modules.filter fun (_, sels) => sels.any (·.claims B i)).map (·.1)

/-! ## ModulePlan: the split program -/

structure Module where
  name : ModName
  /-- statement ids, in the order they appear in the module body -/
  stmts : List Nat
  /-- one `import { names } from "./src"` per entry, in source order; no names = `import "./src"`.
  A name is a top-level binding of `src`, under the name it has there and in the bundle. -/
  imports : List (ModName × List Name)
  /-- glue exports, `export { local as public }` each: (public name, local name) -/
  exports : List (Name × Name)
  deriving Repr

structure ModulePlan where
  entry : ModName
  mods : List Module
  deriving Repr

def ModulePlan.find (P : ModulePlan) (m : ModName) : Option Module :=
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

def Module.declares (B : Bundle) (m : Module) (u : Name) : Bool :=
  m.stmts.any fun i => (B.stmt i).defs.contains u

/-- What the `export` statements among a module's statements publish. -/
def Module.publishedFrom (arr : Array UnitSummary) (m : Module) : List (Name × Option Name) :=
  m.stmts.flatMap fun i => (arr.getD i default).exports

def Module.published (B : Bundle) (m : Module) : List (Name × Option Name) :=
  m.publishedFrom B.toArray

/-- Every name the module exports: by its own `export` statements, then by its glue. -/
def Module.publicNames (B : Bundle) (m : Module) : List Name :=
  (m.published B).map (·.1) ++ m.exports.map (·.1)

/-- The public name and local binding for each export backed by a binding. -/
def localExports (published : List (Name × Option Name)) : List (Name × Name) :=
  published.filterMap fun (pub, loc) => loc.map (pub, ·)

def Module.namedExportsFrom (arr : Array UnitSummary) (m : Module) : List (Name × Name) :=
  m.exports ++ localExports (m.publishedFrom arr)

def Module.namedExports (B : Bundle) (m : Module) : List (Name × Name) :=
  m.namedExportsFrom B.toArray

/-- The module publishes its binding `u`, possibly under another name. -/
def Module.exportsLocal (B : Bundle) (m : Module) (u : Name) : Bool :=
  (m.namedExports B).any (·.2 == u)

/-- The public name an importer asks for. Multiple exports of one binding use the first. -/
def exportNameFor (exports : List (Name × Name)) (u : Name) : Name :=
  ((exports.find? (·.2 == u)).map (·.1)).getD u

def ModulePlan.namedExports (B : Bundle) (P : ModulePlan) (src : ModName) : List (Name × Name) :=
  ((P.find src).map (·.namedExports B)).getD []

def ModulePlan.exportsName (B : Bundle) (P : ModulePlan) (src : ModName) (u : Name) : Bool :=
  (P.find src).any (·.exportsLocal B u)

def ModulePlan.declaresIn (B : Bundle) (P : ModulePlan) (src : ModName) (u : Name) : Bool :=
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
def ModulePlan.declaredIn (B : Bundle) (P : ModulePlan) (u : Name) : Binding :=
  match P.mods.find? (·.declares B u) with
  | some m => .declared m.name
  | none => .global

/-- What `u` means inside module `m`: its own declaration; else the `import` that names it,
provided that module exports a declaration of it; else a global. -/
def ModulePlan.resolve (B : Bundle) (P : ModulePlan) (m : Module) (u : Name) : Binding :=
  if m.declares B u then .declared m.name
  else
    match m.imports.find? (·.2.contains u) with
    | none => .global
    | some (src, _) =>
      if P.declaresIn B src u && P.exportsName B src u then .declared src else .unbound

/-! ## The checks -/

/-- The plan puts every statement where the spec says, in the modules the spec names. -/
def Faithful (B : Bundle) (S : ModuleAssignment) (P : ModulePlan) : Prop :=
  P.entry = S.entry ∧
    P.mods.map (·.name) = S.modules.map (·.1) ∧
    (P.mods.map (·.name)).Nodup ∧
    (∀ i ∈ List.range B.length, (S.claimants B i).length = 1) ∧
    (∀ m ∈ P.mods, ∀ i ∈ List.range B.length, i ∈ m.stmts ↔ S.claimants B i = [m.name]) ∧
    (∀ m ∈ P.mods, ∀ i ∈ m.stmts, i < B.length) ∧
    (∀ ms ∈ S.modules, ∀ sel ∈ ms.2, ∃ i ∈ List.range B.length, sel.claims B i = true)

/-- Every `import` names real exports of a real other module, each a binding that module declares; no name is bound
twice in a module; every glue `export` names a local declaration. With `ExportsUnique`, an ES engine would link these
files without error. (An `export` statement may publish a name its module imports; importing it from there is not
allowed, so that every import leads to the statement that declares the name in one step.) -/
def Linkable (B : Bundle) (P : ModulePlan) : Prop :=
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
def ExportsUnique (B : Bundle) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods, (m.publicNames B).Nodup

/-- Every name a statement mentions means, in its new module, the same declaration as in the bundle. -/
def Hygienic (B : Bundle) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods,
    ∀ i ∈ m.stmts, ∀ u ∈ (B.stmt i).eager ++ (B.stmt i).lazy, P.resolve B m u = P.declaredIn B u

/-- Code that assigns a name sits in the module that declares it. ES imports are read-only:
assigning one throws a `TypeError`. (What a call to such code changes is `writes`, and is ordered by `conflict`.) -/
def AssignsHome (B : Bundle) (P : ModulePlan) : Prop :=
  ∀ m ∈ P.mods, ∀ i ∈ m.stmts, ∀ u ∈ (B.stmt i).assigns, m.declares B u = true

instance (B : Bundle) (P : ModulePlan) : Decidable (AssignsHome B P) := by
  unfold AssignsHome; infer_instance

/-- The split program runs each bundle statement exactly once. -/
def Permutes (B : Bundle) (P : ModulePlan) : Prop :=
  P.execOrder.Nodup ∧
    (∀ x ∈ P.execOrder, x < B.length) ∧ (∀ x ∈ List.range B.length, x ∈ P.execOrder)

/-- In the order the split program runs them, conflicting statements keep their bundle order. -/
def OrderOk (B : Bundle) (P : ModulePlan) : Prop :=
  P.execOrder.Pairwise fun a b => a < b ∨ B.conflict a b = false

/-- An inverted conflict in the executable check's bundle order witnesses rejection.
This does not say that the conflicting JavaScript statements actually fail to commute. -/
theorem inverted_conflict_rejected (B : Bundle) (P : ModulePlan) (earlier later : Nat)
    (horder : earlier < later) (hpositions : [later, earlier].Sublist P.execOrder)
    (hconflict : Bundle.conflictT B.toArray B.readsTab earlier later = true) : ¬OrderOk B P := by
  intro hok
  have hrel : later < earlier ∨ B.conflict later earlier = false := by
    exact (List.pairwise_cons.mp (hok.sublist hpositions)).1 earlier (by simp)
  have hc : B.conflict later earlier = true := by
    rw [Bundle.conflict_symm, ← Bundle.conflictT_eq]
    exact hconflict
  rcases hrel with hlt | hfalse
  · omega
  · rw [hc] at hfalse
    contradiction

/-- Placement, lexical scope and coverage with a caller-specified scheduling
obligation. The ordinary planner uses its conservative conflict ordering. -/
def ValidWithOrder (B : Bundle) (S : ModuleAssignment) (P : ModulePlan) (order : Prop) : Prop :=
  UniqueDefs B ∧
    ReadsClosed B ∧
    Faithful B S P ∧
    Linkable B P ∧ ExportsUnique B P ∧ Hygienic B P ∧ AssignsHome B P ∧ Permutes B P ∧ order

abbrev Valid (B : Bundle) (S : ModuleAssignment) (P : ModulePlan) : Prop :=
  ValidWithOrder B S P (OrderOk B P)

end EsmSplit

end
