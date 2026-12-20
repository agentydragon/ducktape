module

public import Operations.Display.Move

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

variable {state : GraphState} {valueName callback late : Name} {k : Nat} {param : Option Name}

/-- The cut is immediately before an ambient registration whose sole
argument is the exported closure. The late binding must still be in TDZ. -/
structure Registration (c : Checked state valueName callback (.tdz late) (some k) param) where
  id : Nat
  env : Env
  host : Name
  arg : Name
  rest : List LinkedUnit
  suffix : (unitsOf c.link.linked).drop k =
    (id, .expr (.call (.prim (.globalRef host) []) [.var arg]), env) :: rest
  target : env.vars.lookup arg = some c.fnCell

def registration (c : Checked state valueName callback (.tdz late) (some k) param) :
    Except String (Registration c) := do
  let ⟨(id, .expr (.call (.prim (.globalRef host) []) [.var arg]), env) :: rest, suffix⟩ :=
    inspectValue ((unitsOf c.link.linked).drop k) | throw "expected a registration call"
  let ⟨target⟩ ← verify (env.vars.lookup arg = some c.fnCell) "different callback argument"
  return ⟨id, env, host, arg, rest, suffix, target⟩

open RetainedCallback (withHostState)

variable {c : Checked state valueName callback (.tdz late) (some k) param} {r : Registration c}

/-- After the registration returns, the next declaration copies
the live export into the lexical cell captured by the registered writer.
Both checks use linked addresses, allowing import aliases. -/
structure LateCopy (r : Registration c) (tail : List LinkedUnit := []) where
  id : Nat
  env : Env
  localName : Name
  source : Name
  delayed : Addr
  rest : r.rest = (id, .decl .let_ localName (.var source), env) :: tail
  fromLive : env.vars.lookup source = some c.cell
  intoLate : env.vars.lookup localName = some delayed
  capture : c.closed.vars.lookup late = some delayed
  uninitialized : c.ready.cellAt delayed = some ⟨none, true⟩
  separate : delayed ≠ c.cell

def splitCopy (r : Registration c) : Except String (Σ tail, LateCopy r tail) := do
  let ⟨(id, .decl .let_ localName (.var source), env) :: tail, rest⟩ := inspectValue r.rest
    | throw "expected a final lexical copy"
  let ⟨fromLive⟩ ← verify (env.vars.lookup source = some c.cell) "initializer reads a different cell"
  let ⟨some delayed, capture⟩ := inspectValue (c.closed.vars.lookup late) | throw "missing late capture"
  let ⟨intoLate⟩ ← verify (env.vars.lookup localName = some delayed) "initializer targets a different cell"
  let ⟨uninitialized⟩ ← verify (c.ready.cellAt delayed = some ⟨none, true⟩) "late binding already initialized"
  let ⟨separate⟩ ← verify (delayed ≠ c.cell) "late binding aliases the writer target"
  return ⟨tail, id, env, localName, source, delayed, rest, fromLive, intoLate, capture, uninitialized, separate⟩

def lateCopy (r : Registration c) : Except String (LateCopy r) := do
  let ⟨[], copy⟩ ← splitCopy r | throw "expected a final lexical copy"
  return copy

variable {w : World}

def Registration.atHost (r : Registration c) (w : World) (d : Display) (st : w.σ) : State w :=
  withHostState {linkState w d c.ready with region := r.id + 1} st

def Registration.entered (r : Registration c) (w : World) (d : Display) (st : w.σ) : State w :=
  {r.atHost w d st with world := {state := st, handed := #[c.fn]}}

section
variable {c : Checked state valueName callback (.tdz late) (some k) param} {r : Registration c}
  {inputs : List WVal}

/-- Host choices local to this registration. No evaluator result, heap
state or continuation equation is assumed. -/
structure Delivery (r : Registration c) (w : World) (inputs : List WVal := [])
    (propagate : Bool := false) where
  handle : String
  registered : w.σ
  calling : w.σ
  returned : w.σ
  lookup : w.hostRef (.binding r.host) w.init = some (.identity handle, registered)
  external : modeledRealmAddr? (.host handle) = none
  ask : w.talk (.host handle (.prim .undef) [.handle 0] false) registered =
    (.call (.handle 0) (.prim .undef) inputs, calling)
  /-- This protocol expects an opaque error reply, not a handed object. -/
  opaqueReply : w.errorRealm = none
  onThrow : w.talk (.threw (.error .reference (diagnostic late))) calling =
    (if propagate then .throw (.error .reference (diagnostic late)) else .done (.prim .undef), returned)

theorem Delivery.lookupHost {propagate : Bool} (h : Delivery r w inputs propagate) (d : Display) :
    readObservedRef (.binding r.host) (r.atHost w d w.init) =
      .ok (.host h.handle) (r.atHost w d h.registered) := by
  have read : readHostRef (.binding r.host) (r.atHost w d w.init) =
      .ok (.host h.handle) (r.atHost w d h.registered) := by
    exact readHostRef_direct (r.atHost w d w.init) h.lookup
  have off := h.external
  unfold modeledRealmAddr? at off
  split at off
  · contradiction
  next distinct =>
    cases typed : integerViewRealmAddr? (.host h.handle) <;> rw [typed] at off
    · change errorRealmAddr? (.host h.handle) = none at off
      simp only [readObservedRef, M.bind_apply, read, distinct, Bool.false_eq_true, ↓reduceIte, typed, off, Option.elim_none, ite_self]
      rfl
    · contradiction

/-- The first delivery and the host's return are inside the very same
conversation. Propagating the exception skips the late initializer. -/
theorem Delivery.twoTurns {propagate : Bool} (h : Delivery r w inputs propagate) (d : Display)
    (run last : Request → M w Told) (next : Told → M w Val)
    (first : State w) (held : first.world.state = h.calling)
    (reply : (attempt (run (.call (.handle 0) (.prim .undef) inputs)) >>= toldOf)
        (r.entered w d h.calling) = .ok (.threw (.error .reference (diagnostic late))) first) :
    conversationStep (fun run => run) attempt run (conversationStep (fun run => run) attempt last next)
      (.host h.handle (.prim .undef) [.handle 0] false) (r.entered w d h.registered) =
      if propagate then .throw (.error .reference (diagnostic late)) (withHostState first h.returned)
      else .ok .undef (withHostState first h.returned) := by
  have ask : talk (.host h.handle (.prim .undef) [.handle 0] false) (r.entered w d h.registered) =
      .ok (.call (.handle 0) (.prim .undef) inputs) (r.entered w d h.calling) := by
    simp only [talk_apply, Registration.entered, h.ask]
    rfl
  have finish : talk (.threw (.error .reference (diagnostic late))) first =
      .ok (if propagate then .throw (.error .reference (diagnostic late)) else .done (.prim .undef))
        (withHostState first h.returned) := by
    simp only [talk_apply, held, h.onThrow]
    rfl
  let resume := conversationStep (W := w) (fun run => run) attempt last next
  change conversationStep (fun run => run) attempt run resume _ _ = _
  simp only [conversationStep, M.bind_apply, ask]
  change ((attempt (run (.call (.handle 0) (.prim .undef) inputs)) >>= fun answer =>
    toldOf answer >>= resume) (r.entered w d h.calling)) = _
  rw [← bind_assoc, M.bind_apply, reply]
  cases propagate <;> simp only [resume, M.bind_apply, finish] <;> rfl

end

end EsmSplit.Approaches.Operations.DisplayMove

end
