module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.CellFootprint

public section

namespace EsmSplit.Approaches.Operations.MachineWriter

open CoreJS CoreJS.Machine

variable {w : World} {s t : State w} {env : Env} {c : Addr} {e a b : Expr}

/-- A reached expression whose value and step cost are independent of one
binding. Neither the successful path nor the proof invokes the host. -/
structure Stable (c : Addr) (s : State w) (env : Env) (e : Expr) where
  value : Val
  cost : Nat
  run : ∀ (t : State w), CellsAgree (· ≠ c) t s → ∀ k n,
    Machine.run true (n+cost) (.expr env e, k) t = Machine.run true n (.ret (.val value), k) t

private theorem read {x : Name} {src : Addr} {v : Val} {mutable : Bool}
    (linked : env.vars.lookup x = some src) (live : s.cellAt src = some ⟨some v, mutable⟩) :
    readVar env x s = .ok v s := by
  simp only [readVar, linked, M.bind_apply, getState, live]
  rfl

private theorem giveValue {m : M w Val} {v : Val} (hit : m s = .ok v t) (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) t := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, hit]
  rfl

private def binary (op : BinOp) (x : Stable c s env a) (y : Stable c s env b)
    (direct : objectAddition op x.value y.value = false) {v : Val}
    (ok : binop op x.value y.value w.hostObject = .ok v) : Stable c s env (.binary op a b) :=
  ⟨v, x.cost + y.cost + 3, by
    intro t same k n
    rw [show n + (x.cost + y.cost + 3) = n+1+y.cost+1+x.cost+1 by omega]
    change Machine.run true (n+1+y.cost+1+x.cost) (.expr env a, .binaryLeft env op b :: k) t = _
    rw [x.run t same]
    change Machine.run true (n+1+y.cost) (.expr env b, .binaryRight op x.value :: k) t = _
    rw [y.run t same]
    change ((Next.over k <$> guarded (do give (.val (← applyBinary (Machine.call true n)
      op x.value y.value)))) >>= Machine.run true n) t = _
    simp only [applyBinary, direct, Bool.false_eq_true, ↓reduceIte, ok]
    rfl⟩

/-- Logical operators evaluate the second operand only on the taken path. -/
private def logical (op : LogOp) (x : Stable c s env a)
    (rhs : Unit → Option (Stable c s env b)) : Option (Stable c s env (.logical op a b)) := do
  match hit : shortCircuits op x.value w.hostObject with
  | .ok true =>
    return ⟨x.value, x.cost + 2, by
      intro t same k n
      rw [show n + (x.cost + 2) = n+1+x.cost+1 by omega]
      change Machine.run true (n+1+x.cost) (.expr env a, .logicalLeft env op b :: k) t = _
      rw [x.run t same]
      change ((Next.over k <$> guarded (do
        if ← lift (shortCircuits op x.value w.hostObject) then give (.val x.value)
        else pure (.expr env b, []))) >>= Machine.run true n) t = _
      rw [hit]
      rfl⟩
  | .ok false =>
    let y ← rhs ()
    return ⟨y.value, x.cost + y.cost + 2, by
      intro t same k n
      rw [show n + (x.cost + y.cost + 2) = n+y.cost+1+x.cost+1 by omega]
      change Machine.run true (n+y.cost+1+x.cost) (.expr env a, .logicalLeft env op b :: k) t = _
      rw [x.run t same]
      change ((Next.over k <$> guarded (do
        if ← lift (shortCircuits op x.value w.hostObject) then give (.val x.value)
        else pure (.expr env b, []))) >>= Machine.run true (n+y.cost)) t = _
      rw [hit]
      exact y.run t same k n⟩
  | _ => none

