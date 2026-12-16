module

public import Operations.DisplayMove
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.CoreJS.HostDispatch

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

variable {c : Checked state valueName callback (.tdz late) (some k) param}

/-- The remaining schedule starts with the actual call. Neither the host's
decision to invoke the writer nor a completed reply is needed. -/
def Registration.remaining (r : Registration c) (w : World) (d : Display) (n : Nat) : Res w Unit :=
  runUnits (n + 2) ((r.id, .expr (.call (.prim (.globalRef r.host) []) [.var r.arg]), r.env) :: r.rest)
    (linkState w d c.ready)

theorem Registration.start (r : Registration c) (w : World) (d : Display) (n : Nat) :
    runProgram w d (n + 2) state.installed = r.remaining w d n := by
  rw [run_after_link _ (c.link.forWorld w d)]
  change runUnits (n + 2) (unitsOf c.link.linked) (linkState w d c.link.ready) = _
  rw [← List.take_append_drop k (unitsOf c.link.linked), r.suffix, runUnits_append, M.bind_apply]
  have pre := initializeCells_run c.startup w d n
  unfold through at pre
  rw [pre]
  rfl

/-- Evaluate the argument in the registration unit's own scope, at any
private host state following the ambient lookup. -/
theorem Registration.argument (r : Registration c) (w : World) (d : Display) (n : Nat) (st : w.σ) :
    let s := RetainedCallback.withHostState {linkState w d c.ready with region := r.id + 1} st
    evalArgs (n + 2) r.env [.var r.arg] s = .ok [.obj c.fn] s := by
  intro s
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := c.saved
  have read : readVar r.env r.arg s = .ok (.obj c.fn) s := by
    simp only [readVar, r.target, M.bind_apply, getState, saved]
    rfl
  change ((readVar r.env r.arg >>= fun v => pure [v]) s) = _
  rw [M.bind_apply, read]
  rfl

variable {c : Checked state valueName callback (.tdz late) (some k)}

def Registration.delivery (r : Registration c) (w : World) (d : Display) (n : Nat) (st : w.σ) : Prop :=
  let s := RetainedCallback.withHostState {linkState w d c.ready with region := r.id + 1} st
  evalArgs (n + 2) r.env [.var r.arg] s = .ok [.obj c.fn] s ∧ Observed c w n s

/-- Match the public live cells and the reachable registration at the late
read, on each side of the accepted operation log. -/
theorem Registration.linked {c : Checked state valueName callback (.tdz late) (some k) param}
    {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (r : Registration c) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 2) initial.installed = r.remaining w [] n ∧
    runProgram w d (n + 2) state.layout.installed = r.remaining w d n := by
  intro d
  have links := GraphState.applyAll_orderedLinks accepted c.ordered
  have layout := state.orderedLinks c.ordered
  refine ⟨?_, ?_, (links.equalRuns w [] _).trans ((layout.equalRuns w [] _).symm.trans (r.start w [] n)),
    (layout.equalRuns w d _).symm.trans (r.start w d n)⟩
  · simpa [Display.render, d] using c.changed
  · obtain ⟨original, published, left, right, perm⟩ := links.sameExports w
    obtain ⟨names, output, source, dest, same⟩ := layout.sameExports w
    rw [exports, link_from_probe c.link w [], readExports, c.resolved] at source
    cases source
    rw [right] at dest
    cases dest
    obtain ⟨pair, _⟩ := links
    exact ⟨original, published, published_of_exports pair.before [] left, published_of_exports pair.after d right,
      perm, perm.mem_iff.mpr (same.mem_iff.mp c.exported), perm.mem_iff.mpr (same.mem_iff.mp c.callable)⟩

/-- Match the public live cells and the actual host delivery at the late
read, on each side of the accepted operation log. -/
theorem Registration.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (r : Registration c) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 2) initial.installed = r.remaining w [] n ∧
    runProgram w d (n + 2) state.layout.installed = r.remaining w d n ∧
    ∀ st : w.σ, r.delivery w [] n st ∧ r.delivery w d n st := by
  intro d
  have ne : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render c.key = c.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  obtain ⟨changed, published, src, dst⟩ := r.linked accepted w n
  exact ⟨changed, published, src, dst,
    fun st => ⟨⟨r.argument w [] n st, c.observeAt w n [] rfl _ st⟩,
      ⟨r.argument w d n st, c.observeAt w n d stable _ st⟩⟩⟩

end EsmSplit.Approaches.Operations.DisplayMove

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink DisplayWriter
open RetainedCallback (withHostState)

variable {state : GraphState} {valueName callback late : Name} {k : Nat} {param : Option Name}
  {c : Checked state valueName callback (.tdz late) (some k) param} {r : Registration c}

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
