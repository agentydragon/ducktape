module

public import Operations.DisplayRegistration
public import EsmSplit.CoreJS.HostDispatch

@[expose] public section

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

/-- The actual initializer runs in its own region and copies the surviving
store. A second delivery must read through the separate late capture. -/
theorem LateCopy.continueWith {tail} (copy : LateCopy r tail) (s : State w) (bit : Bool)
    (live : s.cellAt c.cell = some ⟨some (.bool bit), true⟩) (n : Nat) :
    runUnits (n + 2) r.rest s = runUnits (n + 2) tail {s.assign copy.delayed (.bool bit) with region := 0} := by
  let inner := {s with region := copy.id + 1}
  have read : readVar copy.env copy.source inner = .ok (.bool bit) inner := by
    have here : inner.cellAt c.cell = some ⟨some (.bool bit), true⟩ := live
    simp only [readVar, copy.fromLive, M.bind_apply, getState, here]
    rfl
  unfold inner at read
  rw [copy.rest]
  simp only [runUnits, runUnit, CoreJS.inRegion, execStmt, evalExpr, M.bind_apply, modifyState, initVar,
    copy.intoLate, setCell, read]
  rfl

theorem LateCopy.initialize (copy : LateCopy r) (s : State w) (bit : Bool)
    (live : s.cellAt c.cell = some ⟨some (.bool bit), true⟩) (n : Nat) :
    runUnits (n + 2) r.rest s = .ok () {s.assign copy.delayed (.bool bit) with region := 0} :=
  copy.continueWith s bit live n

def Registration.atHost (r : Registration c) (w : World) (d : Display) (st : w.σ) : State w :=
  withHostState {linkState w d c.ready with region := r.id + 1} st

