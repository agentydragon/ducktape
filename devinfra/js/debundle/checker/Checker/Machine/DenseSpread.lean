module

public import Checker.Machine.LiteralBudget
public import Checker.Machine.Declaration
public import Checker.Machine.Reduction
public import Checker.Machine.Projection
public import Checker.SharedPrefix
public import EsmSplit.CoreJS.DenseArraySpread
public import EsmSplit.CoreJS.SuspendingFuel
import Checker.Ordered.Execution

public section

/-! Reached-state ArrayAccumulation for primitive literals, own data paths
and spreads of dense string arrays held in lexical cells. This does not infer a host
promise: it checks the actual iterator and index descriptors after the
prefix. An unsupported operand, a possible interference or insufficient
iterator fuel leaves the exchange unproved. -/

namespace Debundle.Checker.MachineDenseSpread

open CoreJS CoreJS.Machine MachineReduction
open CoreJS.LinkedBehavior

variable {w : World} {s t : State w} {peer : Nat}

private theorem nativeOfStable {v : World} {t : State v} (h : Stable peer s t) (native : NativeArrayIteration s) :
    NativeArrayIteration t := by
  obtain ⟨⟨p, hp, plain, iterator⟩, ⟨q, hq, ordinary, next⟩⟩ := native
  exact ⟨⟨p, (h.heap arrayProto (Nat.zero_ne_add_one _)).trans hp, plain, iterator⟩,
    ⟨q, (h.heap arrayIteratorProto (Nat.zero_ne_add_one _)).trans hq, ordinary, next⟩⟩

