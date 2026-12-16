module

public import Operations.CallbackStartup
public import Operations.MachineCheckpoint

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink DisplayWriter
open RetainedCallback (withHostState)

variable {state : GraphState} {valueName callback late : Name} {k : Nat} {param : Option Name}
  {c : Checked state valueName callback (.tdz late) (some k) param} {r : Registration c}

open CallbackStartup (startupFuel)

variable {w : World}

/-- The actual initializer runs in its own region and copies the surviving
store. A second delivery must read through the separate late capture. -/
theorem LateCopy.continueWith {tail} (copy : LateCopy r tail) (s : State w) (bit : Bool)
    (live : s.cellAt c.cell = some ⟨some (.bool bit), true⟩) (n : Nat) :
    Machine.runUnits true (n + 8) r.rest s = Machine.runUnits true (n + 8) tail {s.assign copy.delayed (.bool bit) with region := 0} := by
  let inner := {s with region := copy.id + 1}
  have read : readVar copy.env copy.source inner = .ok (.bool bit) inner := by
    have here : inner.cellAt c.cell = some ⟨some (.bool bit), true⟩ := live
    simp only [readVar, copy.fromLive, M.bind_apply, getState, here]
    rfl
  unfold inner at read
  rw [copy.rest, Machine.runUnits]
  simp only [CoreJS.inRegion, M.bind_apply, modifyState]
  erw [SharedPrefix.aliasInitializer read .let_ copy.localName n]
  simp only [initVar, copy.intoLate, M.bind_apply]
  rfl

theorem LateCopy.initialize (copy : LateCopy r) (s : State w) (bit : Bool)
    (live : s.cellAt c.cell = some ⟨some (.bool bit), true⟩) (n : Nat) :
    Machine.runUnits true (n + 8) r.rest s = .ok () {s.assign copy.delayed (.bool bit) with region := 0} :=
  copy.continueWith s bit live n

variable {c : Checked state valueName callback (.tdz late) (some k)} {r : Registration c}