def Registration.entered (r : Registration c) (w : World) (d : Display) (st : w.σ) : State w :=
  {r.atHost w d st with world := {state := st, handed := #[c.fn]}}

variable {c : Checked state valueName callback (.tdz late) (some k)} {r : Registration c}

/-- The exported closure is handed out once. A handler can call it before
answering the registration, catching the TDZ exception after the write. -/
theorem Registration.first (r : Registration c) (w : World) (d : Display) (st : w.σ) (n : Nat) :
    let s := r.entered w d st
    toW (.obj c.fn) (r.atHost w d st) = .ok (.handle 0) s ∧
    (attempt (RetainedCallback.invoke (n + 5) 0) >>= toldOf) s =
      (Exit.tdz late).report (s.assign c.cell (.bool (!c.old))) := by
  intro s
  have fresh : (r.atHost w d st).world.handed = #[] := c.fresh
  have called := invoke (s := s) c.present c.plain c.code c.capture c.live c.pending c.args c.nt n
  exact ⟨by simp [toW, fresh, s, Registration.entered]; rfl, report (slot := 0) rfl called⟩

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

theorem Delivery.conversationAfter {propagate : Bool} (h : Delivery r w inputs propagate) (d : Display) (n : Nat)
    (first : State w) (held : first.world.state = h.calling)
    (reply : (attempt (perform (callFn (n + 5)) (construct (n + 5)) hostCode []
      (.call (.handle 0) (.prim .undef) inputs)) >>= toldOf) (r.entered w d h.calling) =
        .ok (.threw (.error .reference (diagnostic late))) first) :
    converse (n + 6) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
      (r.entered w d h.registered) =
      if propagate then .throw (.error .reference (diagnostic late)) (withHostState first h.returned)
      else .ok .undef (withHostState first h.returned) := by
  exact h.twoTurns d (perform (callFn (n + 5)) (construct (n + 5)) hostCode [])
    (perform (callFn (n + 4)) (construct (n + 4)) hostCode []) (converse (n + 4) hostCode [])
    first held reply

end

def Delivery.written (h : Delivery r w) (d : Display) : State w :=
  (r.entered w d h.returned).assign c.cell (.bool (!c.old))

theorem Delivery.conversation (h : Delivery r w) (d : Display) (n : Nat) :
    converse (n + 6) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
      (r.entered w d h.registered) = .ok .undef (h.written d) := by
  apply h.conversationAfter d n ((r.entered w d h.calling).assign c.cell (.bool (!c.old))) rfl
  exact (r.first w d h.calling n).2.trans (by
    simp only [Exit.report, Error.raiseNative, h.opaqueReply, Error.prototype?]
    rfl)

theorem Delivery.live (h : Delivery r w) (d : Display) :
    (h.written d).cellAt c.cell = some ⟨some (.bool (!c.old)), true⟩ := by
  have old : (r.entered w d h.returned).cellAt c.cell = some ⟨some (.bool c.old), true⟩ := c.live
  rw [written, State.cellAt_assign_self, old]
  rfl

def LateCopy.done (copy : LateCopy r) (h : Delivery r w) (d : Display) : State w :=
  {(h.written d).assign copy.delayed (.bool (!c.old)) with region := 0}

/-- Expose the continuation of the actual registration call. A throw
retains its state and never reaches the region reset or the suffix. -/
theorem Delivery.atCall {c : Checked state valueName callback (.tdz late) (some k) param}
    {r : Registration c} {inputs : List WVal} {propagate : Bool}
    (h : Delivery r w inputs propagate) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    r.remaining w d (n + 7) =
      ((converse (n + 6) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false) >>= fun _ => do
        modifyState fun t => {t with region := 0}
        runUnits (n + 7 + 2) r.rest) (r.entered w d h.registered)) := by
  let s := r.atHost w d h.registered
  let site : OpenCall w := ⟨.host h.handle, [.obj c.fn], fun _ => do
    modifyState fun t => {t with region := 0}
    runUnits (n + 7 + 2) r.rest⟩
  have callee : evalExpr (n + 7) r.env (.prim (.globalRef r.host) [])
      {linkState w d c.ready with region := r.id + 1} = .ok (.host h.handle) s := h.lookupHost d
  have arguments : evalArgs (n + 7) r.env [.var r.arg] s = .ok [.obj c.fn] s :=
    r.argument w d (n + 5) h.registered
  have reach : r.remaining w d (n + 7) = site.invoke (callFn (n + 7)) s := by
    unfold Registration.remaining
    rw [runUnits]
    simp only [runUnit, CoreJS.inRegion, execStmt]
    rw [evalExpr]
    simp only [directExprCall, bind_assoc, pure_bind]
    simp only [M.bind_apply, modifyState, callee, arguments]
    rfl
  rw [reach, OpenCall.invoke_host (c := site) rfl rfl route (n + 6)]
  have hand : toW (.obj c.fn) (r.atHost w d h.registered) = .ok (.handle 0) (r.entered w d h.registered) :=
    by
      have fresh : (r.atHost w d h.registered).world.handed = #[] := c.fresh
      simp [toW, fresh, Registration.entered]
      rfl
  simp only [site, M.bind_apply, hand]

/-- Resume the actual linked schedule through the host return and the late
declaration, without replacing the captured store or re-linking. -/
theorem LateCopy.resumeAfter {c : Checked state valueName callback (.tdz late) (some k) param}
    {r : Registration c} {inputs : List WVal} (copy : LateCopy r) (h : Delivery r w inputs) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) (t : State w) (bit : Bool)
    (returned : converse (n + 6) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
      (r.entered w d h.registered) = .ok .undef t)
    (live : t.cellAt c.cell = some ⟨some (.bool bit), true⟩) :
    r.remaining w d (n + 7) = .ok () {t.assign copy.delayed (.bool bit) with region := 0} := by
  rw [h.atCall d route n]
  simp only [M.bind_apply, returned, modifyState]
  exact copy.initialize {t with region := 0} bit live (n + 7)

/-- Resume the actual linked schedule through the host return and the late
declaration, without replacing the captured store or re-linking. -/
theorem LateCopy.resume (copy : LateCopy r) (h : Delivery r w) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    r.remaining w d (n + 7) = .ok () (copy.done h d) := by
  exact copy.resumeAfter h d route n _ _ (h.conversation d n) (h.live d)

