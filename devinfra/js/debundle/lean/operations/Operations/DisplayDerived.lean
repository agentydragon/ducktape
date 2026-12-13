module

public import Operations.DisplayTwo
public import EsmSplit.CoreJS.Frame

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink DisplayWriter
open RetainedCallback (withHostState)

variable {w : World} {s : State w}

/-- A real parameter allocates a fresh binding in the current region. -/
def frame (s : State w) (row : Array CoreJS.Binding) (bit : Bool) : State w :=
  {s with cells := s.cells.set! s.region (row.push ⟨some (.bool bit), true⟩)}

def store (s : State w) (row : Array CoreJS.Binding) (cell : Addr) (bit : Bool) :=
  (frame s row bit).assign cell (.bool bit)

variable {row : Array CoreJS.Binding} {cell : Addr} {old : Bool}

theorem frame_keeps (region : s.cells[s.region]? = some row) {a : Addr} {b : CoreJS.Binding}
    (bound : s.cellAt a = some b) (bit : Bool) : (frame s row bit).cellAt a = some b := by
  rw [frame, cellAt_push region]
  split
  · next eq => subst a; simp [State.cellAt, region] at bound
  · exact bound

/-- Both the abrupt and normal paths retain the assignment. Every other
previously bound cell keeps its identity and contents. -/
theorem survives (region : s.cells[s.region]? = some row)
    (live : s.cellAt cell = some ⟨some (.bool old), true⟩) (bit : Bool) :
    (store s row cell bit).cellAt cell = some ⟨some (.bool bit), true⟩ ∧
    ∀ a b, a ≠ cell → s.cellAt a = some b → (store s row cell bit).cellAt a = some b := by
  constructor
  · rw [store, State.cellAt_assign_self, frame_keeps region live]
    rfl
  · intro a b ne bound
    rw [store, State.cellAt_assign_other _ _ _ _ ne, frame_keeps region bound]

def request (n : Nat) (bit : Bool) : M w Told :=
  perform (callFn n) (construct n) hostCode []
    (.call (.handle 0) (.prim .undef) [.prim (.bool bit)])

variable {state : GraphState} {valueName callback late param : Name} {k : Nat}
  {c : Checked state valueName callback (.tdz late) (some k) (some param)} {r : Registration c}

/-- The parameter must not shadow either lexical capture. Region checks
ensure the two allocations are defined, including the post-startup call. -/
structure Derived (copy : LateCopy r) where
  target : param ≠ c.scalar.spelling
  result : param ≠ late
  firstRow : Array CoreJS.Binding
  active : c.ready.cells[r.id + 1]? = some firstRow
  root : 0 < c.ready.cells.size

variable {copy : LateCopy r}

