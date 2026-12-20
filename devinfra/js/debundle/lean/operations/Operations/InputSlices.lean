module

public import Operations.Callable.Promotion
public import Operations.Callable.Receiver
public import EsmSplit.ModulePath

public section

namespace EsmSplit.Approaches.Operations

open CoreJS

namespace InputSliceCheck

abbrev Key := Nat × Nat

private def pathsOK (paths : List String) : Bool :=
  paths.all safeModulePath && decide (paths.map String.toLower).Nodup

/-- The plan has already run parse/push, init and strict applyAll. Also
exclude path aliases, including names that coincide on case folding. -/
def canonical (p : CallableReceiver.Plan) : Bool :=
  pathsOK (p.sources.map Prod.fst) && pathsOK (p.final.checked.program.modules.map (·.name))

/- Deliberately small set of lowering contexts. A missing context can
only lose coverage. Do not enumerate offsets as if they were Func IDs:
arrows, deferred code and folded-away expressions need not have one. -/
mutual
private partial def inFunction (f : Func) : List Key :=
  if f.kind == .normal then f.sourceSite.toList ++ f.body.flatMap inStatement else []

private partial def inExpression : Expr → List Key
  | .func f => inFunction f
  | .arr xs => xs.flatMap inExpression
  -- Method functions have no ordinary sourceSite. Their bodies can
  -- still contain ordinary closures; the property itself is indexed below.
  | .obj props => props.flatMap fun
    | .init (.str _) value => inExpression value
    | .method _ f | .getter _ f | .setter _ f => f.body.flatMap inStatement
    | _ => []
  | .call f args | .new f args => inExpression f ++ args.flatMap inExpression
  | .cond c t e => inExpression c ++ inExpression t ++ inExpression e
  | _ => []

private partial def inStatement : CoreJS.Stmt → List Key
  | .funDecl f => inFunction f
  | .ret e | .decl _ _ e | .expr e => inExpression e
  | .block ss => ss.flatMap inStatement
  | .ite c t e => inExpression c ++ inStatement t ++ inStatement e
  | _ => []
end

/-- Postorder over the same tree that the printer visits. An edit spoils
the complete containing interval, even across several function boundaries.
Reject all dynamic requests in relocated code, including ones that might
happen to retain their spelling. A method also includes its key. -/
private partial def inspect (unit : Nat) (renames : Renames) (moved : Bool)
    (node : ESTree.Node) (clean : Std.HashSet Nat) : Bool × Std.HashSet Nat := Id.run do
  let mut touched := match node with
    | .identifier id => id.binding == some .module && (renames.lookup id.name).isSome
    | .expr (.importCall ..) => moved
    | _ => false
  let mut parts := clean
  for child in node.children do
    let (edit, next) := inspect unit renames moved child parts
    parts := next
    touched := touched || edit
  match node with
  | .stmt (.declaration (.function_ f)) | .expr (.function_ f) =>
    if let some site := f.site then
      if !touched && site.unit == unit && site.ranged && !site.scripted && !f.async && !f.generator then
        parts := parts.insert site.part
  | .property p =>
    if touched && (p.method || p.kind != .init) then
      if let .function_ f := p.value then
        if let some site := f.site then parts := parts.erase site.part
  | _ => pure ()
  return (touched, parts)

private abbrev Owners := Std.HashMap Nat (List (String × CoreJS.Stmt))

private def owners (p : Program) : Owners := Id.run do
  let mut index : Owners := {}
  for m in p.modules do
    for (id, stmt) in m.body do
      index := index.insert id ((m.name, stmt) :: index.getD id [])
  return index

structure Origin (p : CallableReceiver.Plan) (unit : Nat) where
  src : GraphUnitSource
  text : String
  found : p.initial.locateUnitSource (.ofNat unit) = .ok src
  kept : p.final.locateUnit (.ofNat unit) = some (src.module, src.ordinal)
  listed : (src.module, text) ∈ p.sources
  eligible : List Nat

