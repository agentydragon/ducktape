module

public import EsmSplit.CoreJS.FreshEnum
public import EsmSplit.CoreJS.GuardedPropertyWrite
public import EsmSplit.CoreJS.PropertyReadFootprint
public import EsmSplit.CoreJS.ReadyCompletion

public section

namespace CoreJS.OrdinaryEnum

/-- The leaves and comma nodes of the lowered return expression. ESTree
lowering balances long comma sequences, so the proof follows that tree. -/
inductive Body where
  | receiver
  | field (key : String) (value : JSString)
  | numeric (key : String) (value : Float)
  | seq (left right : Body)

@[expose] def Body.expr (param : Name) : Body → Expr
  | .receiver => .var param
  | .field key value => .assign (.member (.var param) (.str (.text key))) (.str value)
  | .numeric key value => .assign (.member (.var param)
      (.assign (.member (.var param) (.str (.text key))) (.num value))) (.str (.text key))
  | .seq left right => .seq (left.expr param) (right.expr param)

@[expose] def Body.keys : Body → List String
  | .receiver => []
  | .field key _ => [key]
  | .numeric key value => [key, Num.toString value]
  | .seq left right => left.keys ++ right.keys

@[expose] def Body.depth : Body → Nat
  | .receiver => 1
  | .field .. => 3
  | .numeric .. => 5
  | .seq left right => max left.depth right.depth + 1

@[expose] def Body.result (a : Addr) : Body → Val
  | .receiver => .obj a
  | .field _ value => .str value
  | .numeric key _ => .str (.text key)
  | .seq _ right => right.result a

/-- The exact writes in source order, including CoreJS's enumeration revision. -/
@[expose] def Body.update (a : Addr) : Body → State w → State w
  | .receiver, s => s
  | .field key value, s => s.withOwnData a key (.str value)
  | .numeric key value, s => (s.withOwnData a key (.num value)).withOwnData a (Num.toString value) (.str key)
  | .seq left right, s => right.update a (left.update a s)

/-- Only these first-written keys must be absent, on this receiver and its
immediate null-terminated prototype. No other descriptor is constrained. -/
structure OpenKeys (s : State w) (a c : Addr) (keys : List String) : Prop where
  cell : s.cellAt c = some ⟨some (.obj a), true⟩
  region : a.region ≠ 0
  receiver : ∃ o, s.objAt a = some o ∧ o.proto = some objectProto ∧
    o.extensible = true ∧ o.array = false ∧ o.integerView = none ∧ o.proxy = none ∧ ∀ key ∈ keys, o.props.lookup (.str key) = none
  prototype : ∃ p, s.objAt objectProto = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧
    ∀ key ∈ keys, p.props.lookup (.str key) = none