/-- The late read may throw or return normally, but both executions have
already copied the argument into the same captured address. -/
theorem Derived.call (e : Derived copy) (obj : s.objAt c.fn = some c.object)
    (region : s.cells[s.region]? = some row)
    (live : s.cellAt c.cell = some ⟨some (.bool old), true⟩)
    {value : Option Val} (delayed : s.cellAt copy.delayed = some ⟨value, true⟩)
    (bit : Bool) (n : Nat) :
    let after := store s row c.cell bit
    callFn (n + 5) (.obj c.fn) .undef [.bool bit] s =
      match value with
      | none => .throw (.error .reference (diagnostic late)) after
      | some v => .ok v after := by
  let f := writerFor c.key c.scalar.spelling c.old (.tdz late) (some param)
  let addr : Addr := ⟨s.region, row.size⟩
  let inner := {c.closed with this := Val.undef, vars := (param, addr) :: c.closed.vars}
  let t := frame s row bit
  have get : getNonProxyObj c.fn s = .ok c.object s := by simp [getNonProxyObj, obj, c.plain]
  have dispatch : callFn (n + 5) (.obj c.fn) .undef [.bool bit] s =
      runLocalCall (execStmts (n + 4)) f c.closed .undef [.bool bit] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, obj, Option.bind_some, c.plain, get, c.code]
    rfl
  have enter : enterFunction f c.closed .undef [.bool bit] .undef s = .ok inner t := by
    simp only [f, enterFunction, strictArgumentsBindings, newTargetBindings, c.args, c.nt,
      Bool.and_false, Bool.false_eq_true, ↓reduceIte]
    simp [writerFor, Exit.tail, enterBlock, parameterBindings, fixedParameterBindings, declare,
      varNamesOf, Stmt.varNames, lexDecls, funDecls, newCells, pure_bind, Func.kind, Func.params,
      Func.body, FuncKind.isArrow]
    change ((newCell ⟨some (.bool bit), true⟩ >>= fun a =>
      pure {c.closed with this := Val.undef, vars := (param, a) :: c.closed.vars}) s) = _
    simp only [M.bind_apply, newCell, region]
    rfl
  have argument : t.cellAt addr = some ⟨some (.bool bit), true⟩ := by
    simp only [t, frame, cellAt_push region, addr, ↓reduceIte]
  have read : readVar inner param t = .ok (.bool bit) t := by
    simp only [readVar, inner, List.lookup, beq_self_eq_true, M.bind_apply, getState, argument]
    rfl
  have here : t.cellAt c.cell = some ⟨some (.bool old), true⟩ := frame_keeps region live bit
  let after := store s row c.cell bit
  have write : execStmt (n + 3) inner (.expr (.assign (.var c.scalar.spelling) (.var param))) t =
      .ok .normal after := by
    change (((readVar inner param >>= fun v => writeVar inner c.scalar.spelling v >>= fun _ =>
      pure v) >>= fun _ => pure Flow.normal) t) = _
    simp only [M.bind_apply, read]
    simp only [writeVar, inner, List.lookup, beq_eq_false_iff_ne.mpr e.target.symm,
      c.capture, M.bind_apply, getState, here]
    rfl
  have kept : after.cellAt copy.delayed = some ⟨value, true⟩ :=
    (survives region live bit).2 _ _ copy.separate delayed
  rw [dispatch]
  change ((enterFunction f c.closed .undef [.bool bit] >>= fun env =>
    execStmts (n + 4) env f.body >>= Flow.functionResult) s) = _
  rw [M.bind_apply, enter]
  change ((continueBody (execStmt (n + 3) inner (.expr (.assign (.var c.scalar.spelling) (.var param))))
    (execStmts (n + 3) inner [.ret (.var late)]) >>= Flow.functionResult) t) = _
  simp only [continueBody, M.bind_apply, write]
  change (((readVar inner late >>= fun v => pure (Flow.ret v)) >>= fun flow =>
    match flow with
    | .normal => execStmts (n + 2) inner []
    | other => pure other) >>= Flow.functionResult) after = _
  cases value <;> simp only [readVar, inner, List.lookup, beq_eq_false_iff_ne.mpr e.result.symm,
    copy.capture, M.bind_apply, getState, kept] <;> rfl

structure Evidence (state : GraphState) where
  valueName : Name
  callback : Name
  late : Name
  param : Name
  k : Nat
  checked : Checked state valueName callback (.tdz late) (some k) (some param)
  site : Registration checked
  snapshot : LateCopy site
  derived : Derived snapshot

/-- Discover both public names by address. The schedule must end in a
registration and a copy. Recheck the complete function and all captures
against the linked graph, including the declaration owned by the rename. -/
def derive (state : GraphState) : Except String (Evidence state) := do
  let link ← checkLink state.installed
  let names ← EntryExports.resolve state.installed.entry link.linked
  let units := unitsOf link.linked
  let k := units.length - 2
  let [(_, .expr (.call (.prim (.globalRef _) []) [.var arg]), env),
       (_, .decl .let_ _ (.var source), init)] := units.drop k
    | throw "expected registration followed by a lexical copy"
  let some cell := init.vars.lookup source | throw "missing copy source"
  let some fnCell := env.vars.lookup arg | throw "missing registration argument"
  let some (valueName, _) := names.find? (·.2 == cell) | throw "unpublished copy source"
  let some (callback, _) := names.find? (·.2 == fnCell) | throw "unpublished callback"
  let some ⟨some (.obj fn), _⟩ := link.ready.cellAt fnCell | throw "expected a hoisted callback"
  let some obj := link.ready.objAt fn | throw "missing callback"
  let some (.closure (.mk _ _ _ [param] [_, .ret (.var late)]) _ _) := obj.code
    | throw "expected a unary writer returning a binding"
  let checked ← check state valueName callback (.tdz late) (some k) (some param)
  let site ← registration checked
  let snapshot ← lateCopy site
  let ⟨target⟩ ← verify (param ≠ checked.scalar.spelling) "shadowed write"
  let ⟨result⟩ ← verify (param ≠ late) "shadowed read"
  let ⟨some firstRow, active⟩ := inspectValue (checked.ready.cells[site.id + 1]?)
    | throw "missing registration region"
  let ⟨root⟩ ← verify (0 < checked.ready.cells.size) "missing root region"
  return ⟨valueName, callback, late, param, k, checked, site, snapshot, ⟨target, result, firstRow, active, root⟩⟩