open CoreJS.Machine in
/-- Call (#sec-call), with an ordinary, zero-argument closure. Assignment
precedes GetBindingValue (#sec-declarative-environment-records-getbindingvalue-n-s)
whether the late capture is still in TDZ or already initialized. -/
private theorem writerCall {s : State w} {old : Bool}
    (obj : s.objAt c.fn = some c.object) (live : s.cellAt c.cell = some ⟨some (.bool old), true⟩)
    (n : Nat) :
    Machine.call true (deliveryFuel n) (.obj c.fn) .undef [] s =
      readVar {c.closed with this := .undef} late (s.assign c.cell (.bool (!c.old))) := by
  let f := writerFor c.key c.scalar.spelling c.old (.tdz late) none c.guarded c.site
  let inner := {c.closed with this := Val.undef}
  have enter : enterFunction f c.closed .undef [] .undef s = .ok inner s := by
    unfold f
    simp only [enterFunction, strictArgumentsBindings, newTargetBindings, c.args, c.nt, Bool.and_false,
      Bool.false_eq_true, ↓reduceIte]
    rfl
  have dispatch : Machine.call true (deliveryFuel n) (.obj c.fn) .undef [] s =
      suspendingLocalCall (Machine.call true (n + 26)) (Machine.run true (n + 26)) f c.closed .undef [] s := by
    simp only [deliveryFuel, Machine.call, Machine.dispatch, continuation?, getState, obj, Option.bind_some,
      c.code, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, c.plain,
      M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rfl
  have write : writeVar inner c.scalar.spelling (.bool (!c.old)) s =
      .ok () (s.assign c.cell (.bool (!c.old))) := by
    simp only [writeVar, inner, c.capture, M.bind_apply, getState, live]
    rfl
  rw [dispatch]
  change ((enterFunction f c.closed .undef [] >>= fun env =>
    (Machine.run true (n + 26) (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult) s) = _
  rw [M.bind_apply, enter]
  simp only [M.bind_apply, f, writerFor, writer, Func.body, Exit.tail]
  erw [machineBody (rhs := .bool (!c.old)) (fun _ _ => rfl) write late (n + 11)]
  simp only [M.bind_apply]
  cases readVar inner late (s.assign c.cell (.bool (!c.old))) <;> rfl

def invokeWriter (n : Nat) : M w Told :=
  runRequest (deliveryFuel n) (.call (.handle 0) (.prim .undef) [])

/-- The exported closure is handed out once. A handler can call it before
answering the registration, catching the TDZ exception after the write. -/
theorem Registration.first (r : Registration c) (w : World) (d : Display) (st : w.σ) (n : Nat) :
    let s := r.entered w d st
    toW (.obj c.fn) (r.atHost w d st) = .ok (.handle 0) s ∧
    (attempt (invokeWriter n) >>= toldOf) s =
      (Exit.tdz late).report (s.assign c.cell (.bool (!c.old))) := by
  intro s
  have fresh : (r.atHost w d st).world.handed = #[] := c.fresh
  refine ⟨by simp [toW, fresh, s, Registration.entered]; rfl, ?_⟩
  obtain ⟨a, bound, uninit⟩ := c.pending
  have other : a ≠ c.cell := by
    intro eq
    subst a
    have live := c.live
    simp [live] at uninit
  let after := s.assign c.cell (.bool (!c.old))
  have called : Machine.call true (deliveryFuel n) (.obj c.fn) .undef [] s =
      Error.raiseNative .reference (diagnostic late) after := by
    rw [writerCall (s := s) (c := c) c.present c.live]
    have empty : s.cellAt a = some ⟨none, true⟩ := uninit
    simp only [readVar, bound, M.bind_apply, getState, State.cellAt_assign_other _ _ _ _ other, empty]
    rfl
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := rfl
  change (attempt (fromW (.handle 0) >>= fun fn => Machine.call true (deliveryFuel n) fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) >>= toldOf) s = _
  change _ = (Exit.tdz late).report after
  simp only [attempt, M.bind_apply, resolve, called, Exit.report]
  cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : after.heap[after.region]? <;>
    simp only [Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal]

def Delivery.written (h : Delivery r w) (d : Display) : State w :=
  (r.entered w d h.returned).assign c.cell (.bool (!c.old))

theorem Delivery.conversation (h : Delivery r w) (d : Display) (n : Nat) :
    Machine.converse true (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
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

/-- EvaluateCall (#sec-evaluatecall) on the checked link, immediately
before the job checkpoint. Only a normal reply reaches the suffix. -/
theorem Delivery.atCall {c : Checked state valueName callback (.tdz late) (some k) param}
    {r : Registration c} {inputs : List WVal} {propagate : Bool}
    (h : Delivery r w inputs propagate) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    beforeJobs w d (startupFuel n) state.installed =
      ((Machine.converse true (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
        >>= fun _ => do
          modifyState fun t => {t with region := 0}
          Machine.runUnits true (startupFuel n) r.rest) (r.entered w d h.registered)) := by
  let t := r.atHost w d h.registered
  have saved : t.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := c.saved
  have read : readVar r.env r.arg t = .ok (.obj c.fn) t := by
    simp only [readVar, r.target, M.bind_apply, getState, saved]
    rfl
  have hand : toW (.obj c.fn) t = .ok (.handle 0) (r.entered w d h.registered) := by
    have fresh : (r.atHost w d h.registered).world.handed = #[] := c.fresh
    simp [toW, t, fresh, Registration.entered]
    rfl
  have pre := CallbackStartup.prefixRun c.startup w d (n + 36)
  unfold through at pre
  simp only [beforeJobs, M.bind_apply, link_from_probe c.link w d]
  rw [← List.take_append_drop k (unitsOf c.link.linked), r.suffix, MachineExchange.append]
  simp only [M.bind_apply]
  erw [pre]
  rw [Machine.runUnits]
  have call := CallbackStartup.dispatchStmt (h.lookupHost d) read route hand n
  simp only [CoreJS.inRegion, M.bind_apply, modifyState]
  erw [call]
  simp only [M.bind_apply]
  cases Machine.converse true (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
    (r.entered w d h.registered) <;> rfl

/-- Resume the actual linked schedule through the host return and the late
declaration, without replacing the captured store or re-linking. -/
theorem LateCopy.resumeAfter {c : Checked state valueName callback (.tdz late) (some k) param}
    {r : Registration c} {inputs : List WVal} (copy : LateCopy r) (h : Delivery r w inputs) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) (t : State w) (bit : Bool)
    (returned : Machine.converse true (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
      (r.entered w d h.registered) = .ok .undef t)
    (live : t.cellAt c.cell = some ⟨some (.bool bit), true⟩) :
    beforeJobs w d (startupFuel n) state.installed = .ok () {t.assign copy.delayed (.bool bit) with region := 0} := by
  rw [h.atCall d route n]
  simp only [M.bind_apply, returned, modifyState]
  erw [copy.initialize {t with region := 0} bit live (n + 33)]
  rfl

/-- The empty queue at this checkpoint makes the production drain a no-op. -/
theorem LateCopy.resume (copy : LateCopy r) (h : Delivery r w) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    Machine.runProgram true w d (startupFuel n) state.installed = .ok () (copy.done h d) := by
  rw [MachineCheckpoint.finish, copy.resumeAfter h d route n _ _ (h.conversation d n) (h.live d)]
  rfl

/-- Redeliver the same handle after startup. The second write targets the
live cell again; the return reads the distinct snapshot taken between calls. -/
theorem LateCopy.second (copy : LateCopy r) (h : Delivery r w) (d : Display) (st : w.σ) (n : Nat) :
    let s := withHostState (copy.done h d) st
    s.cellAt c.cell = some ⟨some (.bool (!c.old)), true⟩ ∧
    s.cellAt copy.delayed = some ⟨some (.bool (!c.old)), true⟩ ∧
    invokeWriter n s =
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
  have called : Machine.call true (deliveryFuel n) (.obj c.fn) .undef [] s =
      .ok (.bool (!c.old)) (s.assign c.cell (.bool (!c.old))) := by
    rw [writerCall (s := s) (c := c) c.present live]
    simp only [readVar, copy.capture, M.bind_apply, getState,
      State.cellAt_assign_other _ _ _ _ copy.separate, initialized]
    rfl
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := rfl
  change ((fromW (.handle 0) >>= fun fn => Machine.call true (deliveryFuel n) fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, resolve, called]
  rfl

def LateCopy.Twice (copy : LateCopy r) (h : Delivery r w) (d : Display) (n : Nat) : Prop :=
  let first := r.entered w d h.calling
  let thrown := first.assign c.cell (.bool (!c.old))
  (attempt (invokeWriter n) >>= toldOf) first =
    .ok (.threw (.error .reference (diagnostic late))) thrown ∧
  readCell c.cell thrown = .ok (.bool (!c.old)) thrown ∧
  ∀ st : w.σ, let s := withHostState (copy.done h d) st
    let after := s.assign c.cell (.bool (!c.old))
    fromW (.handle 0) s = .ok (.obj c.fn) s ∧
    readCell c.fnCell s = .ok (.obj c.fn) s ∧
    readCell c.cell s = .ok (.bool (!c.old)) s ∧
    invokeWriter n s = .ok (.value (.prim (.bool (!c.old)))) after ∧
    getProp (Machine.call true n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after ∧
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
  · rw [readNameWith obj c.plain c.field, label]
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
    Machine.runProgram true w [] (startupFuel n) initial.installed = .ok () (copy.done h []) ∧
    Machine.runProgram true w d (startupFuel n) state.layout.installed = .ok () (copy.done h d) ∧
    copy.Twice h [] n ∧ copy.Twice h d n := by
  intro d
  rw [← (GraphState.applyAll_context accepted).1]
  have ne : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render c.key = c.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  refine ⟨?_, ?_, copy.resume h [] route n,
    (CallbackStartup.copyLayoutRun copy (by simp) w d n).symm.trans (copy.resume h d route n),
    copy.twice h [] rfl n, copy.twice h d stable n⟩
  · simpa [Display.render, d] using c.changed
  · have layout := state.orderedLinks c.ordered
    obtain ⟨names, output, source, dest, perm⟩ := layout.sameExports w
    rw [exports, link_from_probe c.link w [], readExports, c.resolved] at source
    cases source
    obtain ⟨pair, _⟩ := layout
    exact ⟨_, output, ⟨c.link.forWorld w [], c.resolved⟩,
      published_of_exports pair.after d dest, perm, c.exported, c.callable⟩

end EsmSplit.Approaches.Operations.DisplayMove

end