/-- ArrayAccumulation (#sec-runtime-semantics-arrayaccumulation) for a
spread of a live lexical array. GetIterator (#sec-getiterator) and the
native iterator steps consume the machine's remaining iterator budget,
even when the operand produces no elements. -/
theorem spreadHead (env : Env) (addr : Addr) (vs : List Val)
    (tail : List Expr) (k : List Frame) (n need : Nat)
    (values : iteratorValues n (Machine.call n) (.obj addr) s = if need ≤ n then .ok vs s else .fuel) :
    Machine.run (n+1) (.ret (.val (.obj addr)), .argHead env true tail :: k) s =
      if need ≤ n then Machine.run n (.args env tail, .argTail vs :: k) s else .fuel := by
  change (Next.over k <$> guarded (do
    let front ← iteratorValues n (Machine.call n) (.obj addr)
    pure (.args env tail, [.argTail front])) >>= Machine.run n) s = _
  by_cases h : need ≤ n <;> simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, values, h, ↓reduceIte] <;> rfl

open MachineProjection (pathExtra Reads)

private structure Path (peer : Nat) (s : State w) (env : Env) (e : Expr) where
  value : Val
  run : ∀ {v : World} (t : State v), Stable peer s t → Reads t env e (pathExtra e + 1) value

private def path? (peer : Nat) (s : State w) (env : Env) (e : Expr) :
    Option (Path peer s env e) := do
  let path ← MachineProjection.path? (fun a => a.region ≠ peer+1) s env e
  if safe : path.root.region ≠ peer+1 then
    return ⟨path.value, fun t h => path.replay t (h.cells path.root safe) h.heap⟩
  else none

private structure Head (peer : Nat) (s : State w) (env : Env) (e : Expr) where
  values : List Val
  cost : Nat
  need : Nat
  run : ∀ {v : World} (t : State v), Stable peer s t → ∀ n tail k,
    Machine.run (n + cost + 2) (.args env (e :: tail), k) t =
      if need ≤ n then Machine.run n (.args env tail, .argTail values :: k) t else .fuel

private def head? (peer : Nat) (s : State w) (env : Env) :
    (e : Expr) → Option (Head peer s env e)
  | .spreadArg (.var name) => do
    let path ← path? peer s env (.var name)
    match recv : path.value with
    | .obj addr =>
      -- The page can change a realm array, such as `Array.prototype`, before the program starts.
      if safe : addr.region ≠ peer+1 ∧ addr.region ≠ 0 then
        match atObj : s.objAt addr with
        | none => none
        | some o =>
          let ⟨native⟩ ← nativeArrayIteration? s
          let snapshot ← denseStringSnapshot? o
          return ⟨snapshot.texts.map Val.str, 1, snapshot.texts.length + 1, by
            intro _ t stable n tail k
            change Machine.run (n+1 + (pathExtra (.var name) + 1))
              (.expr env (.var name), .argHead env true tail :: k) t = _
            rw [path.run t stable, recv]
            apply spreadHead
            exact snapshot.iterate ((stable.heap addr safe.1).trans atObj) (nativeOfStable stable native) _ _⟩
      else none
    | _ => none
  | .var name => do
    let path ← path? peer s env (.var name)
    return ⟨[path.value], 1, 0, by
      intro _ t stable n tail k
      rw [ite_eq_left (Nat.zero_le n)]
      change Machine.run (n+1+(pathExtra (.var name) + 1)) (.expr env (.var name), .argHead env false tail :: k) t = _
      rw [path.run t stable]
      rfl⟩
  | .get base key => do
    let path ← path? peer s env (.get base key)
    return ⟨[path.value], pathExtra (.get base key)+1, 0, by
      intro _ t stable n tail k
      rw [ite_eq_left (Nat.zero_le n)]
      rw [show n + (pathExtra (.get base key)+1) + 2 = n+1 + (pathExtra (.get base key) + 1) + 1 by
        omega]
      change Machine.run (n+1 + (pathExtra (.get base key) + 1))
        (.expr env (.get base key), .argHead env false tail :: k) t = _
      rw [path.run t stable]
      rfl⟩
  | .binary op a b => do
    let u ← MachineLiteralBudget.numeric? env (.binary op a b)
    return ⟨[.num u.value], u.cost, 0, by
      intro _ t _ n tail k
      rw [ite_eq_left (Nat.zero_le n), show n+u.cost+2 = n+1+u.cost+1 by omega]
      change Machine.run (n+1+u.cost) (.expr env (.binary op a b), .argHead env false tail :: k) t = _
      rw [u.read t]
      rfl⟩
  | e =>
    match lit : e.literalValue? with
    | none => none
    | some v => some ⟨[v], 1, 0, by
        intro _ t _ n tail k
        rw [ite_eq_left (Nat.zero_le n)]
        exact congrFun (OrderedMachine.literalHead lit env tail k n) t⟩

private structure Elements (peer : Nat) (s : State w) (env : Env) (es : List Expr) where
  values : List Val
  frames : Nat
  need : Nat
  run : ∀ {v : World} (t : State v), Stable peer s t → ∀ n k,
    Machine.run (n + frames + 1) (.args env es, k) t =
      if need ≤ n then Machine.run n (.ret (.vals values), k) t else .fuel

/-- With n ticks left after ArrayAccumulation, the head sees n + tail.frames + 2:
the tail, the empty argument list and the saved argTail. The tail itself
has one extra tick for that argTail. Nested iterator budgets overlap. -/
private def elements? (peer : Nat) (s : State w) (env : Env) :
    (es : List Expr) → Option (Elements peer s env es)
  | [] => some ⟨[], 0, 0, by
      intro _ t _ n k
      simp only [Nat.add_zero, Nat.zero_le, ↓reduceIte]
      rfl⟩
  | e :: es => do
    let head ← head? peer s env e
    let tail ← elements? peer s env es
    let frames := tail.frames + head.cost + 3
    let need := max (head.need - (tail.frames + 2)) (tail.need - 1)
    return ⟨head.values ++ tail.values, frames, need, by
      intro _ t stable n k
      rw [show n + frames + 1 = n+1 + tail.frames + 1 + head.cost + 2 by
        unfold frames; omega, head.run t stable]
      by_cases enough : need ≤ n
      · rw [ite_eq_left enough, ite_eq_left (show head.need ≤ n+1 + tail.frames + 1 by unfold need at enough; omega),
          tail.run t stable, ite_eq_left (show tail.need ≤ n+1 by unfold need at enough; omega)]
        match tail.values with
        | [] | [_] | _ :: _ :: _ => rfl
      · rw [ite_eq_right enough]
        split
        · rw [tail.run t stable, ite_eq_right (show ¬tail.need ≤ n+1 by unfold need at enough; omega)]
        · rfl⟩

private theorem discard (vs : List Val) (n : Nat) :
    (Machine.run (n+2) (.ret (.vals vs), [.arrayDone, .exprStmt]) >>= Ret.flow? : M w Flow) =
      (if n = 0 then alloc (arrayObject vs) >>= fun _ => outOfFuel else alloc (arrayObject vs) >>= fun _ => pure .normal) := by
  have step : (Machine.run (n+2) (.ret (.vals vs), [.arrayDone, .exprStmt]) : M w Ret) =
      (Next.over [.exprStmt] <$> guarded (do give (.val (.obj (← alloc (arrayObject vs))))) >>=
        Machine.run (n+1)) := by
    match vs with
    | [] | [_] | _ :: _ :: _ => rfl
  rw [step]
  funext t
  cases n <;> simp only [Nat.succ_ne_zero, ↓reduceIte, map_eq_pure_bind, guarded, attempt, M.bind_apply, alloc] <;>
    cases t.heap[t.region]? <;> rfl

/-- An exchange requires four ticks after the operands, as in the
original reached-state rule. The budget certificate below additionally
describes the shorter runs. -/
private structure Reached (peer : Nat) (s : State w) (env : Env) (es : List Expr) (n : Nat) where
  values : List Val
  extra : Nat
  run : ∀ t : State w, Stable peer s t → ∀ k,
    Machine.run (n+6) (.args env es, k) t =
      Machine.run (extra+4) (.ret (.vals values), k) t

private def reached? (peer : Nat) (s : State w) (env : Env) (es : List Expr) (n : Nat) :
    Option (Reached peer s env es n) := do
  let args ← elements? peer s env es
  if ready : args.frames ≤ n+1 ∧ args.need ≤ n+5 - args.frames then
    let m := n+1 - args.frames
    return ⟨args.values, m, by
      intro t stable k
      rw [show n+6 = m+4 + args.frames + 1 by unfold m; omega, args.run t stable,
        ite_eq_left (show args.need ≤ m+4 by unfold m; omega)]⟩
  else none

def reduce? (peer : Nat) (s : State w) (n : Nat) :
    (u : LinkedUnit) → Option (Reduction peer s n u)
  | (id, .decl .const x (.arr es), env) => do
    if ready : LinkedBehavior.inRegion (id+1) env x then
      let args ← reached? peer s env es n
      let obj := arrayObject args.values
      return ⟨(alloc obj >>= fun a => initVar env x (.obj a) >>= fun _ => pure .normal),
        (local_alloc obj).bind' fun a =>
          (local_initVar (fun _ h => inRegion_owns ready h) _).bind' fun _ => local_pure _, by
        intro t stable
        change (Machine.run (n+6) (.args env es, [.arrayDone, .declStmt env .const x]) >>= Ret.flow?) t = _
        rw [M.bind_apply, args.run t stable, ← M.bind_apply, OrderedMachine.arrayValues,
          OrderedMachine.arrayRun, bind_assoc]
        exact congrFun (M.bind_congr rfl fun a => SharedPrefix.finish env .const x (.obj a) args.extra) t⟩
    else none
  | (_, .expr (.arr es), env) => do
    let args ← reached? peer s env es n
    let obj := arrayObject args.values
    return ⟨(alloc obj >>= fun _ => pure .normal), (local_alloc obj).bind' fun _ => local_pure _, by
      intro t stable
      change (Machine.run (n+6) (.args env es, [.arrayDone, .exprStmt]) >>= Ret.flow?) t = _
      rw [M.bind_apply, args.run t stable, ← M.bind_apply, discard, ite_eq_right (show args.extra+2 ≠ 0 by omega)]⟩
  | _ => none

/-- ArrayAccumulation finishes by allocating the array, then either
storing its reference in the checked binding or discarding it. -/
private def publish (o : Obj) (dest : Option Addr) : M w Flow := do
  let a ← alloc o
  match dest with
  | none => pure .normal
  | some cell => setCell cell (.obj a) >>= fun _ => pure .normal

private theorem declare {env : Env} {x : Name} {c : Addr}
    (bound : env.vars.lookup x = some c) (o : Obj) (n : Nat) :
    (OrderedMachine.arrayRun env .const x o (n+2) >>= Ret.flow?) s =
      if n = 0 then (alloc o >>= fun _ => outOfFuel) s else publish o (some c) s := by
  rw [OrderedMachine.arrayRun, bind_assoc]
  simp only [publish, M.bind_apply]
  cases made : alloc o s with
  | ok a t =>
    change ((Next.over [] <$> guarded (do
        initVar env x (.obj a)
        give (.flow .normal))) >>= Machine.run n >>= Ret.flow?) t = _
    simp only [initVar, bound]
    cases n <;> rfl
  | _ => cases n <;> rfl

/-- Two ticks reach the arguments, one ends them, and two more allocate
and bind or discard the result. The final stop needs one more tick.
At exactly five plus the operand cost, allocation can still fail. -/
private structure ArrayStep (peer : Nat) (s : State w) (u : LinkedUnit) where
  obj : Obj
  dest : Option Addr
  frames : Nat
  need : Nat
  run : ∀ {v : World} (t : State v), Stable peer s t →
    ∀ n : Nat,
    Machine.execStmt (n + frames + 5) u.env u.stmt t =
      if need ≤ n+2 then
        if n = 0 then (alloc obj >>= fun _ => outOfFuel) t else publish obj dest t
      else .fuel

private def arrayStep? (peer : Nat) (s : State w) :
    (u : LinkedUnit) → Option (ArrayStep peer s u)
  | (id, .decl .const x (.arr es), env) => do
    if LinkedBehavior.inRegion (id+1) env x then
      let some dest := (env.vars.lookup x).attach | none
      guard (s.cellAt dest.val).isSome
      let args ← elements? peer s env es
      return ⟨arrayObject args.values, some dest.val, args.frames, args.need, by
        intro _ t stable n
        change (Machine.run (n + args.frames + 3) (.args env es, [.arrayDone, .declStmt env .const x]) >>= Ret.flow?) t = _
        rw [show n + args.frames + 3 = n+2 + args.frames + 1 by omega, M.bind_apply, args.run t stable]
        by_cases h : args.need ≤ n+2
        · rw [ite_eq_left h, ite_eq_left h, ← M.bind_apply, OrderedMachine.arrayValues]
          exact declare dest.property _ _
        · rw [ite_eq_right h, ite_eq_right h]⟩
    else none
  | (_, .expr (.arr es), env) => do
    let args ← elements? peer s env es
    return ⟨arrayObject args.values, none, args.frames, args.need, by
      intro _ t stable n
      change (Machine.run (n + args.frames + 3) (.args env es, [.arrayDone, .exprStmt]) >>= Ret.flow?) t = _
      rw [show n + args.frames + 3 = n+2 + args.frames + 1 by omega, M.bind_apply, args.run t stable]
      by_cases h : args.need ≤ n+2
      · rw [ite_eq_left h, ite_eq_left h, ← M.bind_apply, discard]
        cases n <;> rfl
      · rw [ite_eq_right h, ite_eq_right h]⟩
  | _ => none

/-- For a checked allocation, the five-tick boundary always exhausts
fuel. At larger budgets only the iterator tests can still fail. -/
private def linked? {s : State World.probe} {u : LinkedUnit} (plan : ArrayStep u.id s u) :
    Option {next // ∀ n w d,
      CoreJS.inRegion u.id (Machine.execStmt (n + plan.frames + 5) u.env u.stmt) (linkState w d s) =
        if 0 < n ∧ plan.need ≤ n+2 then .ok .normal (linkState w d next) else .fuel} := do
  match ok : CoreJS.inRegion u.id (publish plan.obj plan.dest) s with
  | .ok .normal next =>
    return ⟨next, by
      intro n w d
      have actual := plan.run {linkState w d s with region := u.id+1}
        ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n
      simp only [CoreJS.inRegion, modifyState, M.bind_apply] at ok ⊢
      rw [actual]
      by_cases enough : plan.need ≤ n+2
      · rw [ite_eq_left enough]
        simp only [publish, alloc, M.bind_apply, linkState] at ok ⊢
        cases found : s.heap[u.id+1]? with
        | none => rw [found] at ok; contradiction
        | some objects =>
          rw [found] at ok
          cases dest : plan.dest <;> rw [dest] at ok <;> cases ok <;>
            cases n <;> simp only [enough, and_true, Nat.lt_add_one_iff, Nat.zero_le,
              Nat.lt_irrefl, Nat.succ_ne_zero, ↓reduceIte] <;> rfl
      · rw [ite_eq_right enough, ite_eq_right (fun h => enough h.2)]⟩
  | _ => none

/-- Arrays and declarations use the same linked statement certificate. -/
abbrev UnitBudget := MachineDeclaration.Budget

theorem declared {env : Env} {x : Name} {c a : Addr} {vs : List Val}
    (bound : env.vars.lookup x = some c) (made : alloc (arrayObject vs) s = .ok a t) (n : Nat) :
    (Machine.run (n+2) (.ret (.vals vs), [.arrayDone, .declStmt env .const x]) >>= Ret.flow?) s =
      if n = 0 then .fuel else .ok .normal (t.assign c (.obj a)) := by
  rw [OrderedMachine.arrayValues, declare bound]
  cases n <;> simp only [Nat.succ_ne_zero, ↓reduceIte, publish, M.bind_apply, made] <;> rfl

theorem discarded {a : Addr} {vs : List Val}
    (made : alloc (arrayObject vs) s = .ok a t) (n : Nat) :
    (Machine.run (n+2) (.ret (.vals vs), [.arrayDone, .exprStmt]) >>= Ret.flow?) s =
      if n = 0 then .fuel else .ok .normal t := by
  rw [discard]
  cases n <;> simp only [Nat.succ_ne_zero, ↓reduceIte, M.bind_apply, made] <;> rfl

/-- Extend the successful allocation law down to every shorter run. -/
theorem budgetOfRun {s next : State World.probe} {u : LinkedUnit} {frames need : Nat}
    (run : ∀ n w d,
      CoreJS.inRegion u.id (Machine.execStmt (n + frames + 5) u.env u.stmt) (linkState w d s) =
        if 0 < n ∧ need ≤ n+2 then .ok .normal (linkState w d next) else .fuel)
    (fuel : Nat) (w : World) (d : Display) :
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
      if fuel < frames + 3 + max 3 need then .fuel else .ok .normal (linkState w d next) := by
  by_cases large : frames + 5 ≤ fuel
  · obtain ⟨m, rfl⟩ := Nat.exists_eq_add_of_le large
    rw [show frames + 5 + m = m + frames + 5 by omega, run]
    by_cases h : 0 < m ∧ need ≤ m+2
    · rw [ite_eq_left h, ite_eq_right (show ¬m + frames + 5 < (frames + 3 + max 3 need) by omega)]
    · rw [ite_eq_right h, ite_eq_left (show m + frames + 5 < (frames + 3 + max 3 need) by omega)]
  · have small := run 0 w d
    rw [ite_eq_right (show ¬(0 < 0 ∧ need ≤ 0+2) by omega)] at small
    rw [ite_eq_left (show fuel < (frames + 3 + max 3 need) by omega)]
    exact Machine.Suspending.unitStep_fuel_of_le (by omega) small

/-- Preserve the hole positions encoded by the lowered sparse array.
The argument budget is separate from allocation, binding and return. -/
def sparseBudget? (s : State World.probe) : (u : LinkedUnit) → Option (UnitBudget s u)
  | (id, .decl .const x (.prim (.sparseArray holes) es), env) => do
    let e := Expr.prim (.sparseArray holes) es
    let ⟨(cost,o),hit⟩ ← (OrderedMachine.array? e).attach
    MachineDeclaration.allocation? s id env x e o (cost+3) (by
      intro w start t a dest bound made n
      rw [OrderedMachine.arrayDecl hit]
      match h : n - cost with
      | 0 => rw [ite_eq_left (by omega)]; rfl
      | 1 =>
        rw [ite_eq_left (by omega), OrderedMachine.arrayRun, bind_assoc]
        simp only [M.bind_apply, made]
        rfl
      | m+2 =>
        rw [declare bound]
        cases m with
        | zero => simp only [ite_eq_left (show n < cost+3 by omega), ↓reduceIte, M.bind_apply, made]; rfl
        | succ k =>
          rw [ite_eq_right (show ¬n < cost+3 by omega), ite_eq_right (by omega)]
          simp only [publish, M.bind_apply, made]
          rfl)
  | _ => none

/-- ArrayAccumulation takes two entry steps and an empty argument step
in addition to the operand frames. Its remaining budget must cover both
the iterator requirements and the three steps to publish and stop. -/
def arrayBudget? (s : State World.probe) (u : LinkedUnit) : Option (UnitBudget s u) := do
  let plan ← arrayStep? u.id s u
  let ⟨next, run⟩ ← linked? plan
  return ⟨plan.frames + 3 + max 3 plan.need, next, fun fuel w _ d => budgetOfRun run fuel w d⟩

/-- Closed [ArrayAccumulation](https://tc39.es/ecma262/#sec-runtime-semantics-arrayaccumulation)
syntax: string tables and scalar literals, with at least one declaration
spreading a binding. The machine checks each binding and its live array
descriptors at the point of use, including reused spread results. -/
def closedSpread (units : List LinkedUnit) : Bool := Id.run do
  let mut declared := false
  for u in units do
    let (binding, expr) ← match u.stmt with
      | .decl .const _ e => pure (true, e)
      | .expr e => pure (false, e)
      | _ => return false
    match expr with
    | .str _ | .num _ => pure ()
    | .arr es =>
      for arg in es do
        match arg with
        | .str _ => pure ()
        | .spreadArg (.var _) => declared := declared || binding
        | _ => return false
    | _ => return false
  return declared

end Debundle.Checker.MachineDenseSpread

end
