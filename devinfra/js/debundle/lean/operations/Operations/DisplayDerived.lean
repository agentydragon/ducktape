module

public import Operations.DisplayTwo
public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.Machine

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink DisplayWriter
open RetainedCallback (withHostState)

variable {w : World} {s : State w}

/-- A real parameter allocates a fresh binding in the current region. -/
def frameValue (s : State w) (row : Array CoreJS.Binding) (arg : Val) : State w :=
  {s with cells := s.cells.set! s.region (row.push ⟨some arg, true⟩)}

def frame (s : State w) (row : Array CoreJS.Binding) (bit : Bool) :=
  frameValue s row (.bool bit)

def store (s : State w) (row : Array CoreJS.Binding) (cell : Addr) (bit : Bool) :=
  (frame s row bit).assign cell (.bool bit)

variable {row : Array CoreJS.Binding} {cell : Addr} {old : Bool}

theorem frameValue_keeps (region : s.cells[s.region]? = some row) {a : Addr} {b : CoreJS.Binding}
    (bound : s.cellAt a = some b) (arg : Val) : (frameValue s row arg).cellAt a = some b := by
  rw [frameValue, cellAt_push region]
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
  · rw [store, State.cellAt_assign_self, frame, frameValue_keeps region live]
    rfl
  · intro a b ne bound
    rw [store, State.cellAt_assign_other _ _ _ _ ne, frame, frameValue_keeps region bound]

/-- ECMA-262 Call (#sec-call) via the retained handle. This performs one
request, without a job checkpoint. The checked writer is an ordinary
function; the exact final stores below preserve even a nonempty job queue. -/
def issue (n : Nat) (arg : Primitive) : M w Told :=
  perform (Machine.call true n) (fun fn args => Machine.construct true n fn fn args) hostCode []
    (.call (.handle 0) (.prim .undef) [.prim arg])

/-- One dispatch, up to eleven steps for the optional guard, fourteen
for assignment and return, then the terminal check. A sufficient bound,
never extra fuel supplied by the runner. -/
def deliveryFuel (n : Nat) := n + 27

def request (n : Nat) (bit : Bool) : M w Told := issue n (.bool bit)

variable {state : GraphState} {valueName callback late param : Name} {k : Nat}
  {c : Checked state valueName callback (.tdz late) (some k) (some param)} {r : Registration c}

/-- The parameter must not shadow either lexical capture. Region checks
ensure the two allocations are defined, including the post-startup call. -/
structure Derived {tail : List LinkedUnit} (copy : LateCopy r tail) where
  target : param ≠ c.scalar.spelling
  result : param ≠ late
  firstRow : Array CoreJS.Binding
  active : c.ready.cells[r.id + 1]? = some firstRow
  root : 0 < c.ready.cells.size

variable {tail : List LinkedUnit} {copy : LateCopy r tail}

private def localEnv (closed : Env) (param : Name) (addr : Addr) : Env :=
  {closed with this := Val.undef, vars := (param, addr) :: closed.vars}

private theorem readParam {closed : Env} (region : s.cells[s.region]? = some row) (arg : Val) :
    let t := frameValue s row arg
    readVar (localEnv closed param ⟨s.region, row.size⟩) param t = .ok arg t := by
  simp only [readVar, localEnv, List.lookup, beq_self_eq_true, M.bind_apply, getState,
    frameValue, cellAt_push region, ↓reduceIte]
  rfl

private theorem bindWriter (region : s.cells[s.region]? = some row) (arg : Val) :
    enterFunction (writerFor c.key c.scalar.spelling c.old (.tdz late) (some param) c.guarded c.site)
      c.closed .undef [arg] .undef s =
      .ok (localEnv c.closed param ⟨s.region, row.size⟩) (frameValue s row arg) := by
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, c.args, c.nt,
    Bool.and_false, Bool.false_eq_true, ↓reduceIte]
  cases c.guarded <;> simp [writerFor, failGuard, Exit.tail, enterBlock,
    parameterBindings, fixedParameterBindings, declare,
    varNamesOf, Stmt.varNames, lexDecls, funDecls, newCells, pure_bind, Func.kind, Func.params,
    Func.body, FuncKind.isArrow]
  all_goals change ((newCell ⟨some arg, true⟩ >>= fun a =>
    pure {c.closed with this := Val.undef, vars := (param, a) :: c.closed.vars}) s) = _
  all_goals simp only [M.bind_apply, newCell, region]
  all_goals rfl