def stable? (c : Addr) (s : State w) (env : Env) : (e : Expr) → Option (Stable c s env e)
  | .var x => do
    match linked : env.vars.lookup x with
    | some src =>
      if free : src ≠ c then
        match live : s.cellAt src with
        | some ⟨some v, _⟩ =>
          return ⟨v, 1, by
            intro t same k n
            have hit := read (s := t) linked ((same src free).trans live)
            change ((Next.over k <$> guarded (do give (.val (← readVar env x)))) >>= Machine.run true n) t = _
            rw [M.bind_apply, giveValue hit]⟩
        | _ => none
      else none
    | none => none
  | .logical op a b => do logical op (← stable? c s env a) (fun _ => stable? c s env b)
  | .binary op a b => do
    let x ← stable? c s env a
    let y ← stable? c s env b
    if direct : objectAddition op x.value y.value = false then
      match ok : binop op x.value y.value w.hostObject with
      | .ok _ => return binary op x y direct ok
      | _ => none
    else none
  | e =>
    match lit : e.literalValue? with
    | some v => some ⟨v, 1, by
        intro t same k n
        cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
          subst lit <;> rfl⟩
    | none => none

private theorem body {name : Name} {dst : Addr} {old : Val}
    (x : Stable c s env e) (same : CellsAgree (· ≠ c) t s)
    (linked : env.vars.lookup name = some dst)
    (live : t.cellAt dst = some ⟨some old, true⟩) (n : Nat) :
    Machine.run true (n + x.cost + 10) (.stmts env [.expr (.assign (.var name) e)], []) t =
      .ok (.flow .normal) (t.assign dst x.value) := by
  let k := [Frame.exprStmt, .stmtsRest env []]
  change Machine.run true (n + x.cost + 5) (.expr env e, .assignPut env (.name name) :: k) t = _
  rw [show n + x.cost + 5 = n + 5 + x.cost by omega, x.run t same]
  have write : writeVar env name x.value t = .ok () (t.assign dst x.value) := by
    simp only [writeVar, linked, M.bind_apply, getState, live]
    rfl
  change ((Next.over k <$> guarded (do writeVar env name x.value; give (.val x.value))) >>=
    Machine.run true (n+4)) t = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  rfl

private def localEnv (closed : Env) (param : Name) (r i : Nat) :=
  {closed with this := Val.undef, vars := (param, ⟨r, i⟩) :: closed.vars}

private def push (s : State w) (row : Array CoreJS.Binding) (arg : Val) :=
  {s with cells := s.cells.set! s.region (row.push ⟨some arg, true⟩)}

variable {param name : Name} {display : DisplayName} {self : Bool} {site : Option (Nat × Nat)}
  {closed : Env} {row : Array CoreJS.Binding}

private def writer (display : DisplayName) (self : Bool) (param name : Name) (e : Expr)
    (site : Option (Nat × Nat)) :=
  Func.mk display .normal self [param] [.expr (.assign (.var name) e)] site

private theorem enter (region : s.cells[s.region]? = some row) (arg : Val)
    (args : (freeStmts (writer display self param name e site).body).contains "arguments" = false)
    (nt : (freeStmts (writer display self param name e site).body).contains newTargetName = false) :
    enterFunction (writer display self param name e site) closed .undef [arg] .undef s =
      .ok (localEnv closed param s.region row.size) (push s row arg) := by
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, args, nt,
    Bool.and_false, Bool.false_eq_true, ↓reduceIte]
  simp [writer, enterBlock, parameterBindings, fixedParameterBindings, declare, varNamesOf,
    Stmt.varNames, lexDecls, funDecls, newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]
  change ((newCell ⟨some arg, true⟩ >>= fun a =>
    pure {closed with this := Val.undef, vars := (param, a) :: closed.vars}) s) = _
  simp only [M.bind_apply, newCell, region]
  rfl

