module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.Fuel
public import EsmSplit.CoreJS.FreshPropertyWrite
public import EsmSplit.CoreJS.LinkedCells

public section

namespace CoreJS.FreshEnum

private def body (param : Name) (key value : JSString) : Expr :=
  .seq (.assign (.member (.var param) (.str key)) (.str value)) (.var param)

private def arrow (name : DisplayName) (param : Name) (key value : JSString) : Func :=
  .mk name .arrow false [param] [.ret (body param key value)]

open FreshPropertyWrite (literal allocate created)

private def funcObject (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", f.display.property)] }

private theorem arrow_makes (env : Env) (name : DisplayName) (param : Name) (k v : JSString) :
    makeFunc (W := w) env (arrow name param k v) =
      (alloc (funcObject env (arrow name param k v)) >>= fun a => pure (.obj a)) := rfl

private theorem enter (closed : Env) (name : DisplayName) (param : Name) (k v : JSString) (a : Addr) :
    enterFunction (W := w) (arrow name param k v) closed .undef [.obj a] =
      (newCell { value := some (.obj a), mutable := true } >>= fun c =>
        pure { closed with vars := (param, c) :: closed.vars }) := by
  simp [arrow, enterFunction, enterBlock, strictArgumentsBindings, newTargetBindings,
    parameterBindings, fixedParameterBindings, declare, varNamesOf, Stmt.varNames,
    lexDecls, funDecls, newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]

private theorem body_runs {s : State w} {o : Obj} {a c : Addr} (n : Nat)
    (env : Env) (param : Name) {key value : JSString} {name : String} (decodes : key.toString? = some name)
    (address : env.vars.lookup param = some c)
    (cell : s.cellAt c = some { value := some (.obj a), mutable := true })
    (obj : s.objAt a = some o) (hp : o.proto = none) (noProxy : o.proxy = none) (ha : o.props.lookup (.str name) = none)
    (ordinary : o.array = false) (noView : o.integerView = none) (ext : o.extensible = true) :
    evalExpr (n + 4) env (body param key value) s =
      (writeObj a (FreshPropertyWrite.insertField (.str name) (.str value))
        >>= fun _ => pure (Val.obj a)) s := by
  have read : readVar env param s = .ok (.obj a) s := by
    simp [readVar, address, M.bind_apply, getState, cell]; rfl
  have put := FreshPropertyWrite.setFrom_nullProto (callFn (n + 2)) (.str name) (.str value)
    obj hp noProxy ha ordinary noView ext
  have directProxy : inspectProxy (.obj a) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, obj, noProxy]
  have noProxyLookup : proxyLookup s a (.str name) = none := by
    cases count : s.objectCount with
    | zero => simp [proxyLookup, count, findOnPrototype]
    | succ n =>
      simp [proxyLookup, count, findOnPrototype, proxyLookupStep, propertyAt, obj, hp, ha, noProxy, noView]
  have inspectLookup : inspectProxyLookup a (.str name) s = .ok none s := by
    simp [inspectProxyLookup, noProxyLookup]
  have get : getNonProxyObj a s = .ok o s := by
    simp [getNonProxyObj, obj, noProxy]
  have dispatch :
      setFromWith (callFn (n + 2)) a (.obj a) (.str name) (.str value) s =
        setFrom (callFn (n + 2)) a (.obj a) (.str name) (.str value) s := by
    change setFromWithFuel proxySetDispatchLimit (callFn (n + 2)) a (.obj a) (.str name) (.str value) s = _
    rw [setFromWithFuel.eq_1]
    rw [setFromWithOutcomeFuel.eq_1]
    simp only [M.bind_apply, inspectLookup, directProxy, setFrom]
  simp only [body, evalExpr, evalTarget, pure_bind, bind_assoc, M.bind_apply, read, putRef,
    setProp, toKey_literal decodes, directProxy, get, noView]
  rw [dispatch]
  simp only [put]
  cases set : writeObj a (FreshPropertyWrite.insertField (.str name) (.str value)) s with
  | ok u t =>
    obtain ⟨_, h⟩ := writeObj_ok set
    cases h
    change readVar env param _ = _
    simp only [readVar, address, M.bind_apply, getState]
    change (match s.cellAt c with
      | some { value := some v, .. } => pure v
      | _ => throwErr .reference _) _ = _
    rw [cell]
  | _ => rfl