/-- Redeliver the same handle after startup. The second write targets the
live cell again; the return reads the distinct snapshot taken between calls. -/
theorem LateCopy.second (copy : LateCopy r) (h : Delivery r w) (d : Display) (st : w.σ) (n : Nat) :
    let s := withHostState (copy.done h d) st
    s.cellAt c.cell = some ⟨some (.bool (!c.old)), true⟩ ∧
    s.cellAt copy.delayed = some ⟨some (.bool (!c.old)), true⟩ ∧
    RetainedCallback.invoke (n + 5) 0 s =
      .ok (.value (.prim (.bool (!c.old)))) (s.assign c.cell (.bool (!c.old))) := by
  intro s
  have live : s.cellAt c.cell = some ⟨some (.bool (!c.old)), true⟩ := by
    change ((h.written d).assign copy.delayed (.bool (!c.old))).cellAt c.cell = _
    rw [State.cellAt_assign_other _ _ _ _ copy.separate.symm, h.live]
  have initialized : s.cellAt copy.delayed = some ⟨some (.bool (!c.old)), true⟩ := by
    change ((h.written d).assign copy.delayed (.bool (!c.old))).cellAt copy.delayed = _
    have empty : (r.entered w d h.returned).cellAt copy.delayed = some ⟨none, true⟩ := copy.uninitialized
    rw [State.cellAt_assign_self, Delivery.written, State.cellAt_assign_other _ _ _ _ copy.separate, empty]
    rfl
  refine ⟨live, initialized, ?_⟩
  have called := invokeInitialized (s := s) c.present c.plain c.code c.capture live copy.capture
    copy.separate initialized c.args c.nt n
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := rfl
  change ((fromW (.handle 0) >>= fun fn => callFn (n + 5) fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, resolve, called]
  rfl

def LateCopy.Twice (copy : LateCopy r) (h : Delivery r w) (d : Display) (n : Nat) : Prop :=
  let first := r.entered w d h.calling
  let thrown := first.assign c.cell (.bool (!c.old))
  (attempt (RetainedCallback.invoke (n + 5) 0) >>= toldOf) first =
    .ok (.threw (.error .reference (diagnostic late))) thrown ∧
  readCell c.cell thrown = .ok (.bool (!c.old)) thrown ∧
  ∀ st : w.σ, let s := withHostState (copy.done h d) st
    let after := s.assign c.cell (.bool (!c.old))
    fromW (.handle 0) s = .ok (.obj c.fn) s ∧
    readCell c.fnCell s = .ok (.obj c.fn) s ∧
    readCell c.cell s = .ok (.bool (!c.old)) s ∧
    RetainedCallback.invoke (n + 5) 0 s = .ok (.value (.prim (.bool (!c.old)))) after ∧
    getProp (callFn n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after ∧
    readCell c.cell after = .ok (.bool (!c.old)) after

theorem LateCopy.twice (copy : LateCopy r) (h : Delivery r w) (d : Display)
    (spelling : d.render c.key = c.key.spelling) (n : Nat) : copy.Twice h d n := by
  refine ⟨?_, ?_, ?_⟩
  · rw [(r.first w d h.calling n).2]
    simp only [Exit.report, Error.raiseNative, h.opaqueReply, Error.prototype?]
    rfl
  · have bit : ((r.entered w d h.calling).assign c.cell (.bool (!c.old))).cellAt c.cell =
        some ⟨some (.bool (!c.old)), true⟩ := h.live d
    simp only [readCell, M.bind_apply, getState, bit]
    rfl
  intro st s after
  obtain ⟨live, _, second⟩ := copy.second h d st n
  have obj : after.objAt c.fn = some c.object := c.present
  have label : after.display.render c.key = c.key.spelling := spelling
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := by
    have different : c.fnCell ≠ c.cell := by
      intro eq
      have same := c.saved
      rw [eq, c.live] at same
      cases same
    have early : c.fnCell ≠ copy.delayed := by
      intro eq
      have same := c.saved
      rw [eq, copy.uninitialized] at same
      cases same
    change ((h.written d).assign copy.delayed (.bool (!c.old))).cellAt c.fnCell = _
    rw [State.cellAt_assign_other _ _ _ _ early, Delivery.written, State.cellAt_assign_other _ _ _ _ different]
    exact c.saved
  refine ⟨rfl, ?_, ?_, second, ?_, ?_⟩
  · simp only [readCell, M.bind_apply, getState, saved]; rfl
  · simp only [s, readCell, M.bind_apply, getState, live]; rfl
  · rw [readName obj c.plain c.field, label]
  · simp only [after, s, readCell, M.bind_apply, getState, State.cellAt_assign_self, live]; rfl

/-- Run both installed programs to completion, with the first delivery
inside registration and the second on its actual returned state. Only the
renamed scalar changes spelling; the callback's name remains observable. -/
theorem LateCopy.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (copy : LateCopy r) (h : Delivery r w)
    (route : hostFallback (r.atHost w [] h.registered) h.handle c.fn) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 7 + 2) initial.installed = .ok () (copy.done h []) ∧
    runProgram w d (n + 7 + 2) state.layout.installed = .ok () (copy.done h d) ∧
    copy.Twice h [] n ∧ copy.Twice h d n := by
  intro d
  obtain ⟨changed, published, source, output, _⟩ := r.fromLog accepted w (n + 7)
  have ne : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render c.key = c.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  exact ⟨changed, published, source.trans (copy.resume h [] route n), output.trans (copy.resume h d route n),
    copy.twice h [] rfl n, copy.twice h d stable n⟩

end EsmSplit.Approaches.Operations.DisplayMove

end