/-- Match a unique executable unit on each side to the original graph
coordinate. All text comes from the raw list indexed by the strict plan. -/
private def resolve (p : CallableReceiver.Plan) (before after : Owners) (unit : Nat) :
    Option (Origin p unit) := do
  let [(source, original)] ← before[unit]? | none
  let [(owner, final)] ← after[unit]? | none
  let keys := inStatement original
  guard (keys == inStatement final && decide keys.Nodup && keys.all (·.1 == unit))
  let ⟨src, h⟩ ← (match found : p.initial.locateUnitSource (.ofNat unit) with
    | .ok src => some (⟨src, found⟩ : {x // p.initial.locateUnitSource (.ofNat unit) = .ok x})
    | .error _ => none)
  guard (src.module == source)
  let .isTrue kept := (inferInstance : Decidable
    (p.final.locateUnit (.ofNat unit) = some (src.module, src.ordinal))) | none
  let [raw] := p.sources.attach.filter (·.val.1 == source) | none
  let text := raw.val.2
  let .isTrue named := (inferInstance : Decidable (raw.val.1 = src.module)) | none
  let [part] := p.final.parts.toList.filter (·.file.name == source) | none
  guard (part.file.source == text && part.modules.any (·.name == owner))
  -- Property rows are text obligations, never invented CoreJS receiver
  -- IDs. The placement check compares this numbered unit with the physical
  -- slot; the raw check numbers the actual reparse independently.
  let sites ← CallableSource.sites? unit src.node.item
  let (_, clean) := inspect unit part.renames (source != owner) (LinkedInput.numberedSyntax unit src.node.item) {}
  for (_, k) in keys do
    guard (0 < k && k ≤ sites.size)
    let site ← sites[k - 1]?
    guard (!site.property)
  let eligible := sites.toList.filterMap fun site =>
    if clean.contains site.part && (site.property || keys.contains (unit, site.part)) then
      some site.part
    else none
  return ⟨src, text, h, kept, by rw [← named]; exact raw.property, eligible⟩

def origin? (p : CallableReceiver.Plan) : (unit : Nat) → Option (Origin p unit) :=
  resolve p (owners p.initial.installed) (owners p.final.layout.installed)

private def unitEntries {p : CallableReceiver.Plan} (unit : Nat) (src : Option (Origin p unit)) : List (Key × String) :=
  match src with
  | none => []
  | some row => row.eligible.filterMap fun part =>
    (CallableSource.raw? ⟨row.text, row.src.node⟩ unit part).map fun text => ((unit, part), text)

/-- Stable graph-unit then lexical-part order for whole-list comparison. -/
def projection (p : CallableReceiver.Plan) : List (Key × String) :=
  let find := origin? p
  (List.range p.input.nextUnit.toNat).flatMap fun unit => unitEntries unit (find unit)

end InputSliceCheck

/-- Pre-startup only. The neutral projection still needs independent
physical readback before promotion and an authenticated runtime receiver. -/
structure InputSlices (p : CallableReceiver.Plan) (display : Display) where
  entries : List ((Nat × Nat) × String)
  shown : display = p.final.startupDisplay
  valid : InputSliceCheck.canonical p = true
  derived : entries = InputSliceCheck.projection p
  distinct : (entries.map Prod.fst).Nodup

namespace InputSlices

open InputSliceCheck

def derive? (p : CallableReceiver.Plan) : Option (InputSlices p p.final.startupDisplay) :=
  if ok : canonical p = true then
    let entries := projection p
    if unique : (entries.map Prod.fst).Nodup then
      some ⟨entries, rfl, ok, rfl, unique⟩
    else none
  else none

variable {p : CallableReceiver.Plan} {d d' : Display} {u k : Nat} {a b : String}

/-- Every neutral pair denotes an eligible original interval, with the
same file coordinate in the accepted layout. No inverse lookup by text. -/
theorem projected (s : InputSlices p d) (mem : ((u, k), a) ∈ s.entries) :
    ∃ row : Origin p u, origin? p u = some row ∧ k ∈ row.eligible ∧
      CallableSource.raw? ⟨row.text, row.src.node⟩ u k = some a := by
  rw [s.derived, projection] at mem
  obtain ⟨unit, _, hit⟩ := List.mem_flatMap.mp mem
  cases found : origin? p unit with
  | none => simp [found, unitEntries] at hit
  | some row =>
    rw [found, unitEntries] at hit
    obtain ⟨part, inside, entry⟩ := List.mem_filterMap.mp hit
    obtain ⟨text, raw, eq⟩ := Option.map_eq_some_iff.mp entry
    cases eq
    exact ⟨row, found, inside, raw⟩

theorem exact (s : InputSlices p d) (mem : ((u, k), a) ∈ s.entries) :
    ∃ src text, p.initial.locateUnitSource (.ofNat u) = .ok src ∧
      p.final.locateUnit (.ofNat u) = some (src.module, src.ordinal) ∧
      (src.module, text) ∈ p.sources ∧ CallableSource.raw? ⟨text, src.node⟩ u k = some a := by
  obtain ⟨row, _, _, raw⟩ := s.projected mem
  exact ⟨row.src, row.text, row.found, row.kept, row.listed, raw⟩

theorem unique (s : InputSlices p d) (t : InputSlices p d')
    (ha : ((u, k), a) ∈ s.entries) (hb : ((u, k), b) ∈ t.entries) : a = b := by
  obtain ⟨x, hx, _, left⟩ := s.projected ha
  obtain ⟨y, hy, _, right⟩ := t.projected hb
  cases Option.some.inj (hx.symm.trans hy)
  exact Option.some.inj (left.symm.trans right)

open CallablePromotion

/-- This test gate requires a nonempty projection under the accepted
display. Unsupported syntax can lose coverage; there is no claim that
every possible runtime receiver is represented. -/
def required : Derive := fun plan display =>
  if display = plan.final.startupDisplay then do
    let s ← derive? plan
    if s.entries = [] then none else some s.entries
  else none

/-- Fix the projection independently of both the submission and readback.
The bounds and physical checks are those of CallablePromotion. -/
def checkRequired (plan : CallableReceiver.Plan) (tree : ModuleFiles.Readback) (rows : Entries) :
    Except String (PLift (ForView required plan tree rows)) :=
  checkView required plan tree rows

theorem coverage {tree rows} (h : ForView required p tree rows) :
    rows ≠ [] ∧ rows = projection p ∧
    ∀ e ∈ projection p, CallablePromotion.Valid p tree h.physical e := by
  have whole := h.whole
  cases found : derive? p with
  | none => simp [required, found] at whole
  | some s =>
    by_cases empty : s.entries = []
    · simp [required, found, empty] at whole
    · have same : s.entries = rows := by simpa [required, found, empty] using whole
      rw [← s.derived, same]
      exact ⟨same ▸ empty, rfl, h.supplied⟩

end InputSlices

end EsmSplit.Approaches.Operations

end