/-- A proof-only sequence consumes the same depth as a short-circuiting
self-read. Its first operand has no effects. -/
private def argument (padded : Bool) : Expr :=
  if padded then .seq .undef literal else literal

private theorem args (padded : Bool) (n : Nat) (env : Env) :
    evalArgs (W := w) (n + 5) env [argument padded] = (allocate >>= fun a => pure [Val.obj a]) := by
  cases padded <;> simp only [argument, evalArgs, literal, Expr.argument, evalExpr, evalProps,
    bind_assoc, pure_bind, allocate, Bool.false_eq_true, ↓reduceIte] <;> rfl

/-- Calling the allocated arrow binds its argument in a new cell, executes
the strict assignment and returns the object read from that cell. -/
private theorem call (n : Nat) (fname : DisplayName) (param : Name)
    {key value : JSString} {name : String} (decodes : key.toString? = some name)
    (env : Env) {s : State w} {a fn : Addr}
    (ho : s.objAt a = some { proto := none, props := [] })
    (hf : s.objAt fn = some (funcObject env (arrow fname param key value))) :
    callFn (n + 7) (.obj fn) .undef [.obj a] s =
      (newCell {value := some (.obj a), mutable := true} >>= fun _ =>
        writeObj a (FreshPropertyWrite.insertField (.str name) (.str value)) >>= fun _ =>
          pure (Val.obj a)) s := by
  let f := arrow fname param key value
  let closed := env.capture f.closes
  have dispatch : callFn (W := w) (n + 7) (.obj fn) .undef [.obj a] s =
      runLocalCall (execStmts (n + 6)) f closed .undef [.obj a] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, pure,
      M.bind_apply, getNonProxyObj, hf, Option.bind_some, funcObject, Option.isSome_none, Bool.false_eq_true, ↓reduceIte,
      Obj.proxy, ObjKind.proxy?, ObjKind.generator?]
    rfl
  rw [dispatch]
  change (enterFunction f closed .undef [.obj a] >>= fun inner =>
    execStmts (n + 6) inner [.ret (body param key value)] >>= Flow.functionResult) s = _
  rw [enter]
  simp only [M.bind_apply]
  cases allocates : newCell (W := w) { value := some (.obj a), mutable := true } s with
  | ok cell t =>
    let inner := {closed with vars := (param, cell) :: closed.vars}
    have eval := body_runs (value := value) n inner param decodes (by simp [inner]) (newCell_value allocates)
      ((newCell_ok allocates).2.objs _ _ ho) rfl rfl rfl rfl rfl rfl
    change ((continueBody (.ret <$> evalExpr (n + 4) inner (body param key value))
      (execStmts (n + 5) inner []) >>= Flow.functionResult) t) = _
    change (((evalExpr (n + 4) inner (body param key value) >>= fun v => pure (Flow.ret v))
      >>= fun flow => (match flow with | .normal => execStmts (n + 5) inner [] | other => pure other))
      >>= Flow.functionResult) t = _
    simp only [M.bind_apply, eval]
    cases writeObj a (FreshPropertyWrite.insertField (.str name) (.str value)) t <;> rfl
  | _ => rfl

private def expression (padded : Bool) (fname : DisplayName) (param : Name) (key value : JSString) : Expr :=
  .call (.func (arrow fname param key value)) [argument padded]

private def run (f : Func) (env : Env) (key : String) (value : JSString) : M w Val := do
  let _ ← alloc (funcObject env f)
  let a ← allocate
  let _ ← newCell { value := some (.obj a), mutable := true }
  writeObj a (FreshPropertyWrite.insertField (.str key) (.str value))
  pure (.obj a)