variable {first : Bool}

def Derived.thrown {propagate : Bool} (e : Derived copy)
    (h : Delivery r w [.prim (.bool first)] propagate) (d : Display) :=
  store (r.entered w d h.calling) e.firstRow c.cell first

def Derived.done (e : Derived copy) (h : Delivery r w [.prim (.bool first)]) (d : Display) :=
  {(withHostState (e.thrown h d) h.returned).assign copy.delayed (.bool first) with region := 0}

theorem Derived.early {propagate : Bool} (e : Derived copy)
    (h : Delivery r w [.prim (.bool first)] propagate) (d : Display) (n : Nat) :
    (attempt (request (n + 5) first) >>= toldOf) (r.entered w d h.calling) =
      .ok (.threw (.error .reference (diagnostic late))) (e.thrown h d) := by
  let s := r.entered w d h.calling
  have called : callFn (n + 5) (.obj c.fn) .undef [.bool first] s =
      .throw (.error .reference (diagnostic late)) (e.thrown h d) :=
    e.call (s := s) c.present e.active c.live copy.uninitialized first n
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := rfl
  change (attempt (fromW (.handle 0) >>= fun fn => callFn (n + 5) fn .undef [.bool first] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) >>= toldOf) s = _
  simp only [attempt, M.bind_apply, resolve, called]
  rfl

theorem Derived.retained (e : Derived copy) (h : Delivery r w [.prim (.bool first)]) (d : Display) :
    (e.thrown h d).cellAt c.cell = some ⟨some (.bool first), true⟩ ∧
    (e.done h d).cellAt c.cell = some ⟨some (.bool first), true⟩ ∧
    (e.done h d).cellAt copy.delayed = some ⟨some (.bool first), true⟩ := by
  obtain ⟨written, kept⟩ := survives (s := r.entered w d h.calling) e.active c.live first
  refine ⟨written, ?_, ?_⟩
  · change ((e.thrown h d).assign copy.delayed (.bool first)).cellAt c.cell = _
    rw [State.cellAt_assign_other _ _ _ _ copy.separate.symm]
    exact written
  · change ((e.thrown h d).assign copy.delayed (.bool first)).cellAt copy.delayed = _
    rw [State.cellAt_assign_self, thrown, kept _ _ copy.separate copy.uninitialized]
    rfl

theorem Derived.resume (e : Derived copy) (h : Delivery r w [.prim (.bool first)]) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    r.remaining w d (n + 7) = .ok () (e.done h d) := by
  exact copy.resumeAfter h d route n _ first
    (h.conversationAfter d n (e.thrown h d) rfl (e.early h d n)) (e.retained h d).1