private theorem write {s : State w} {a c : Addr} {key : String} {rest : List String}
    (h : OpenKeys s a c (key :: rest)) (distinct : key ∉ rest) (v : Val) (call : Call w) :
    setProp call (.obj a) (.str (.text key)) v s = .ok () (s.withOwnData a key v) ∧
      OpenKeys (s.withOwnData a key v) a c rest := by
  obtain ⟨cell, region, ⟨o, obj, parent, frozen, array, noView, ordinary, own⟩, ⟨p, proto, root, rootView, rootOrdinary, inherited⟩⟩ := h
  have absent : hasProp (.str key) (.obj a) s = .ok (.bool false) s := by
    have footprint : AbsentProperty s a objectProto key :=
      ⟨⟨o, obj, parent, noView, ordinary, own _ List.mem_cons_self⟩,
        ⟨p, proto, root, rootView, rootOrdinary, inherited _ List.mem_cons_self⟩⟩
    exact (footprint.observe (by decide) call).2
  have ordinaryMiss : missingIntegerIndexOwner s a (.str key) = none := by
    unfold missingIntegerIndexOwner
    split
    · cases s.objectCount with
      | zero => rfl
      | succ n =>
        cases n <;> simp [findOnPrototype, obj, noView, parent, proto, rootView, root]
    · rfl
  refine ⟨setProp_after_absent obj array noView frozen (World.sealedBy_of_region region) absent ordinaryMiss call v
    (State.rootWriteViolation_of_region region _), ?_⟩
  let insert := fun o : Obj => { o with props := setOwn o.props (.str key) (.data v true true true) }
  have modified : modifyObj a (Obj.withWrite insert) s = .ok () (s.withOwnData a key v) := rfl
  have self := modifyObj_self obj modified
  have other : objectProto ≠ a := fun eq => region (eq ▸ rfl)
  refine ⟨cell, region, ⟨_, self, ?_, by simpa [insert] using frozen, by simpa [insert] using array, by simpa [insert] using noView, by unfold Obj.withWrite; split <;> exact ordinary, ?_⟩,
    ⟨p, (objAt_modify s a (Obj.withWrite insert) objectProto other).trans proto, root, rootView, rootOrdinary,
      fun name mem => inherited _ (List.mem_cons_of_mem _ mem)⟩⟩
  · unfold Obj.withWrite; split <;> exact parent
  · intro name mem
    have ne : PropertyKey.str name ≠ .str key := fun eq => by cases eq; exact distinct mem
    simp only [Obj.withWrite_props, insert, lookup_setOwn_ne ne]
    exact own _ (List.mem_cons_of_mem _ mem)

private theorem evalField (env : Env) (param key : String) (a : Addr) (s t : State w)
    (k : Nat) (rhs : Expr) (v : Val) (read : readVar env param s = .ok (.obj a) s)
    (literal : evalExpr (k + 2) env rhs s = .ok v s)
    (step : setProp (callFn (k + 2)) (.obj a) (.str key) v s = .ok () t) :
    evalExpr (k + 3) env (.assign (.member (.var param) (.str (.text key))) rhs) s = .ok v t := by
  have target : evalTarget (k + 2) env (.member (.var param) (.str (.text key))) s =
      .ok (.prop (.obj a) (.str (.text key))) s := by
    rw [evalTarget]; simp only [M.bind_apply, evalExpr, read]; rfl
  rw [evalExpr]
  simp only [M.bind_apply, target, literal, putRef, step]
  rfl