private theorem eval (padded : Bool) (n : Nat) (env : Env) (fname : DisplayName) (param : Name)
    {key value : JSString} {name : String} (decodes : key.toString? = some name) :
    evalExpr (W := w) (n + 8) env (expression padded fname param key value) =
      run (arrow fname param key value) env name value := by
  simp only [expression, evalExpr, directExprCall, arrow_makes,
    args padded (n + 2) env, bind_assoc, pure_bind, run]
  apply M.bind_congr_ok
  intro s fn t allocates
  simp only [M.bind_apply]
  cases allocatesReceiver : allocate t with
  | ok a final =>
    have receiver := created allocatesReceiver
    exact call n fname param decodes env receiver.object (receiver.extendsState.objs _ _ (alloc_objAt allocates))
  | _ => rfl

/-- Seven levels reach the body but cannot evaluate the assignment reference. -/
private theorem short (padded : Bool) (env : Env) (fname : DisplayName) (param : Name) (k v : JSString)
    {s t : State w} {result : Val} :
    evalExpr 7 env (expression padded fname param k v) s ≠ .ok result t := by
  intro finishes
  simp only [expression, evalExpr, directExprCall, arrow_makes, args padded 1 env, bind_assoc, pure_bind] at finishes
  obtain ⟨fn, s1, allocated, rest⟩ := bind_ok finishes
  obtain ⟨a, s2, allocatesReceiver, called⟩ := bind_ok rest
  have func := (created allocatesReceiver).extendsState.objs _ _ (alloc_objAt allocated)
  let f := arrow fname param k v
  let closed := env.capture f.closes
  have dispatch : callFn (W := w) 6 (.obj fn) .undef [.obj a] s2 =
      runLocalCall (execStmts 5) f closed .undef [.obj a] s2 := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, pure,
      M.bind_apply, getNonProxyObj, func, Option.bind_some, funcObject, Option.isSome_none, Bool.false_eq_true, ↓reduceIte,
      Obj.proxy, ObjKind.proxy?, ObjKind.generator?]
    rfl
  rw [dispatch] at called
  change (enterFunction f closed .undef [.obj a] >>= fun inner =>
    execStmts 5 inner [.ret (body param k v)] >>= Flow.functionResult) s2 = _ at called
  obtain ⟨inner, mid, _, done_⟩ := bind_ok called
  change Res.fuel = .ok result t at done_
  contradiction

private theorem frames (padded : Bool) (env : Env) (fname : DisplayName) (param : Name) {k value : JSString}
    {name : String} (decodes : k.toString? = some name) (fuel r : Nat) :
    Local r (fun _ => False) (evalExpr (W := w) fuel env (expression padded fname param k value)) := by
  if enough : 8 ≤ fuel then
    obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 8 := ⟨fuel - 8, by omega⟩
    rw [eval padded n env fname param decodes]
    refine (local_alloc _).bind' fun _ => ?_
    apply FreshPropertyWrite.local_allocate.bind
    rintro a ⟨s, t, hr, creates⟩
    have own := (created creates).region.trans hr
    exact (local_newCell _).bind' fun _ => (local_writeObj own _).bind' fun _ => local_pure _
  else
    intro s _ result t _ h
    rcases (mono (W := w) fuel 7 (by omega)).expr env _ s with exhausted | same
    · rw [h] at exhausted; contradiction
    · exact (short padded env fname param k value (same ▸ h)).elim

