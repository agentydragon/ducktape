module

public import Operations.Reference
import Operations.Graph
import NativeJs.Input

@[expose] public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

namespace D1Denial

/-! One synthetic host protocol. The only choice is the answer *after* the
retained writer returns. We compare projections of separately linked programs,
so neither heap addresses nor renamed function names are compared across runs. -/

inductive Reply where
  | grant | deny | refuse
  deriving Repr, DecidableEq

inductive Phase where
  | initial
  | registered (slot : Nat)
  | calling (slot : Nat)
  | answered (slot : Nat)
  | reported (slot : Nat) (value : Float)

def Reply.answer : Reply → Request
  | .grant => .done (.prim (.bool true))
  | .deny => .done (.prim (.bool false))
  | .refuse => .throw (.prim (.str "refused"))

abbrev protocol (r : Reply) : World where
  σ := Phase
  init := .initial
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | .binding "decide", s => some (.identity "decide", s)
    | .binding "report", s => some (.identity "report", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, .initial =>
      (.done (.prim .undef), .registered k)
    | .host "decide" (.prim .undef) [.prim (.num 7)] false, .registered k =>
      (.call (.handle k) (.prim .undef) [.prim (.num 7)], .calling k)
    | .value (.prim (.num 7)), .calling k => (r.answer, .answered k)
    | .host "report" (.prim .undef) [.prim (.num n)] false, .answered k =>
      (.done (.prim .undef), .reported k n)
    | _, s => (.unknown "unexpected interaction", s)

def pending {r} (s : State (protocol r)) : Bool :=
  match s.jobs.toList with
  | [.reaction .fulfill none (some (.obj handler)) (.num n)] =>
    n == 0 && ((s.objAt handler).bind Obj.code matches some (.awaitContinuation _ _ false))
  | _ => false

/-- Both snapshots must identify the registered object with the exported
function and the queued observation with the mutable public binding. -/
def readback (p : Program) {r} (s t : State (protocol r)) : Option Float := do
  let cells ← exports (protocol r) p
  let live ← cells.lookup "current"
  let send ← cells.lookup "send"
  let .answered k := s.world.state | none
  let .reported slot n := t.world.state | none
  let callback ← s.world.handed[k]?
  guard (pending s && t.jobs.isEmpty && slot == k)
  for state in [s, t] do
    guard (state.world.handed[k]? == some callback)
    guard ((state.cellAt send).bind Binding.value == some (.obj callback))
    guard (state.cellAt live == some ⟨some (.num n), true⟩)
  return n

def checkpoint {w} (r : Reply) : Res w Unit → Option (State w)
  | .ok () s => if r = .refuse then none else some s
  | .throw v s => if r = .refuse ∧ v = .str "refused" then some s else none
  | _ => none

def observe (p : Program) (fuel : Nat) (r : Reply) : Option Float := do
  let s ← checkpoint r (beforeJobs (protocol r) [] fuel p)
  let .ok () t := Machine.drainJobs fuel fuel s | none
  readback p s t

def ending {w} (r : Reply) (s t : State w) : Res w Unit :=
  if r = .refuse then .throw (.str "refused") s else .ok () t

/-- On a synchronous exception the production machine returns the undrained
state. Only the explicit host checkpoint below runs the pending observer then. -/
theorem machine_of_observe {p fuel r n} (seen : observe p fuel r = some n) :
    ∃ s t, beforeJobs (protocol r) [] fuel p = ending r s s ∧
      Machine.drainJobs fuel fuel s = .ok () t ∧
      Machine.runProgram true (protocol r) [] fuel p = ending r s t ∧
      readback p s t = some n := by
  have finish : Machine.runProgram true (protocol r) [] fuel p =
      match beforeJobs (protocol r) [] fuel p with
      | .ok () s => Machine.drainJobs fuel fuel s
      | other => other := by
    simp only [Machine.runProgram, beforeJobs, M.bind_apply]
    cases link p (initialState (protocol r) p.regions []) <;> try rfl
    simp only
    rename_i linked ready
    cases Machine.runUnits true fuel (unitsOf linked) ready <;> rfl
  unfold observe at seen
  cases h : checkpoint r (beforeJobs (protocol r) [] fuel p) with
  | none => simp [h] at seen
  | some s =>
    have ready : beforeJobs (protocol r) [] fuel p = ending r s s := by
      generalize beforeJobs (protocol r) [] fuel p = result at *
      cases result <;> simp [checkpoint] at h
      · rw [h.2, ending, ite_eq_right h.1]
      · rw [h.2, h.1.2, ending, ite_eq_left h.1.1]
    cases drain : Machine.drainJobs fuel fuel s <;> simp [h, drain] at seen
    refine ⟨s, _, ready, drain, ?_, seen⟩
    rw [finish, ready]
    by_cases refusal : r = .refuse
    · rw [ending, ending, ite_eq_left refusal, ite_eq_left refusal]
    · rw [ending, ending, ite_eq_right refusal, ite_eq_right refusal]
      exact drain

def Agrees (p q : Program) (fuel : Nat) : Prop :=
  ∀ r, ∃ n, observe p fuel r = some n ∧ observe q fuel r = some n

def checkReply (p q : Program) (fuel : Nat) (r : Reply) :
    Except Reply (PLift (∃ n, observe p fuel r = some n ∧ observe q fuel r = some n)) := do
  match h : observe p fuel r with
  | none => throw r
  | some n =>
    if same : observe q fuel r = some n then return ⟨⟨n, h, same⟩⟩
    throw r

def check (p q : Program) (fuel : Nat) : Except Reply (PLift (Agrees p q fuel)) := do
  let ⟨grant⟩ ← checkReply p q fuel .grant
  let ⟨deny⟩ ← checkReply p q fuel .deny
  let ⟨refuse⟩ ← checkReply p q fuel .refuse
  return ⟨fun | .grant => grant | .deny => deny | .refuse => refuse⟩

theorem missedDenial {p q fuel a b}
    (left : observe p fuel .deny = some a) (right : observe q fuel .deny = some b)
    (changed : a ≠ b) : ¬ Agrees p q fuel := by
  intro all
  obtain ⟨_, h, k⟩ := all .deny
  exact changed (Option.some.inj (left.symm.trans (h.trans (k.symm.trans right))))

end D1Denial

end

open CoreJS EsmSplit.Approaches.Operations D1Denial

private def loadFiles (root : System.FilePath) (names : List String) : IO Program := do
  let mut input : GraphInput := {}
  for name in names do
    let parsed ← NativeJs.readModule (root / name)
    let file ← IO.ofExcept (GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))
    input ← IO.ofExcept (input.push file)
  return (← IO.ofExcept (GraphState.init [] "entry.mjs" input)).installed

