module

public import EsmSplit.CoreJS.EnumFirstWrite
public import EsmSplit.CoreJS.FreshCell
public import EsmSplit.CoreJS.MachineCall
public import EsmSplit.CoreJS.MachineExpression

public section

namespace CoreJS.OrdinaryEnum

open Machine

variable {w : World} {env : Env} {s : State w} {param : Name} {a c : Addr}

def Body.cost : Body → Nat
  | .receiver => 1
  | .field .. => 9
  | .numeric .. => 17
  | .seq left right => left.cost + right.cost + 2

private theorem numericWrites {key : String} {value : Float}
    (live : readVar env param s = .ok (.obj a) s)
    (forward : ∀ n, setProp (Machine.call n) (.obj a) (.str key) (.num value) s =
      .ok () (s.withOwnData a key (.num value)))
    (reverse : ∀ n, setProp (Machine.call n) (.obj a) (.str (Num.toString value)) (.str key)
      (s.withOwnData a key (.num value)) =
        .ok () ((s.withOwnData a key (.num value)).withOwnData a (Num.toString value) (.str key))) :
    Evaluates s env ((Body.numeric key value).expr param) 17 (.str key)
      ((Body.numeric key value).update a s) := by
  let index := Expr.assign (.member (.var param) (.str (.text key))) (.num value)
  have read := Evaluates.named live
  have inner : Evaluates s env index 9 (.num value) (s.withOwnData a key (.num value)) :=
    Evaluates.assignMember read (j := 1) (fun _ _ => rfl) forward
  intro k n
  change Machine.run (n+14+1) (.expr env (.var param),
    .targetBase env index :: .assignTarget env (.str (.text key)) :: k) s = _
  rw [read]
  change Machine.run (n+4+9) (.expr env index,
    .targetKey (.obj a) :: .assignTarget env (.str (.text key)) :: k) s = _
  rw [inner]
  change ((Next.over k <$> guarded (do
    setProp (Machine.call n) (.obj a) (.str (Num.toString value)) (.str key)
    give (.val (.str key)))) >>= Machine.run n) (s.withOwnData a key (.num value)) = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, reverse n]
  rfl

/-- Replay the comma tree on the same fresh receiver. Numeric members
first assign the number and use that result as the reverse key. -/
theorem Body.evaluates (b : Body) (bound : env.vars.lookup param = some c)
    (s : State w) (rest : List String) (keys : OpenKeys s a c (b.keys ++ rest))
    (distinct : (b.keys ++ rest).Nodup) :
    Evaluates s env (b.expr param) b.cost (b.result a) (b.update a s) ∧
      OpenKeys (b.update a s) a c rest := by
  have read {s : State w} {xs : List String} (h : OpenKeys s a c xs) : readVar env param s = .ok (.obj a) s := by
    simp [readVar,bound,M.bind_apply,getState,h.cell]; rfl
  induction b generalizing rest s with
  | receiver => exact ⟨Evaluates.named (read keys),keys⟩
  | field key value =>
    change (key :: rest).Nodup at distinct
    have first := (List.nodup_cons.mp distinct).1
    exact ⟨Evaluates.assignMember (Evaluates.named (read keys)) (j := 1) (fun _ _ => rfl)
      (fun n => (keys.write first (.str value) (Machine.call n)).1),
      (keys.write first (.str value) (Machine.call 0)).2⟩
  | numeric key value =>
    change (key :: Num.toString value :: rest).Nodup at distinct
    obtain ⟨first,remaining⟩ := List.nodup_cons.mp distinct
    have next := (List.nodup_cons.mp remaining).1
    have kept := (keys.write first (.num value) (Machine.call 0)).2
    exact ⟨numericWrites (read keys) (fun n => (keys.write first (.num value) (Machine.call n)).1)
      (fun n => (kept.write next (.str key) (Machine.call n)).1),
      (kept.write next (.str key) (Machine.call 0)).2⟩
  | seq left right ihLeft ihRight =>
    simp only [Body.keys,List.append_assoc] at keys distinct
    obtain ⟨l,kept⟩ := ihLeft s (right.keys ++ rest) keys distinct
    have tail := distinct.sublist (List.sublist_append_right left.keys (right.keys ++ rest))
    obtain ⟨r,final⟩ := ihRight _ rest kept tail
    refine ⟨?_,final⟩
    intro k n
    rw [Body.cost,show n+(left.cost+right.cost+2) = n+right.cost+1+left.cost+1 by omega]
    change Machine.run (n+right.cost+1+left.cost)
      (.expr env (left.expr param),.seqLeft env (right.expr param) :: k) s = _
    rw [l]
    exact r k n

namespace Factory