/-- Evaluate a parsed enum's comma tree on the actual receiver. Each
write installs ordinary data, and the final operand supplies the result.
Every suffix key remains available for the next subtree. -/
theorem evalBody (b : Body) (env : Env) (param : Name) {c a : Addr}
    (lk : env.vars.lookup param = some c) (n : Nat) (enough : b.depth ≤ n)
    (s : State w) (rest : List String) (keys : OpenKeys s a c (b.keys ++ rest))
    (distinct : (b.keys ++ rest).Nodup) :
    evalExpr n env (b.expr param) s = .ok (b.result a) (b.update a s) ∧
      OpenKeys (b.update a s) a c rest := by
  induction b generalizing n s rest with
  | receiver =>
    cases n with
    | zero => cases enough
    | succ n =>
      refine ⟨?_, keys⟩
      change readVar env param s = _
      simp [readVar, lk, M.bind_apply, getState, keys.cell]; rfl
  | field key value =>
    obtain ⟨k, rfl⟩ : ∃ k, n = k + 3 := ⟨n - 3, by change 3 ≤ n at enough; omega⟩
    have ne := (List.nodup_cons.mp (show (key :: rest).Nodup from distinct)).1
    obtain ⟨step, post⟩ := write keys ne (.str value) (callFn (k + 2))
    refine ⟨?_, post⟩
    have read : readVar env param s = .ok (.obj a) s := by
      simp [readVar, lk, M.bind_apply, getState, keys.cell]; rfl
    exact evalField env param key a s _ k _ (.str value) read rfl step
  | numeric key value =>
    obtain ⟨k, rfl⟩ : ∃ k, n = k + 5 := ⟨n - 5, by change 5 ≤ n at enough; omega⟩
    change (key :: Num.toString value :: rest).Nodup at distinct
    obtain ⟨first, remaining⟩ := List.nodup_cons.mp distinct
    obtain ⟨forward, kept⟩ := write keys first (.num value) (callFn (k + 2))
    obtain ⟨reverse, post⟩ := write kept (List.nodup_cons.mp remaining).1 (.str key) (callFn (k + 4))
    refine ⟨?_, post⟩
    have read : readVar env param s = .ok (.obj a) s := by
      simp [readVar, lk, M.bind_apply, getState, keys.cell]; rfl
    have inner := evalField env param key a s _ k (.num value) (.num value) read rfl forward
    have base : evalExpr (k + 3) env (.var param) s = .ok (.obj a) s := read
    have target : evalTarget (k + 4) env (.member (.var param)
        (.assign (.member (.var param) (.str (.text key))) (.num value))) s =
        .ok (.prop (.obj a) (.num value)) (s.withOwnData a key (.num value)) := by
      rw [evalTarget]; simp only [M.bind_apply, base, inner]; rfl
    rw [Body.expr, evalExpr]
    simp only [M.bind_apply, target, evalExpr, pure_bind, putRef]
    change ((setProp (callFn (k + 4)) (.obj a) (.str (Num.toString value)) (.str key) >>= fun _ =>
      pure (Val.str key)) (s.withOwnData a key (.num value))) = _
    simp only [M.bind_apply, reverse]; rfl
  | seq left right ihLeft ihRight =>
    cases n with
    | zero => cases enough
    | succ n =>
      change max left.depth right.depth + 1 ≤ n + 1 at enough
      simp only [Body.keys, List.append_assoc] at keys distinct
      obtain ⟨l, kept⟩ := ihLeft n (by omega) s (right.keys ++ rest) keys distinct
      have tail := distinct.sublist (List.sublist_append_right left.keys (right.keys ++ rest))
      obtain ⟨r, final⟩ := ihRight n (by omega) _ rest kept tail
      exact ⟨by simp only [Body.expr, evalExpr, M.bind_apply, l, r, Body.result, Body.update], final⟩

theorem evalBody_short (b : Body) (env : Env) (param : Name) {c a : Addr}
    (lk : env.vars.lookup param = some c) (n : Nat) (short : n < b.depth)
    (s : State w) (rest : List String) (keys : OpenKeys s a c (b.keys ++ rest))
    (distinct : (b.keys ++ rest).Nodup) : evalExpr n env (b.expr param) s = .fuel := by
  induction b generalizing n s rest with
  | receiver => cases n <;> first | rfl | simp [Body.depth] at short
  | field key value =>
    change n < 3 at short
    match n with
    | 0 | 1 | 2 => rfl
    | _ + 3 => omega
  | numeric key value =>
    change n < 5 at short
    have read : readVar env param s = .ok (.obj a) s := by
      simp [readVar, lk, M.bind_apply, getState, keys.cell]; rfl
    match n with
    | 0 | 1 | 2 => rfl
    | 3 | 4 => simp only [Body.expr, evalExpr, evalTarget, M.bind_apply, read]; rfl
    | _ + 5 => omega
  | seq left right ihLeft ihRight =>
    cases n with
    | zero => rfl
    | succ n =>
      change n + 1 < max left.depth right.depth + 1 at short
      simp only [Body.keys, List.append_assoc] at keys distinct
      rw [Body.expr, evalExpr]; simp only [M.bind_apply]
      if shortLeft : n < left.depth then
        rw [ihLeft n shortLeft s (right.keys ++ rest) keys distinct]
      else
        obtain ⟨doneLeft, kept⟩ := evalBody left env param lk n (by omega) s (right.keys ++ rest) keys distinct
        rw [doneLeft]
        exact ihRight n (by omega) _ rest kept (distinct.sublist (List.sublist_append_right _ _))