public def main (args : List String) : IO Unit := do
  let [original, emitted, mutant] := args | throw (IO.userError "expected three module roots")
  let names := ["entry.mjs", "main/values.mjs", "main/cell.mjs"]
  let p ← loadFiles original ["entry.mjs"]
  let q ← loadFiles emitted names
  let bad ← loadFiles mutant names
  let fuel := 256
  let .error .grant := check p p 0 | throw (IO.userError "accepted matching fuel exhaustion")
  let _ ← IO.ofExcept ((check p q fuel).mapError fun r => s!"split failed on {repr r}")
  for r in [Reply.grant, .refuse] do
    let _ ← IO.ofExcept ((checkReply p bad fuel r).mapError fun _ => s!"mutation changed {repr r}")
    unless observe p fuel r == some 7 do throw (IO.userError "missing callback write")
  let .isTrue left := (inferInstance : Decidable (observe p fuel .deny = some 2))
    | throw (IO.userError "wrong denial write")
  let .isTrue right := (inferInstance : Decidable (observe bad fuel .deny = some 7))
    | throw (IO.userError "wrong mutation write")
  let .isTrue diff := (inferInstance : Decidable ((2 : Float) ≠ 7))
    | throw (IO.userError "expected distinct writes")
  let _refutation := missedDenial left right diff
  let .error .deny := check p bad fuel | throw (IO.userError "missed the denial-only write")