private theorem enterWriter (obj : s.objAt c.fn = some c.object)
    (region : s.cells[s.region]? = some row) (arg : Val) (n : Nat) :
    callFn (n + 6) (.obj c.fn) .undef [arg] s =
      (execStmts (n + 5) (localEnv c.closed param ⟨s.region, row.size⟩)
        (writerFor c.key c.scalar.spelling c.old (.tdz late) (some param) c.guarded c.site).body >>=
          Flow.functionResult) (frameValue s row arg) := by
  let f := writerFor c.key c.scalar.spelling c.old (.tdz late) (some param) c.guarded c.site
  have get : getNonProxyObj c.fn s = .ok c.object s := by simp [getNonProxyObj, obj, c.plain]
  have dispatch : callFn (n + 6) (.obj c.fn) .undef [arg] s =
      runLocalCall (callFn (n + 5)) (execStmts (n + 5)) f c.closed .undef [arg] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, obj, Option.bind_some, c.plain, get, c.code]
    rfl
  rw [dispatch]
  change ((enterFunction f c.closed .undef [arg] >>= fun env =>
    execStmts (n + 5) env f.body >>= Flow.functionResult) s) = _
  rw [M.bind_apply, bindWriter (c := c) region]

/-- The late read may throw or return normally, but both executions have
already copied the argument into the same captured address. -/
theorem Derived.call (e : Derived copy) (obj : s.objAt c.fn = some c.object)
    (region : s.cells[s.region]? = some row)
    (live : s.cellAt c.cell = some ⟨some (.bool old), true⟩)
    {value : Option Val} (delayed : s.cellAt copy.delayed = some ⟨value, true⟩)
    (bit : Bool) (n : Nat) :
    let after := store s row c.cell bit
    callFn (n + 6) (.obj c.fn) .undef [.bool bit] s =
      match value with
      | none => Error.raiseNative .reference (diagnostic late) after
      | some v => .ok v after := by
  let addr : Addr := ⟨s.region, row.size⟩
  let inner := {c.closed with this := Val.undef, vars := (param, addr) :: c.closed.vars}
  let t := frameValue s row (.bool bit)
  have read : readVar inner param t = .ok (.bool bit) t := readParam region _
  have here : t.cellAt c.cell = some ⟨some (.bool old), true⟩ := frameValue_keeps region live (.bool bit)
  let after := store s row c.cell bit
  have write (m : Nat) : execStmt (m + 3) inner (.expr (.assign (.var c.scalar.spelling) (.var param))) t =
      .ok .normal after := by
    change (((readVar inner param >>= fun v => writeVar inner c.scalar.spelling v >>= fun _ =>
      pure v) >>= fun _ => pure Flow.normal) t) = _
    simp only [M.bind_apply, read]
    simp only [writeVar, inner, List.lookup, beq_eq_false_iff_ne.mpr e.target.symm,
      c.capture, M.bind_apply, getState, here]
    rfl
  have kept : after.cellAt copy.delayed = some ⟨value, true⟩ :=
    (survives region live bit).2 _ _ copy.separate delayed
  have body (m : Nat) :
      (execStmts (m + 4) inner [.expr (.assign (.var c.scalar.spelling) (.var param)),
        .ret (.var late)] >>= Flow.functionResult) t =
        match value with
        | none => Error.raiseNative .reference (diagnostic late) after
        | some v => .ok v after := by
    change ((continueBody (execStmt (m + 3) inner (.expr (.assign (.var c.scalar.spelling) (.var param))))
      (execStmts (m + 3) inner [.ret (.var late)]) >>= Flow.functionResult) t) = _
    simp only [continueBody, M.bind_apply, write]
    change (((readVar inner late >>= fun v => pure (Flow.ret v)) >>= fun flow =>
      match flow with
      | .normal => execStmts (m + 2) inner []
      | other => pure other) >>= Flow.functionResult) after = _
    cases value <;> simp only [readVar, inner, List.lookup, beq_eq_false_iff_ne.mpr e.result.symm,
      copy.capture, M.bind_apply, getState, kept] <;> try rfl
    cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row' : after.heap[after.region]? <;>
      simp only [Error.raiseNative, hp, M.bind_apply, alloc, row', throwErr, throwVal, diagnostic]
  rw [enterWriter (c := c) obj region]
  cases c.guarded
  · cases value <;> exact body (n + 1)
  · have skip : execStmt (n + 4) inner (failGuard param) t = .ok .normal t := by
      simp only [failGuard, execStmt, evalExpr, inner, List.lookup, beq_self_eq_true,
        Option.isNone_some, Bool.false_eq_true, ↓reduceIte, M.bind_apply, read]
      rfl
    change ((continueBody (execStmt (n + 4) inner (failGuard param))
      (execStmts (n + 4) inner [.expr (.assign (.var c.scalar.spelling) (.var param)),
        .ret (.var late)]) >>= Flow.functionResult) t) = _
    simp only [continueBody, M.bind_apply, skip]
    cases value <;> exact body n

open CoreJS.Machine in
private theorem machineWriter (obj : s.objAt c.fn = some c.object)
    (region : s.cells[s.region]? = some row) (arg : Val) (n : Nat) :
    Machine.call true (n + 1) (.obj c.fn) .undef [arg] s =
      ((Machine.run true n (.stmts (localEnv c.closed param ⟨s.region, row.size⟩)
        (writerFor c.key c.scalar.spelling c.old (.tdz late) (some param) c.guarded c.site).body, [])
          >>= Ret.flow?) >>= Flow.functionResult) (frameValue s row arg) := by
  let f := writerFor c.key c.scalar.spelling c.old (.tdz late) (some param) c.guarded c.site
  have dispatch : Machine.call true (n + 1) (.obj c.fn) .undef [arg] s =
      suspendingLocalCall (Machine.call true n) (Machine.run true n) f c.closed .undef [arg] s := by
    simp only [Machine.call, Machine.dispatch, continuation?, getState, obj, Option.bind_some, c.code,
      dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, c.plain,
      M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rfl
  rw [dispatch]
  change ((enterFunction f c.closed .undef [arg] >>= fun env =>
    (Machine.run true n (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult) s) = _
  rw [M.bind_apply, bindWriter (c := c) region]

section
open CoreJS.Machine

private theorem machineRead {env : Env} {name : Name} {v : Val}
    (read : readVar env name s = .ok v s) (k : List Frame) (n : Nat) :
    Machine.run true (n + 1) (.expr env (.var name), k) s =
      Machine.run true n (.ret (.val v), k) s := by
  change ((Next.over k <$> guarded (do give (.val (← readVar env name)))) >>= Machine.run true n) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
  rfl

private theorem machineGuard {env : Env} {arg : Val} {addr : Addr}
    (bound : env.vars.lookup param = some addr)
    (read : readVar env param s = .ok arg s)
    {kind : Val} (typed : unop s .typeof arg = .ok kind)
    (ss : List CoreJS.Stmt) (n : Nat) :
    Machine.run true (n + 4) (.stmts env (failGuard param :: ss), []) s =
      Machine.run true n (.ret (.val kind),
        [.binaryLeft env .strictEq (.str "string"), .iteTest env (.throw (.var param)) (.block []),
          .stmtsRest env ss]) s := by
  let k : List Frame := [.binaryLeft env .strictEq (.str "string"),
    .iteTest env (.throw (.var param)) (.block []), .stmtsRest env ss]
  change ((Next.over k <$> guarded (if (env.vars.lookup param).isNone then give (.val (.str "undefined"))
    else do
      let v ← readVar env param
      give (.val (← lift (unop (← getState) .typeof v))))) >>= Machine.run true n) s = _
  simp only [bound, Option.isNone_some, Bool.false_eq_true, ↓reduceIte, map_eq_pure_bind, guarded,
    attempt, M.bind_apply, read, getState, typed]
  rfl

private theorem machineBody {env : Env} {target : Name} {bit : Bool} {t : State w}
    (read : readVar env param s = .ok (.bool bit) s)
    (write : writeVar env target (.bool bit) s = .ok () t)
    (late : Name) (n : Nat) :
    Machine.run true (n + 15) (.stmts env [.expr (.assign (.var target) (.var param)),
      .ret (.var late)], []) s =
      (readVar env late >>= fun v => pure (.flow (.ret v))) t := by
  let k : List Frame := [.exprStmt, .stmtsRest env [.ret (.var late)]]
  change Machine.run true (n + 10) (.expr env (.var param), .assignPut env (.name target) :: k) s = _
  rw [machineRead read]
  change ((Next.over k <$> guarded (do
    writeVar env target (.bool bit)
    give (.val (.bool bit)))) >>= Machine.run true (n + 8)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  change Machine.run true (n + 4) (.expr env (.var late), [.retStmt, .stmtsRest env []]) t = _
  let rest : List Frame := [.retStmt, .stmtsRest env []]
  change ((Next.over rest <$> guarded (do give (.val (← readVar env late)))) >>=
    Machine.run true (n + 3)) t = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases readVar env late t <;> rfl

private theorem machineBit {env : Env} {target : Name} {bit : Bool} {t : State w} {addr : Addr}
    (bound : env.vars.lookup param = some addr)
    (read : readVar env param s = .ok (.bool bit) s)
    (write : writeVar env target (.bool bit) s = .ok () t)
    (late : Name) (guard : Bool) (n : Nat) :
    Machine.run true (n + 26) (.stmts env ((if guard then [failGuard param] else []) ++
      [.expr (.assign (.var target) (.var param)), .ret (.var late)]), []) s =
      (readVar env late >>= fun v => pure (.flow (.ret v))) t := by
  cases guard
  · exact machineBody read write late (n + 11)
  · simp only [↓reduceIte, List.cons_append, List.nil_append]
    rw [machineGuard bound read (kind := .str "boolean") rfl]
    exact machineBody read write late n

end

/-- GetBindingValue (#sec-declarative-environment-records-getbindingvalue-n-s)
runs after the write, including when the late binding is still uninitialized.
The same body handles the first and subsequent deliveries. -/
theorem Derived.machineCall (e : Derived copy) (obj : s.objAt c.fn = some c.object)
    (region : s.cells[s.region]? = some row)
    (live : s.cellAt c.cell = some ⟨some (.bool old), true⟩)
    {value : Option Val} (delayed : s.cellAt copy.delayed = some ⟨value, true⟩)
    (bit : Bool) (n : Nat) :
    let after := store s row c.cell bit
    Machine.call true (deliveryFuel n) (.obj c.fn) .undef [.bool bit] s =
      match value with
      | none => Error.raiseNative .reference (diagnostic late) after
      | some v => .ok v after := by
  let addr : Addr := ⟨s.region, row.size⟩
  let inner := localEnv c.closed param addr
  let t := frameValue s row (.bool bit)
  have read : readVar inner param t = .ok (.bool bit) t := readParam region _
  have here : t.cellAt c.cell = some ⟨some (.bool old), true⟩ := frameValue_keeps region live (.bool bit)
  let after := store s row c.cell bit
  have write : writeVar inner c.scalar.spelling (.bool bit) t = .ok () after := by
    simp only [writeVar, inner, localEnv, List.lookup, beq_eq_false_iff_ne.mpr e.target.symm,
      c.capture, M.bind_apply, getState, here]
    rfl
  have kept : after.cellAt copy.delayed = some ⟨value, true⟩ :=
    (survives region live bit).2 _ _ copy.separate delayed
  have bound : inner.vars.lookup param = some addr := by simp [inner, localEnv]
  have returned : Machine.call true (deliveryFuel n) (.obj c.fn) .undef [.bool bit] s =
      readVar inner late after := by
    rw [deliveryFuel, machineWriter (c := c) obj region]
    simp only [M.bind_apply, writerFor, Func.body, Exit.tail]
    erw [machineBit bound read write late c.guarded n]
    simp only [M.bind_apply]
    cases readVar inner late after <;> rfl
  rw [returned]
  cases value <;> simp only [readVar, inner, localEnv, List.lookup, beq_eq_false_iff_ne.mpr e.result.symm,
    copy.capture, M.bind_apply, getState, kept] <;> rfl

/-- The guard throws the actual string parameter, before either lexical access. -/
theorem Checked.raise (guard : c.guarded = true) (obj : s.objAt c.fn = some c.object)
    (region : s.cells[s.region]? = some row) (reason : JSString) (n : Nat) :
    Machine.call true (deliveryFuel n) (.obj c.fn) .undef [.str reason] s =
      .throw (.str reason) (frameValue s row (.str reason)) := by
  let addr : Addr := ⟨s.region, row.size⟩
  let inner := localEnv c.closed param addr
  let t := frameValue s row (.str reason)
  have read : readVar inner param t = .ok (.str reason) t := readParam region _
  have bound : inner.vars.lookup param = some addr := by simp [inner, localEnv]
  let ss : List CoreJS.Stmt := [.expr (.assign (.var c.scalar.spelling) (.var param)), .ret (.var late)]
  have stop : Machine.run true (n + 26) (.stmts inner (failGuard param :: ss), []) t = .throw (.str reason) t := by
    rw [machineGuard bound read (kind := .str "string") rfl]
    change Machine.run true (n + 17) (.expr inner (.var param), [.throwStmt, .stmtsRest inner ss]) t = _
    rw [machineRead read]
    rfl
  rw [deliveryFuel, machineWriter (c := c) obj region, guard]
  rw [M.bind_apply, M.bind_apply]
  simp only [writerFor, Func.body, ↓reduceIte, List.cons_append, List.nil_append, Exit.tail]
  rw [stop]

structure Evidence (state : GraphState) (tail : List LinkedUnit := []) where
  valueName : Name
  callback : Name
  late : Name
  param : Name
  k : Nat
  checked : Checked state valueName callback (.tdz late) (some k) (some param)
  site : Registration checked
  snapshot : LateCopy site tail
  derived : Derived snapshot

/-- Discover both public names by address. The schedule must end in a
registration and a copy. Recheck the complete function and all captures
against the linked graph, including the declaration owned by the rename. -/
def deriveWithTail (state : GraphState) (extra : Nat) : Except String (Σ rest, Evidence state rest) := do
  let link ← checkLink state.installed
  let names ← EntryExports.resolve state.installed.entry link.linked
  let units := unitsOf link.linked
  let k := units.length - (2 + extra)
  let (_, .expr (.call (.prim (.globalRef _) []) [.var arg]), env) ::
       (_, .decl .let_ _ (.var source), init) :: _ := units.drop k
    | throw "expected registration followed by a lexical copy"
  let some cell := init.vars.lookup source | throw "missing copy source"
  let some fnCell := env.vars.lookup arg | throw "missing registration argument"
  let some (valueName, _) := names.find? (·.2 == cell) | throw "unpublished copy source"
  let some (callback, _) := names.find? (·.2 == fnCell) | throw "unpublished callback"
  let some ⟨some (.obj fn), _⟩ := link.ready.cellAt fnCell | throw "expected a hoisted callback"
  let some obj := link.ready.objAt fn | throw "missing callback"
  let some (.closure (.mk _ _ _ [param] body _) _ _) := obj.code
    | throw "expected a unary writer returning a binding"
  let .ret (.var late) :: rest := body.reverse | throw "expected a returned binding"
  let checked ← check state valueName callback (.tdz late) (some k) (some param) (rest.length == 2)
  let site ← registration checked
  let ⟨rest, snapshot⟩ ← splitCopy site
  let ⟨target⟩ ← verify (param ≠ checked.scalar.spelling) "shadowed write"
  let ⟨result⟩ ← verify (param ≠ late) "shadowed read"
  let ⟨some firstRow, active⟩ := inspectValue (checked.ready.cells[site.id + 1]?)
    | throw "missing registration region"
  let ⟨root⟩ ← verify (0 < checked.ready.cells.size) "missing root region"
  return ⟨rest, valueName, callback, late, param, k, checked, site, snapshot, ⟨target, result, firstRow, active, root⟩⟩

def derive (state : GraphState) : Except String (Evidence state) := do
  let ⟨[], e⟩ ← deriveWithTail state 0 | throw "expected a final lexical copy"
  return e

variable {first : Bool}

def Derived.thrown {propagate : Bool} (e : Derived copy)
    (h : Delivery r w [.prim (.bool first)] propagate) (d : Display) :=
  store (r.entered w d h.calling) e.firstRow c.cell first

def Derived.done (e : Derived copy) (h : Delivery r w [.prim (.bool first)]) (d : Display) :=
  {(withHostState (e.thrown h d) h.returned).assign copy.delayed (.bool first) with region := 0}

theorem Derived.early {propagate : Bool} (e : Derived copy)
    (h : Delivery r w [.prim (.bool first)] propagate) (d : Display) (n : Nat) :
    (attempt (request (deliveryFuel n) first) >>= toldOf) (r.entered w d h.calling) =
      .ok (.threw (.error .reference (diagnostic late))) (e.thrown h d) := by
  let s := r.entered w d h.calling
  have called : Machine.call true (deliveryFuel n) (.obj c.fn) .undef [.bool first] s =
      .throw (.error .reference (diagnostic late)) (e.thrown h d) := by
    rw [e.machineCall (s := s) c.present e.active c.live copy.uninitialized first n]
    simp only [Error.raiseNative, h.opaqueReply, Error.prototype?]
    rfl
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := rfl
  change (attempt (fromW (.handle 0) >>= fun fn => Machine.call true (deliveryFuel n) fn .undef [.bool first] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) >>= toldOf) s = _
  simp only [attempt, M.bind_apply, resolve, called]
  rfl

/-- Both host turns on the suspending machine, with the same checked
request used for redelivery. Propagation preserves the store at the throw. -/
theorem Derived.conversation {propagate : Bool} (e : Derived copy)
    (h : Delivery r w [.prim (.bool first)] propagate) (d : Display) (n : Nat) :
    Machine.converse true (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
      (r.entered w d h.registered) =
      if propagate then .throw (.error .reference (diagnostic late)) (withHostState (e.thrown h d) h.returned)
      else .ok .undef (withHostState (e.thrown h d) h.returned) := by
  let run (m : Nat) := perform (W := w) (Machine.call true m)
    (fun f args => Machine.construct true m f f args) hostCode []
  exact h.twoTurns d (run (deliveryFuel n)) (run (n + 26)) (Machine.converse true (n + 26) hostCode [])
    (e.thrown h d) rfl (e.early h d n)

/-- The linked prefix and suffix in Delivery.atCall still use the synchronous
runner. Only the checked writer, at the respective sufficient bounds, can
replace its conversation here; no equality is claimed at low fuel. -/
theorem Derived.atRegistration {propagate : Bool} (e : Derived copy)
    (h : Delivery r w [.prim (.bool first)] propagate) (d : Display) (n : Nat) :
    converse (n + 7) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
      (r.entered w d h.registered) =
      Machine.converse true (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
        (r.entered w d h.registered) := by
  rw [e.conversation h d n]
  apply h.conversationAfter d (n + 1) (e.thrown h d) rfl
  let t := r.entered w d h.calling
  have same : callFn (n + 6) (.obj c.fn) .undef [.bool first] t =
      Machine.call true (deliveryFuel n) (.obj c.fn) .undef [.bool first] t := by
    rw [e.call (s := t) c.present e.active c.live copy.uninitialized first n,
      e.machineCall (s := t) c.present e.active c.live copy.uninitialized first n]
  have resolve : fromW (.handle 0) t = .ok (.obj c.fn) t := rfl
  have early := e.early h d n
  let observe (call : Call w) := (attempt (fromW (.handle 0) >>= fun fn => call fn .undef [.bool first] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) >>= toldOf) t
  change observe (Machine.call true (deliveryFuel n)) = _ at early
  change observe (callFn (n + 6)) = _
  simp only [observe, attempt, M.bind_apply, resolve, same] at early ⊢
  exact early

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

theorem Derived.savedAfter (e : Derived copy) (h : Delivery r w [.prim (.bool first)]) (d : Display) :
    (e.done h d).cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := by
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

variable {copy : LateCopy r}

theorem Derived.resume (e : Derived copy) (h : Delivery r w [.prim (.bool first)]) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    r.remaining w d (n + 8) = .ok () (e.done h d) := by
  exact copy.resumeAfter h d route (n + 1) _ first
    ((e.atRegistration h d n).trans (e.conversation h d n)) (e.retained h d).1

def Derived.Observations (e : Derived copy) (h : Delivery r w [.prim (.bool first)])
    (d : Display) (n : Nat) : Prop :=
  let entered := r.entered w d h.calling
  let thrown := e.thrown h d
  (attempt (request (deliveryFuel n) first) >>= toldOf) entered =
    .ok (.threw (.error .reference (diagnostic late))) thrown ∧
  readCell c.cell thrown = .ok (.bool first) thrown ∧
  ∀ (second : Bool) (st : w.σ), let s := withHostState (e.done h d) st
    fromW (.handle 0) s = .ok (.obj c.fn) s ∧
    readCell c.fnCell s = .ok (.obj c.fn) s ∧
    readCell c.cell s = .ok (.bool first) s ∧
    ∃ after, request (deliveryFuel n) second s = .ok (.value (.prim (.bool first))) after ∧
      readCell c.cell after = .ok (.bool second) after ∧
      getProp (Machine.call true n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after ∧
      after.cellAt copy.delayed = some ⟨some (.bool first), true⟩

/-- A post-startup delivery always resolves the retained handle. Its
parameter allocation grows the current region, never the set of regions. -/
structure Ready (copy : LateCopy r) (s : State w) (first current : Bool) : Prop where
  live : s.cellAt c.cell = some ⟨some (.bool current), true⟩
  snapshot : s.cellAt copy.delayed = some ⟨some (.bool first), true⟩
  saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩
  held : s.world.handed[0]? = some c.fn
  obj : s.objAt c.fn = some c.object
  label : s.display.render c.key = c.key.spelling
  valid : s.region < s.cells.size

theorem Derived.ready (e : Derived copy) (h : Delivery r w [.prim (.bool first)])
    (d : Display) (spelling : d.render c.key = c.key.spelling) (st : w.σ) :
    Ready copy (withHostState (e.done h d) st) first first := by
  let s := withHostState (e.done h d) st
  obtain ⟨_, live, snapshot⟩ := e.retained h d
  have size : s.cells.size = c.ready.cells.size := by
    simp [s, done, thrown, store, frame, frameValue, State.assign, withHostState, Registration.entered,
      Registration.atHost, linkState, Array.set!_eq_setIfInBounds]
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := e.savedAfter h d
  have valid : s.region < s.cells.size := by rw [size]; exact e.root
  exact ⟨live, snapshot, saved, rfl, c.present, spelling, valid⟩

theorem Derived.step (e : Derived copy) (ready : Ready copy s first old) (bit : Bool) (n : Nat) :
    ∃ after, request (deliveryFuel n) bit s = .ok (.value (.prim (.bool first))) after ∧
      Ready copy after first bit ∧
      readCell c.cell after = .ok (.bool bit) after ∧
      getProp (Machine.call true n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after := by
  have region := Array.getElem?_eq_getElem ready.valid
  have valid := ready.valid
  let after := store s s.cells[s.region] c.cell bit
  have called : Machine.call true (deliveryFuel n) (.obj c.fn) .undef [.bool bit] s = .ok (.bool first) after :=
    e.machineCall ready.obj region ready.live ready.snapshot bit n
  obtain ⟨written, kept⟩ := survives region ready.live bit
  have distinct : c.fnCell ≠ c.cell := by
    intro eq
    have same := c.saved
    rw [eq, c.live] at same
    cases same
  have valid : after.region < after.cells.size := by
    simpa [after, store, frame, frameValue, State.assign, Array.set!_eq_setIfInBounds] using ready.valid
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := by simp [fromW, ready.held]
  have next : Ready copy after first bit :=
    ⟨written, kept _ _ copy.separate ready.snapshot, kept _ _ distinct ready.saved,
      ready.held, ready.obj, ready.label, valid⟩
  refine ⟨after, ?_, next, ?_, ?_⟩
  · change ((fromW (.handle 0) >>= fun fn => Machine.call true (deliveryFuel n) fn .undef [.bool bit] >>= fun v =>
      toW v >>= fun out => pure (Told.value out)) s) = _
    simp only [M.bind_apply, resolve, called]
    rfl
  · simp only [readCell, M.bind_apply, getState, next.live]; rfl
  · rw [readNameWith next.obj c.plain c.field, next.label]

/-- Use the real host request at each step. A throw stops the bind and
carries its store out of the sequence. -/
def deliverValues (fuel : Nat) : List Primitive → M w (List Told)
  | [] => pure []
  | arg :: rest => do
    let reply ← issue fuel arg
    let replies ← deliverValues fuel rest
    pure (reply :: replies)

/-- A failing request after any successful prefix receives the exact
prefix store. No suffix can roll it back or replace the thrown state. -/
theorem deliver_stops {fuel : Nat} {prior : List Primitive} {replies : List Told}
    {before final : State w} {reason : Val} {arg : Primitive}
    (completed : deliverValues fuel prior s = .ok replies before)
    (raised : issue fuel arg before = .throw reason final) (later : List Primitive) :
    deliverValues fuel (prior ++ arg :: later) s = .throw reason final := by
  induction prior generalizing s replies with
  | nil =>
    change Res.ok [] s = _ at completed
    cases completed
    simp only [List.nil_append, deliverValues, M.bind_apply, raised]
  | cons x xs ih =>
    cases call : issue fuel x s <;> simp only [deliverValues, M.bind_apply, call] at completed
    case ok reply next =>
      cases rest : deliverValues fuel xs next <;> rw [rest] at completed
      case ok values t =>
        change Res.ok (reply :: values) t = _ at completed
        cases completed
        simp only [List.cons_append, deliverValues, M.bind_apply, call, ih rest]
      all_goals contradiction
    all_goals contradiction

def deliver (fuel : Nat) (bits : List Bool) : M w (List Told) :=
  deliverValues fuel (bits.map Primitive.bool)

/-- The failed request pushes one parameter, preserving the whole prefix
store. The host sees that exact exception through the normal catch boundary. -/
theorem Ready.failure (ready : Ready copy s first old) (guard : c.guarded = true)
    (reason : JSString) (n : Nat) :
    let final := frameValue s (getElem s.cells s.region ready.valid) (.str reason)
    issue (deliveryFuel n) (.str reason) s = .throw (.str reason) final ∧
    (attempt (issue (deliveryFuel n) (.str reason)) >>= toldOf) s =
      .ok (.threw (.prim (.str reason))) final ∧
    Ready copy final first old := by
  intro final
  have region := Array.getElem?_eq_getElem ready.valid
  have resolve : fromW (.handle 0) s = .ok (.obj c.fn) s := by simp [fromW, ready.held]
  have failed : issue (deliveryFuel n) (.str reason) s = .throw (.str reason) final := by
    change ((fromW (.handle 0) >>= fun fn => Machine.call true (deliveryFuel n) fn .undef [.str reason] >>= fun v =>
      toW v >>= fun out => pure (Told.value out)) s) = _
    simp only [M.bind_apply, resolve, Checked.raise (c := c) guard ready.obj region]
    rfl
  refine ⟨failed, ?_, frameValue_keeps region ready.live _, frameValue_keeps region ready.snapshot _,
    frameValue_keeps region ready.saved _, ready.held, ready.obj, ready.label, ?_⟩
  · rw [M.attempt_bind_apply, failed]
    rfl
  · simpa [final, frameValue, Array.set!_eq_setIfInBounds] using ready.valid

/-- The state on each edge is the starting state of the next call. -/
def Steps (copy : LateCopy r) (first : Bool) (n : Nat) :
    List Bool → State w → State w → Prop
  | [], s, final => final = s
  | bit :: rest, s, final => ∃ after,
    request (deliveryFuel n) bit s = .ok (.value (.prim (.bool first))) after ∧
    Ready copy after first bit ∧
    readCell c.cell after = .ok (.bool bit) after ∧
    getProp (Machine.call true n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after ∧
    Steps copy first n rest after final

/-- Measure each returned snapshot and the live export after the call.
Comparing only the final state would miss overwritten arguments. -/
def record (fuel : Nat) (cell : Addr) : List Bool → M w (List (Bool × Bool))
  | [] => pure []
  | bit :: rest => do
    let .value (.prim (.bool result)) ← request fuel bit
      | unknown "expected a Boolean callback result"
    let .bool current ← readCell cell | unknown "expected a Boolean export"
    let more ← record fuel cell rest
    pure ((result, current) :: more)

theorem Steps.recorded {n : Nat} {bits : List Bool} {final : State w}
    (steps : Steps copy first n bits s final) :
    record (deliveryFuel n) c.cell bits s = .ok (bits.map fun bit => (first, bit)) final := by
  induction bits generalizing s with
  | nil =>
    change final = s at steps
    cases steps
    rfl
  | cons bit rest ih =>
    obtain ⟨after, call, _, written, _, tail⟩ := steps
    rw [record]
    simp only [M.bind_apply, call, written, ih tail]
    rfl

theorem Derived.sequence (e : Derived copy) (ready : Ready copy s first old)
    (bits : List Bool) (n : Nat) :
    ∃ final, deliver (deliveryFuel n) bits s =
        .ok (bits.map fun _ => Told.value (.prim (.bool first))) final ∧
      Steps copy first n bits s final ∧
      Ready copy final first (bits.foldl (fun _ bit => bit) old) := by
  induction bits generalizing s old with
  | nil => exact ⟨s, rfl, rfl, ready⟩
  | cons bit rest ih =>
    obtain ⟨after, call, next, written, label⟩ := e.step ready bit n
    obtain ⟨final, run, steps, last⟩ := ih next
    refine ⟨final, ?_, ⟨after, call, next, written, label, steps⟩, last⟩
    change ((request (deliveryFuel n) bit >>= fun reply =>
      deliver (deliveryFuel n) rest >>= fun replies => pure (reply :: replies)) s) = _
    simp only [M.bind_apply, call, run]
    rfl

theorem Derived.observe (e : Derived copy) (h : Delivery r w [.prim (.bool first)])
    (d : Display) (spelling : d.render c.key = c.key.spelling) (n : Nat) : e.Observations h d n := by
  refine ⟨e.early h d n, ?_, ?_⟩
  · simp only [readCell, M.bind_apply, getState, (e.retained h d).1]; rfl
  intro second st s
  have ready : Ready copy s first first := e.ready h d spelling st
  obtain ⟨_, _, steps, _⟩ := e.sequence ready [second] n
  obtain ⟨after, call, next, written, label, _⟩ := steps
  refine ⟨?_, ?_, ?_, after, call, written, label, next.snapshot⟩
  · simp [fromW, ready.held]
  · simp only [readCell, M.bind_apply, getState, ready.saved]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.live]; rfl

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
    runProgram w [] (n + 8 + 2) initial.installed = .ok () (e.derived.done h []) ∧
    runProgram w d (n + 8 + 2) state.layout.installed = .ok () (e.derived.done h d) ∧
    e.derived.Observations h [] n ∧ e.derived.Observations h d n := by
  intro d
  obtain ⟨changed, published, source, output⟩ := e.site.linked accepted w (n + 8)
  have ne : e.checked.key ≠ e.checked.scalar :=
    fun eq => e.checked.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render e.checked.key = e.checked.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  exact ⟨changed, published, e.site.target, e.checked.capture, e.snapshot.fromLive,
    source.trans (e.derived.resume h [] route n),
    output.trans (e.derived.resume h d route n), e.derived.observe h [] rfl n, e.derived.observe h d stable n⟩

end EsmSplit.Approaches.Operations.DisplayMove

end