/-- Check every leaf against the actual parameter. The caller checks the
final operand for receiver identity and the decoded keys for distinctness. -/
def body? (param : Name) : (e : Expr) → Option ((b : Body) ×' e = b.expr param)
  | .var x => if h : x = param then some ⟨.receiver, by cases h; rfl⟩ else none
  | .assign (.member (.var x) (.str (.text key))) (.str value) =>
    if h : x = param then some ⟨.field key value, by cases h; rfl⟩ else none
  | .assign (.member (.var x) (.assign (.member (.var y) (.str (.text key))) (.num value))) (.str (.text name)) =>
    if h : x = param ∧ y = param ∧ name = key then
      some ⟨.numeric key value, by obtain ⟨rfl, rfl, rfl⟩ := h; rfl⟩
    else none
  | .seq left right => do
    let ⟨l, le⟩ ← body? param left
    let ⟨r, re⟩ ← body? param right
    return ⟨.seq l r, by rw [le, re]; rfl⟩
  | _ => none

@[expose] def Body.returnsReceiver : Body → Bool
  | .receiver => true
  | .field .. | .numeric .. => false
  | .seq _ right => right.returnsReceiver

theorem Body.result_of_receiver (b : Body) (h : b.returnsReceiver = true) (a : Addr) :
    b.result a = .obj a := by
  induction b with
  | receiver => rfl
  | field | numeric => cases h
  | seq _ _ _ ih => exact ih h

@[expose] def factory (display : DisplayName) (param : Name) (b : Body) : Func :=
  .mk display .arrow false [param] [.ret (b.expr param)]

private def closure (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true), ("name", f.display.property)] }

private def ordinary : Obj := { proto := some objectProto, props := [] }

/-- Allocate the original closure, fallback object and parameter cell in the
evaluator's order. Only the comma tree's writes update the fresh object. -/
def replay (env : Env) (display : DisplayName) (param : Name) (b : Body) (finish := true) : M w Val := do
  let _ ← alloc (closure env (factory display param b))
  let a ← alloc ordinary
  let _ ← newCell ⟨some (.obj a), true⟩
  if finish then
    modifyState (b.update a)
    return b.result a
  else outOfFuel

private theorem enterFactory (closed : Env) (display : DisplayName) (param : Name) (b : Body) (a : Addr) :
    enterFunction (W := w) (factory display param b) closed .undef [.obj a] =
      (newCell ⟨some (.obj a), true⟩ >>= fun c => pure { closed with vars := (param, c) :: closed.vars }) := by
  simp [factory, enterFunction, enterBlock, strictArgumentsBindings, newTargetBindings,
    parameterBindings, fixedParameterBindings, declare, varNamesOf, Stmt.varNames, lexDecls,
    funDecls, newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]