/-- [Call](https://tc39.es/ecma262/#sec-call) for an ordinary, non-proxy
closure with one simple parameter and no implicit arguments or new.target
bindings. Resolve the assignment in the entered environment, so a parameter
can shadow a captured name. -/
private theorem callWriter {fn : Addr} {obj : Obj} {arg : Val} {dst : Addr} {old : Val}
    (found : t.objAt fn = some obj) (plain : obj.proxy = none)
    (code : obj.code = some (.closure (writer display self param name e site) closed []))
    (region : t.cells[t.region]? = some row)
    (args : (freeStmts (writer display self param name e site).body).contains "arguments" = false)
    (nt : (freeStmts (writer display self param name e site).body).contains newTargetName = false)
    (x : Stable c s (localEnv closed param t.region row.size) e)
    (same : CellsAgree (· ≠ c) (push t row arg) s)
    (linked : (localEnv closed param t.region row.size).vars.lookup name = some dst)
    (live : (push t row arg).cellAt dst = some ⟨some old, true⟩) (n : Nat) :
    Machine.call true (n + x.cost + 11) (.obj fn) .undef [arg] t =
      .ok .undef ((push t row arg).assign dst x.value) := by
  let f := writer display self param name e site
  let fuel := n + x.cost + 10
  have dispatch : Machine.call true (fuel+1) (.obj fn) .undef [arg] t =
      suspendingLocalCall (Machine.call true fuel) (Machine.run true fuel) f closed .undef [arg] t := by
    simp only [Machine.call, Machine.dispatch, continuation?, getState, found, Option.bind_some, code,
      dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, plain,
      M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rfl
  rw [dispatch]
  change ((enterFunction f closed .undef [arg] >>= fun scope =>
    (Machine.run true fuel (.stmts scope f.body, []) >>= Ret.flow?) >>= Flow.functionResult) t) = _
  rw [M.bind_apply, enter region arg args nt]
  simp only [M.bind_apply, f, writer, Func.body, fuel, body x same linked live n]
  rfl

private theorem invoke {src fn : Addr} {mutable : Bool} {f : Name} {arg : Val} {n : Nat}
    (linked : env.vars.lookup f = some src) (live : s.cellAt src = some ⟨some (.obj fn), mutable⟩)
    (lit : a.literalValue? = some arg)
    (called : Machine.call true (n+2) (.obj fn) .undef [arg] s = .ok .undef t) :
    Machine.execStmt true (n+12) env (.expr (.call (.var f) [a])) s = .ok .normal t := by
  let stack := [Frame.exprStmt]
  change ((Next.over (.callCallee env [a] :: stack) <$> guarded (do give (.val (← readVar env f)))) >>=
    Machine.run true (n+9) >>= Ret.flow?) s = _
  simp only [M.bind_apply, giveValue (read linked live)]
  have done : ((Next.over stack <$> guarded (do give (.val (← Machine.call true (n+2)
      (.obj fn) .undef [arg])))) >>= Machine.run true (n+2) >>= Ret.flow?) s = .ok .normal t := by
    simp only [M.bind_apply, giveValue called]
    rfl
  simp only [M.bind_apply] at done
  cases a <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst lit <;> exact done

/-- Executing the call before or after setting c leaves the same complete
state, including the fresh parameter slot and pending work. -/
@[expose] def Independent (c : Addr) (s : State w) (n : Nat) (env : Env) (stmt : Stmt) : Prop :=
  ∀ v, ∃ u, Machine.execStmt true (n+8) env stmt s = .ok .normal u ∧
    Machine.execStmt true (n+8) env stmt (s.assign c v) = .ok .normal (u.assign c v)

private theorem push_assign (s : State w) (row : Array CoreJS.Binding) (arg v : Val)
    (away : c.region ≠ s.region) :
    push (s.assign c v) row arg = (push s row arg).assign c v := by
  have cells := congrArg State.cells
    (State.assign_put s c v away #[] (row.push ⟨some arg, true⟩))
  simp only [State.put, State.assign] at cells
  simp only [push, State.assign, cells]

private theorem independent {f : Name} {src fn dst : Addr} {mutable : Bool}
    {arg old : Val} {obj : Obj} {n : Nat} (lit : a.literalValue? = some arg)
    (linked : env.vars.lookup f = some src) (live : s.cellAt src = some ⟨some (.obj fn), mutable⟩)
    (found : s.objAt fn = some obj) (plain : obj.proxy = none)
    (code : obj.code = some (.closure (writer display self param name e site) closed []))
    (region : s.cells[s.region]? = some row)
    (args : (freeStmts (writer display self param name e site).body).contains "arguments" = false)
    (nt : (freeStmts (writer display self param name e site).body).contains newTargetName = false)
    (x : Stable c (push s row arg) (localEnv closed param s.region row.size) e)
    (dest : (localEnv closed param s.region row.size).vars.lookup name = some dst)
    (canWrite : (push s row arg).cellAt dst = some ⟨some old, true⟩)
    (safe : c.region ≠ s.region ∧ src ≠ c ∧ dst ≠ c ∧ x.cost + 13 ≤ n) :
    Independent c s n env (.expr (.call (.var f) [a])) := by
  intro v
  let m := n - (x.cost + 13)
  have enough : n+8 = m+x.cost+9+12 := by unfold m; omega
  rw [enough]
  have first := callWriter found plain code region args nt x (.refl _ _) dest canWrite m
  have row' : (s.assign c v).cells[(s.assign c v).region]? = some row := by
    simp only [State.assign, Array.getElem?_modify, safe.1, ↓reduceIte, region]
  have same : CellsAgree (· ≠ c) (push (s.assign c v) row arg) (push s row arg) := by
    rw [push_assign s row arg v safe.1]
    exact fun addr ne => State.cellAt_assign_other _ _ _ _ ne
  have second := callWriter (t := s.assign c v) found plain code row' args nt x same dest
    ((same dst safe.2.2.1).trans canWrite) m
  rw [push_assign s row arg v safe.1, State.assign_comm _ _ _ _ _ (Ne.symm safe.2.2.1)] at second
  refine ⟨_, invoke (n := m+x.cost+9) linked live lit first, ?_⟩
  exact invoke (n := m+x.cost+9) linked
    ((State.cellAt_assign_other s c v src safe.2.1).trans live) lit second

/-- Use the reached closure, argument and actual parameter frame. All
exclusions are on addresses: an alias of c must fail the same checks. -/
def check? (c : Addr) (s : State w) (n : Nat) (env : Env) :
    (stmt : Stmt) → Option (PLift (Independent c s n env stmt))
  | .expr (.call (.var f) [a]) => do
    match linked : env.vars.lookup f, lit : a.literalValue?, region : s.cells[s.region]? with
    | some src, some arg, some row =>
      match live : s.cellAt src with
      | some ⟨some (.obj fn), _⟩ =>
        match found : s.objAt fn with
        | some obj =>
          match plain : obj.proxy, code : obj.code with
          | none, some (.closure (.mk d .normal self [param] [.expr (.assign (.var name) e)] site) closed []) =>
            let scope := localEnv closed param s.region row.size
            let entered := push s row arg
            let fnBody := (writer d self param name e site).body
            let x ← stable? c entered scope e
            let some dst := scope.vars.lookup name | none
            match canWrite : entered.cellAt dst with
            | some ⟨some _, true⟩ =>
              if ok : scope.vars.lookup name = some dst ∧
                  (freeStmts fnBody).contains "arguments" = false ∧
                  (freeStmts fnBody).contains newTargetName = false ∧
                  c.region ≠ s.region ∧ src ≠ c ∧ dst ≠ c ∧ x.cost + 13 ≤ n then
                return ⟨independent lit linked live found plain code region ok.2.1 ok.2.2.1
                  x ok.1 canWrite ok.2.2.2⟩
              else none
            | _ => none
          | _, _ => none
        | _ => none
      | _ => none
    | _, _, _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineWriter

end