def Derived.Observations (e : Derived copy) (h : Delivery r w [.prim (.bool first)])
    (d : Display) (n : Nat) : Prop :=
  let entered := r.entered w d h.calling
  let thrown := e.thrown h d
  (attempt (request (n + 5) first) >>= toldOf) entered =
    .ok (.threw (.error .reference (diagnostic late))) thrown ∧
  readCell c.cell thrown = .ok (.bool first) thrown ∧
  ∀ (second : Bool) (st : w.σ), let s := withHostState (e.done h d) st
    fromW (.handle 0) s = .ok (.obj c.fn) s ∧
    readCell c.fnCell s = .ok (.obj c.fn) s ∧
    readCell c.cell s = .ok (.bool first) s ∧
    ∃ after, request (n + 5) second s = .ok (.value (.prim (.bool first))) after ∧
      readCell c.cell after = .ok (.bool second) after ∧
      getProp (callFn n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after ∧
      after.cellAt copy.delayed = some ⟨some (.bool first), true⟩

theorem Derived.observe (e : Derived copy) (h : Delivery r w [.prim (.bool first)])
    (d : Display) (spelling : d.render c.key = c.key.spelling) (n : Nat) : e.Observations h d n := by
  obtain ⟨early, live, snapshot⟩ := e.retained h d
  refine ⟨e.early h d n, ?_, ?_⟩
  · simp only [readCell, M.bind_apply, getState, early]; rfl
  intro second st s
  have here : s.cellAt c.cell = some ⟨some (.bool first), true⟩ := live
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := rfl
  have size : s.cells.size = c.ready.cells.size := by
    simp [s, done, thrown, store, frame, State.assign, withHostState, Registration.entered,
      Registration.atHost, linkState, Array.set!_eq_setIfInBounds]
  have valid : s.region < s.cells.size := by rw [size]; exact e.root
  have region := Array.getElem?_eq_getElem valid
  let after := store s s.cells[s.region] c.cell second
  have called : callFn (n + 5) (.obj c.fn) .undef [.bool second] s = .ok (.bool first) after :=
    e.call (s := s) c.present region here snapshot second n
  obtain ⟨written, kept⟩ := survives region here second
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := by
    have different : c.fnCell ≠ c.cell := by
      intro eq
      have same := c.saved
      rw [eq, c.live] at same
      cases same
    have separate : c.fnCell ≠ copy.delayed := by
      intro eq
      have same := c.saved
      rw [eq, copy.uninitialized] at same
      cases same
    change ((e.thrown h d).assign copy.delayed (.bool first)).cellAt c.fnCell = _
    rw [State.cellAt_assign_other _ _ _ _ separate]
    exact (survives (s := r.entered w d h.calling) e.active c.live first).2 _ _ different c.saved
  refine ⟨resolve, ?_, ?_, after, ?_, ?_, ?_, kept _ _ copy.separate snapshot⟩
  · simp only [readCell, M.bind_apply, getState, saved]; rfl
  · simp only [readCell, M.bind_apply, getState, here]; rfl
  · change ((fromW (.handle 0) >>= fun fn => callFn (n + 5) fn .undef [.bool second] >>= fun v =>
      toW v >>= fun out => pure (Told.value out)) s) = _
    simp only [M.bind_apply, resolve, called]
    rfl
  · simp only [after, readCell, M.bind_apply, getState, written]; rfl
  · have obj : after.objAt c.fn = some c.object := c.present
    have label : after.display.render c.key = c.key.spelling := spelling
    rw [readName obj c.plain c.field, label]

/-- A checked operation log, with both export names and the registration
site derived from the linked syntax. No result or argument value is baked
into the checker. -/
theorem Evidence.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (e : Evidence state) (h : Delivery e.site w [.prim (.bool first)])
    (route : hostFallback (e.site.atHost w [] h.registered) h.handle e.checked.fn) (n : Nat) :
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    d.render e.checked.scalar ≠ Display.render [] e.checked.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (e.valueName, e.checked.cell) ∈ input ∧ (e.callback, e.checked.fnCell) ∈ input) ∧
    e.site.env.vars.lookup e.site.arg = some e.checked.fnCell ∧
    e.checked.closed.vars.lookup e.checked.scalar.spelling = some e.checked.cell ∧
    e.snapshot.env.vars.lookup e.snapshot.source = some e.checked.cell ∧
    runProgram w [] (n + 7 + 2) initial.installed = .ok () (e.derived.done h []) ∧
    runProgram w d (n + 7 + 2) state.layout.installed = .ok () (e.derived.done h d) ∧
    e.derived.Observations h [] n ∧ e.derived.Observations h d n := by
  intro d
  obtain ⟨changed, published, source, output⟩ := e.site.linked accepted w (n + 7)
  have ne : e.checked.key ≠ e.checked.scalar :=
    fun eq => e.checked.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render e.checked.key = e.checked.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  exact ⟨changed, published, e.site.target, e.checked.capture, e.snapshot.fromLive,
    source.trans (e.derived.resume h [] route n),
    output.trans (e.derived.resume h d route n), e.derived.observe h [] rfl n, e.derived.observe h d stable n⟩

end EsmSplit.Approaches.Operations.DisplayMove

end