/-- The actual empty ordinary literal and self-read call reduce to the exact
local replay once the linked self cell and the named prototype descriptors
are known at this position. The threshold follows the lowered comma tree. -/
theorem evalFactory (env : Env) (display : DisplayName) (self param : Name) (b : Body)
    (s : State w) {cell : Addr} (bound : env.vars.lookup self = some cell)
    (undef : s.cellAt cell = some ⟨some .undef, true⟩) (region : s.region ≠ 0)
    (root : ∃ p, s.objAt objectProto = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧
      ∀ k ∈ b.keys, p.props.lookup (.str k) = none)
    (distinct : b.keys.Nodup) (n : Nat) :
    evalExpr (n + 5) env (.call (.func (factory display param b)) [.logical .or (.var self) (.obj [])]) s =
      replay env display param b (b.depth ≤ n + 1) s := by
  rw [FreshEnum.eval_selfFallback _ _ _ _ bound undef]
  let f := factory display param b
  have makes : makeFunc (W := w) env f = (alloc (closure env f) >>= fun a => pure (.obj a)) := rfl
  have args : evalArgs (W := w) (n + 4) env [.seq .undef (.obj [])] =
      (alloc ordinary >>= fun a => pure [.obj a]) := by
    simp only [evalArgs, Expr.argument, evalExpr, evalProps, pure_bind, bind_assoc,
      Bool.false_eq_true, ↓reduceIte]
    rfl
  change evalExpr (n + 5) env (.call (.func f) [_]) s = _
  simp only [evalExpr, directExprCall, makes, args, bind_assoc, pure_bind, replay]
  simp only [M.bind_apply]
  cases fnAlloc : alloc (closure env f) s with
  | ok fn s1 =>
    dsimp only
    cases objAlloc : alloc ordinary s1 with
    | ok a s2 =>
      dsimp only
      let closed := env.capture f.closes
      have fnAt := (alloc_ok objAlloc).2.objs _ _ (alloc_objAt fnAlloc)
      have dispatch : callFn (n + 4) (.obj fn) .undef [.obj a] s2 =
          runLocalCall (callFn (n + 3)) (execStmts (n + 3)) f closed .undef [.obj a] s2 := by
        simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, pure,
          M.bind_apply, getNonProxyObj, fnAt, Option.bind_some, closure, Option.isSome_none, Bool.false_eq_true, ↓reduceIte,
          Obj.proxy, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?]
        rfl
      rw [dispatch]
      change ((enterFunction f closed .undef [.obj a] >>= fun inner =>
        execStmts (n + 3) inner [.ret (b.expr param)] >>= Flow.functionResult) s2) = _
      rw [enterFactory]; simp only [M.bind_apply]
      cases cellAlloc : newCell (W := w) ⟨some (.obj a), true⟩ s2 with
      | ok c s3 =>
        obtain ⟨p, hp, nullProto, rootView, rootOrdinary, absent⟩ := root
        let inner := {closed with vars := (param, c) :: closed.vars}
        have extends2 := (alloc_ok fnAlloc).2.trans (alloc_ok objAlloc).2
        have fresh : OpenKeys s3 a c (b.keys ++ []) :=
          ⟨newCell_value cellAlloc, by rw [alloc_region objAlloc, (alloc_ok fnAlloc).2.region]; exact region,
            ⟨ordinary, (newCell_ok cellAlloc).2.objs _ _ (alloc_objAt objAlloc), rfl, rfl, rfl, rfl, rfl, by simp [ordinary]⟩,
            ⟨p, ((extends2.trans (newCell_ok cellAlloc).2).objs _ _ hp), nullProto, rootView, rootOrdinary, by simpa using absent⟩⟩
        change (((evalExpr (n + 1) inner (b.expr param) >>= fun v => pure (Flow.ret v)) >>=
          fun flow => (match flow with | .normal => execStmts (n + 2) inner [] | other => pure other)) >>=
          Flow.functionResult) s3 = _
        if enough : b.depth ≤ n + 1 then
          have body := (evalBody b inner param (by simp [inner]) (n + 1) enough s3 []
            fresh (by simpa using distinct)).1
          simp only [M.bind_apply, body, enough, decide_true, ↓reduceIte]
          rfl
        else
          have body := evalBody_short b inner param (by simp [inner]) (n + 1) (by omega) s3 []
            fresh (by simpa using distinct)
          simp only [M.bind_apply, body, enough, decide_false, Bool.false_eq_true, ↓reduceIte]; rfl
      | _ => rfl
    | _ => rfl
  | _ => rfl

private theorem replay_exhausts {s t : State w} {v : Val} (env : Env) (display : DisplayName)
    (param : Name) (b : Body) : replay env display param b false s ≠ .ok v t := by
  intro done_
  obtain ⟨_, _, _, rest⟩ := bind_ok done_
  obtain ⟨_, _, _, rest⟩ := bind_ok rest
  obtain ⟨_, _, _, impossible⟩ := bind_ok rest
  cases impossible