private theorem completes (padded : Bool) (env : Env) (fname : DisplayName) (param : Name) {k value : JSString}
    {name : String} (decodes : k.toString? = some name) (n : Nat) (s : State w) (hs : Sized s) :
    ∃ v final, evalExpr (n + 8) env (expression padded fname param k value) s = .ok v final ∧
      Sized final ∧ Extends s final := by
  rw [eval padded n env fname param decodes]
  obtain ⟨fn, s1, allocates, hs1, _⟩ := total_alloc (funcObject env (arrow fname param k value)) s hs
  obtain ⟨a, s2, allocatesReceiver, hs2, _⟩ := FreshPropertyWrite.total_allocate s1 hs1
  have receiver := created allocatesReceiver
  have first := (alloc_ok allocates).2
  have keep := first.trans receiver.extendsState
  have fresh := first.fresh receiver.fresh
  obtain ⟨c, s3, cell, hs3, _⟩ := total_newCell {value := some (.obj a), mutable := true} s2 hs2
  have keep3 := keep.trans (newCell_ok cell).2
  have outside : a.region ≠ 0 := receiver.region ▸ hs1.2.2
  let update := FreshPropertyWrite.insertField (.str name) (.str value)
  obtain ⟨_, final, hw, hfinal, _⟩ := total_modifyObj a (Obj.withWrite update) s3 hs3
  have kept := modifyObj_keeps a (Obj.withWrite update) keep3 fresh
  rw [hw] at kept
  refine ⟨.obj a, final, ?_, hfinal, kept⟩
  simp only [run, M.bind_apply, allocates, allocatesReceiver, cell, writeObj_of_region outside,
    show FreshPropertyWrite.insertField (.str name) (.str value) = update from rfl, hw]
  rfl

private def paddedArgument? : (e : Expr) → Option ((padded : Bool) ×' e = argument padded)
  | .obj [.proto .null] => some ⟨false, rfl⟩
  | .seq .undef (.obj [.proto .null]) => some ⟨true, rfl⟩
  | _ => none

/-- An inline arrow writes one string-valued member of a fresh null-prototype
argument, then returns the same parameter. The padded argument arises when
a linked-prefix certificate removes a read of the still-undefined self cell. -/
def check {promises : List HostPromise} (e : Expr) :
    Option (PLift (AllocatingInitializer promises e)) :=
  match e with
  | .call (.func (.mk fname .arrow false [p]
      [.ret (.seq (.assign (.member (.var target) (.str key)) (.str value)) (.var result))])) [arg] => do
    let ⟨padded, argEq⟩ ← paddedArgument? arg
    if same : target = p ∧ result = p then
      match h : key.toString? with
      | none => none
      | some name => some ⟨by
        obtain ⟨rfl, rfl⟩ := same
        subst arg
        exact ⟨fun _ _ r fuel env => frames padded env fname _ h fuel r, 8, fun _ _ fuel env s enough hs => by
          obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 8 := ⟨fuel - 8, by omega⟩
          exact completes padded env fname _ h n s hs⟩⟩
    else none
  | _ => none

/-- Preserve the callee, its captured environment, its argument and all body
effects. A checked undefined self cell selects the fallback at the same fuel
as the padded argument, including when the fallback itself exhausts or throws. -/
theorem eval_selfFallback (f : Func) (fallback : Expr) (env : Env) (name : Name)
    {c : Addr} (lk : env.vars.lookup name = some c) {s : State w}
    (selfCell : s.cellAt c = some ⟨some .undef, true⟩) (fuel : Nat) :
    evalExpr fuel env (.call (.func f) [.logical .or (.var name) fallback]) s =
      evalExpr fuel env (.call (.func f) [.seq .undef fallback]) s := by
  match fuel with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    simp only [evalExpr, directExprCall, M.bind_apply]
    cases made : makeFunc (W := w) env f f.display s with
    | ok fn t =>
      have keeps := makeFunc_keeps (W := w) env f (Extends.refl s)
      rw [made] at keeps
      have atCell := keeps.cells _ _ selfCell
      have read : readVar env name t = .ok .undef t := by
        simp [readVar, lk, M.bind_apply, getState, atCell]; rfl
      have arg : evalExpr (n + 1) env (.logical .or (.var name) fallback) t =
          evalExpr (n + 1) env (.seq .undef fallback) t := by
        cases n with
        | zero => rfl
        | succ n =>
          rw [evalExpr, evalExpr]
          change ((readVar env name >>= _) t) = _
          simp only [M.bind_apply, read]; rfl
      simp only [evalArgs, Expr.argument, M.bind_apply, arg, Bool.false_eq_true, ↓reduceIte, pure_bind]
    | _ => rfl

end CoreJS.FreshEnum