def closure (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", f.display.property)] }

def empty : Obj := { proto := some objectProto, props := [] }

def Absent (b : Body) (s : State w) : Prop :=
  ∃ p, s.objAt objectProto = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧
    ∀ k ∈ b.keys, p.props.lookup (.str k) = none

private theorem enterFactory (closed : Env) (display : DisplayName) (param : Name) (b : Body) (a : Addr) :
    enterFunction (W := w) (factory display param b) closed .undef [.obj a] =
      (newCell ⟨some (.obj a), true⟩ >>= fun c => pure { closed with vars := (param, c) :: closed.vars }) := by
  simp [factory, enterFunction, enterBlock, strictArgumentsBindings, newTargetBindings,
    parameterBindings, fixedParameterBindings, declare, varNamesOf, Stmt.varNames, lexDecls,
    funDecls, newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]

theorem invoke {t u : State w} {label : DisplayName} {b : Body} {fn : Addr}
    (found : t.objAt fn = some (closure env (factory label param b)))
    (cell : newCell ⟨some (.obj a), true⟩ t = .ok c u)
    (keys : OpenKeys u a c (b.keys ++ [])) (distinct : b.keys.Nodup) (n : Nat) :
    Machine.call (n+b.cost+6) (.obj fn) .undef [.obj a] t =
      .ok (b.result a) (b.update a u) := by
  let f := factory label param b
  let closed := env.capture f.closes
  rw [Machine.call_local found rfl rfl rfl rfl]
  change (enterFunction f closed .undef [.obj a] >>= fun e =>
    (Machine.run (n+b.cost+5) (.stmts e [.ret (b.expr param)],[]) >>= Ret.flow?) >>=
      Flow.functionResult) t = _
  rw [enterFactory]
  simp only [M.bind_apply,cell]
  let inner := {closed with vars := (param,c) :: closed.vars}
  have run := (b.evaluates (env := inner) (param := param) (by simp [inner]) u [] keys (by simpa using distinct)).1
  have done : Machine.run (n+b.cost+5) (.stmts inner [.ret (b.expr param)],[]) u =
      .ok (.flow (.ret (b.result a))) (b.update a u) := by
    rw [show n+b.cost+5 = n+3+b.cost+2 by omega]
    change Machine.run (n+3+b.cost) (.expr inner (b.expr param),[.retStmt,.stmtsRest inner []]) u = _
    rw [run]
    rfl
  change ((Machine.run (n+b.cost+5) (.stmts inner [.ret (b.expr param)],[]) >>=
    Ret.flow?) >>= Flow.functionResult) u = _
  rw [M.bind_apply,M.bind_apply,done]
  rfl

private theorem argument {t : State w} {x : Name}
    (bound : env.vars.lookup x = some c) (undef : s.cellAt c = some ⟨some .undef,true⟩)
    (made : alloc empty s = .ok a t) :
    Evaluates s env (.logical .or (.var x) (.obj [])) 6 (.obj a) t := by
  have read : readVar env x s = .ok .undef s := by
    simp [readVar,bound,M.bind_apply,getState,undef]; rfl
  intro k n
  change Machine.run (n+4+1) (.expr env (.var x),.logicalLeft env .or (.obj []) :: k) s = _
  rw [Evaluates.named read]
  let start : M w Next := do
    let addr ← alloc empty
    pure (.props env addr [], [.objectDone addr])
  change ((Next.over k <$> guarded start) >>= Machine.run (n+2)) s = _
  simp only [start,map_eq_pure_bind,guarded,attempt,M.bind_apply,made]
  rfl

theorem evaluates {t u mid : State w} {label : DisplayName} {b : Body} {fn dest : Addr} {x : Name}
    (linked : env.vars.lookup x = some dest)
    (undef : s.cellAt dest = some ⟨some .undef,true⟩)
    (away : s.region ≠ 0) (root : Absent b s) (distinct : b.keys.Nodup)
    (made : alloc (closure env (factory label param b)) s = .ok fn mid)
    (object : alloc empty mid = .ok a t)
    (cell : newCell ⟨some (.obj a),true⟩ t = .ok c u) (k : List Frame) (n : Nat) :
    Machine.run (n+b.cost+6+14)
      (.expr env (.call (.func (factory label param b)) [.logical .or (.var x) (.obj [])]),k) s =
      Machine.run (n+b.cost+6) (.ret (.val (b.result a)),k) (b.update a u) := by
  let f := factory label param b
  let arg := Expr.logical .or (.var x) (.obj [])
  have found := (alloc_ok object).2.objs _ _ (alloc_objAt made)
  have callee : Evaluates s env (.func f) 1 (.obj fn) mid :=
    fun k n => resumeValue (m := makeFunc env f) (by
      change (alloc (closure env f) >>= fun a => pure (Val.obj a)) s = _
      rw [M.bind_apply,made]
      rfl) k n
  have input := argument linked ((alloc_ok made).2.cells _ _ undef) object
  obtain ⟨p,hp,noParent,noView,ordinary,absent⟩ := root
  have extendsAll := ((alloc_ok made).2.trans (alloc_ok object).2).trans (newCell_ok cell).2
  have keys : OpenKeys u a c (b.keys ++ []) :=
    ⟨newCell_value cell,by rw [alloc_region object,(alloc_ok made).2.region]; exact away,
      ⟨empty,(newCell_ok cell).2.objs _ _ (alloc_objAt object),rfl,rfl,rfl,rfl,rfl,by simp [empty]⟩,
      ⟨p,extendsAll.objs _ _ hp,noParent,noView,ordinary,by simpa using absent⟩⟩
  rw [(callee.beforeArguments [arg] k (n+b.cost+6+4+6+1)).1]
  change Machine.run (n+b.cost+6+4+6)
    (.expr env arg,.argHead env false [] :: .callArgs (.obj fn) .undef :: k) mid = _
  unfold arg
  rw [input]
  exact resumeValue (invoke found cell keys distinct n) k (n+b.cost+6)

end Factory

end CoreJS.OrdinaryEnum

end