theorem factory_short (env : Env) (display : DisplayName) (self param : Name) (b : Body)
    {s t : State w} {v : Val} {cell : Addr} (bound : env.vars.lookup self = some cell)
    (undef : s.cellAt cell = some ⟨some .undef, true⟩) (region : s.region ≠ 0)
    (root : ∃ p, s.objAt objectProto = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧
      ∀ k ∈ b.keys, p.props.lookup (.str k) = none)
    (distinct : b.keys.Nodup) (depth : 2 ≤ b.depth) (fuel : Nat) (short : fuel < b.depth + 4) :
    evalExpr fuel env (.call (.func (factory display param b)) [.logical .or (.var self) (.obj [])]) s ≠ .ok v t := by
  intro done_
  let n := b.depth - 2
  have step := evalFactory env display self param b s bound undef region root distinct n
  have notEnough : ¬b.depth ≤ n + 1 := by dsimp [n]; omega
  simp only [notEnough, decide_false] at step
  rcases (mono (W := w) fuel (n + 5) (by dsimp [n]; omega)).expr env _ s with stop | same
  · rw [done_] at stop; contradiction
  · exact replay_exhausts env display param b (step ▸ same ▸ done_)

private theorem update_local (b : Body) {a : Addr} (own : a.region = r) :
    Local r R (modifyState (b.update a) : M w Unit) := by
  induction b with
  | receiver => exact local_pure ()
  | field key v => exact local_modifyObj own _
  | numeric key value =>
    change Local r R ((modifyState (fun s => s.withOwnData a key (.num value)) : M w Unit) >>= fun _ =>
      modifyState (fun s => s.withOwnData a (Num.toString value) (.str key)))
    exact (local_modifyObj own _).bind' fun _ => local_modifyObj own _
  | seq left right hl hr =>
    change Local r R ((modifyState (left.update a) : M w Unit) >>= fun _ => modifyState (right.update a))
    exact hl.bind' fun _ => hr

theorem replay_local (env : Env) (display : DisplayName) (param : Name) (b : Body) :
    Local r R (replay env display param b true : M w Val) := by
  unfold replay
  refine (local_alloc _).bind' fun _ => (local_alloc _).bind ?_
  rintro a ⟨s, t, hr, ha⟩
  exact (local_newCell _).bind' fun _ =>
    (update_local b ((alloc_region ha).trans hr)).bind' fun _ => local_pure _

private theorem Body.update_cells (b : Body) (a : Addr) (s : State w) :
    (b.update a s).cells = s.cells := by
  induction b generalizing s with
  | receiver | field | numeric => rfl
  | seq _ _ hl hr => exact (hr _).trans (hl _)

theorem replay_completes (env : Env) (display : DisplayName) (param : Name) (b : Body)
    (s : State w) (size : Sized s) :
    ∃ v t, replay env display param b true s = .ok v t ∧
      ∀ c binding, s.cellAt c = some binding → t.cellAt c = some binding := by
  obtain ⟨fn, s1, h1, size1, _⟩ := total_alloc (closure env (factory display param b)) s size
  obtain ⟨a, s2, h2, size2, _⟩ := total_alloc ordinary s1 size1
  obtain ⟨c, s3, h3, _, _⟩ := total_newCell ⟨some (.obj a), true⟩ s2 size2
  refine ⟨b.result a, b.update a s3, ?_, fun d binding hd => ?_⟩
  · simp only [replay, M.bind_apply, h1, h2, h3, ↓reduceIte]; rfl
  · have kept := (((alloc_ok h1).2.trans (alloc_ok h2).2).trans (newCell_ok h3).2).cells d binding hd
    simpa only [State.cellAt, Body.update_cells] using kept

end CoreJS.OrdinaryEnum
