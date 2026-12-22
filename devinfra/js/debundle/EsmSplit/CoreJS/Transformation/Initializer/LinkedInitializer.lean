module

public import EsmSplit.CoreJS.Transformation.Initializer.InitializerClosure
public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Footprint.RegionFrame
public import EsmSplit.CoreJS.Equivalence.StateMatch
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace CoreJS.InitializerCallBody

open LinkedBehavior

private def pendingCell : Binding := ⟨none, false⟩

private def installedCell (q : Nat) : Binding := ⟨some (.obj ⟨q, 0⟩), false⟩

private def arrow (name : DisplayName) (body : Expr) : Func :=
  .mk name .arrow false [] [.ret body]

private def arrowObject (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", f.display.property)] }

private structure Cut (id : Nat) (units : List LinkedUnit) where
  pre : List LinkedUnit
  focus : LinkedUnit
  tail : List LinkedUnit
  identified : focus.id = id
  order : units = pre ++ focus :: tail

private def cut (id : Nat) : (units : List LinkedUnit) → Option (Cut id units)
  | [] => none
  | unit :: units =>
    if eq : unit.id = id then
      some ⟨[], unit, units, eq, rfl⟩
    else do
      let next ← cut id units
      return ⟨unit :: next.pre, next.focus, next.tail, next.identified,
        congrArg (unit :: ·) next.order⟩

private def installed? (u : LinkedUnit) : Option (Array Obj) := do
  let .decl .const binding (.func (.mk name .arrow false [] [.ret body])) := u.stmt | none
  guard (u.env.vars.lookup binding == some ⟨u.id+1, 0⟩)
  return #[arrowObject u.env (arrow name body)]

private def checkSite (s : State World.probe) (q : Nat) (site wrapped : LinkedUnit) : Option Unit := do
  let .decl kind name body := site.stmt | none
  let .decl kind' name' call := wrapped.stmt | none
  guard (site.id == wrapped.id && kind == kind' && name == name')
  guard (site.env.vars.lookup name == wrapped.env.vars.lookup name')
  let closure ← ClosureAt.check s site.env body wrapped.env call
  guard (wrapped.env.vars.lookup closure.name == some ⟨q,0⟩ && closure.addr == ⟨q,0⟩)

/-- Selected original modules must retain their public names and linked
live binding cells. The caller supplies the captured module paths, since
generated owners can themselves acquire new private exports. -/
@[expose] def PreservesOriginalExports (source candidate : Program) (originalModules : List String) : Prop :=
  ∀ {w : World} {display : Display} (before : CheckedLink source w display)
    (after : CheckedLink candidate w display) (name : String), name ∈ originalModules →
      ∃ a b, EntryExports.resolve name before.linked = .ok a ∧
        EntryExports.resolve name after.linked = .ok b ∧ a.Perm b

private def sameReason : (a b : UnknownReason) → Option (PLift (a = b))
  | .world m, .world n => if h : m = n then some ⟨by rw [h]⟩ else none
  | .model m, .model n => if h : m = n then some ⟨by rw [h]⟩ else none
  | .unansweredHostRef m, .unansweredHostRef n => if h : m = n then some ⟨by rw [h]⟩ else none
  | _, _ => none

/-- An unfinished run cannot certify an extraction. -/
def sameResult : (a b : Res World.probe Unit) → Option (PLift (a = b ∧ a ≠ .fuel))
  | .ok () s, .ok () t => do
    let ⟨eq⟩ ← StateMatch.probe s t
    return ⟨by rw [eq]; simp⟩
  | .throw x s, .throw y t => do
    let ⟨eq⟩ ← StateMatch.probe s t
    if h : x = y then return ⟨by rw [eq, h]; simp⟩ else none
  | .unknown x s, .unknown y t => do
    let ⟨eq⟩ ← StateMatch.probe s t
    let ⟨why⟩ ← sameReason x y
    return ⟨by rw [eq, why]; simp⟩
  | _, _ => none

/-- Export addresses are independent of the world. The execution comparison
is specific to the fixture's world, presentation and bound. -/
structure CheckedInitializer (source candidate : Program) (originalModules : List String) (q fuel : Nat) : Prop where
  sameEntryExports : SameExports source candidate
  originalExports : PreservesOriginalExports source candidate originalModules
  same : Machine.runProgram World.probe [] fuel source =
    (Machine.runProgram World.probe [] fuel candidate).put q #[] #[]
  done : Machine.runProgram World.probe [] fuel source ≠ .fuel

theorem CheckedInitializer.above {p q names r fuel} (h : CheckedInitializer p q names r fuel)
    {n m : Nat} (left : fuel ≤ n) (right : fuel ≤ m) :
    Machine.runProgram World.probe [] n p =
      (Machine.runProgram World.probe [] m q).put r #[] #[] := by
  have done : Machine.runProgram World.probe [] fuel q ≠ .fuel := by
    intro exhausted
    apply h.done
    rw [h.same, exhausted]
    rfl
  rw [Machine.Suspending.fuel_mono rfl h.done left, Machine.Suspending.fuel_mono rfl done right]
  exact h.same

private def moduleExportsMatch (before after : List (Module × Env)) (name : String) : Bool :=
  match EntryExports.resolve name before, EntryExports.resolve name after with
  | .ok x, .ok y => decide (x.Perm y)
  | _, _ => false

private theorem checkedOriginalExports {source candidate : Program}
    (pair : CheckedProbePair source candidate) {originalModules : List String}
    (checked : originalModules.all (moduleExportsMatch pair.before.linked pair.after.linked) = true) :
    PreservesOriginalExports source candidate originalModules := by
  intro w display before after name mem
  have beforeEq := before.equation.symm.trans (pair.before.forWorld w display).equation
  have afterEq := after.equation.symm.trans (pair.after.forWorld w display).equation
  simp only [Res.ok.injEq, CheckedLink.forWorld] at beforeEq afterEq
  rw [beforeEq.1, afterEq.1]
  have matchCells := List.all_eq_true.mp checked name mem
  cases old : EntryExports.resolve name pair.before.linked <;>
    cases new : EntryExports.resolve name pair.after.linked <;>
      simp [moduleExportsMatch, old, new] at matchCells
  exact ⟨_, _, rfl, rfl, matchCells⟩

/-- Check both actual linker outputs. Use a reserved region present in both
states, then match every other statement at its original schedule position.
The helper must be private to the linked graph and evaluated before use. -/
def checkLinkedInitializer? {source candidate : Program}
    (pair : CheckedProbePair source candidate) (originalModules : List String) (providerId siteId : Nat) (fuel := 256) :
    Option (PLift (CheckedInitializer source candidate originalModules (providerId + 1) fuel)) := do
  let q := providerId + 1
  let provider ← cut providerId (unitsOf pair.after.linked)
  let site ← cut siteId (unitsOf pair.before.linked)
  let call ← cut siteId provider.tail
  let pre := site.pre.take provider.pre.length
  let middle := site.pre.drop provider.pre.length
  let _ ← sameUnits? pre provider.pre
  let _ ← sameUnits? middle call.pre
  let _ ← sameUnits? site.tail call.tail
  let row ← installed? provider.focus
  let _ ← checkSite (pair.before.ready.put q row #[installedCell q]) q site.focus call.focus
  let _ ← checkIsolated? pair.before.ready q (PreparedUnit.ofUnits (unitsOf pair.before.linked))
  let _ ← StateMatch.probe (pair.before.ready.put q #[] #[]) pair.before.ready
  let _ ← StateMatch.probe pair.after.ready (pair.before.ready.put q #[] #[pendingCell])
  guard (q < pair.before.ready.heap.size && q < pair.before.ready.cells.size && pair.before.ready.region == 0)
  if exports : originalModules.all (moduleExportsMatch pair.before.linked pair.after.linked) = true then
    if sameExports : exportsMatchFrom pair.before pair.after = true then
      let ⟨same, done⟩ ← sameResult (Machine.runProgram World.probe [] fuel source)
        ((Machine.runProgram World.probe [] fuel candidate).put q #[] #[])
      return ⟨pair.sameExports sameExports, checkedOriginalExports pair exports, same, done⟩
  none

end CoreJS.InitializerCallBody

end
