module

public import Operations.MachineReduction
public import Operations.MachineProjection
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.DenseArraySpread

public section

/-! Reached-state ArrayAccumulation for literals, own data properties
and lexical spreads of dense string arrays. Check the live cells, array
indices and iterator descriptors after the prefix. All cells and objects
read by an operand must be outside the region the peer can replace. -/

namespace EsmSplit.Approaches.Operations.MachineDenseSpread

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineReduction

variable {w : World} {s t : State w} {peer : Nat}

private theorem nativeOfStable (h : Stable peer s t) (native : NativeArrayIteration s) :
    NativeArrayIteration t := by
  apply native.ofProps
  · rw [h.heap arrayProto (by exact Nat.zero_ne_add_one _)]
  · rw [h.heap arrayIteratorProto (by exact Nat.zero_ne_add_one _)]

/-- ArrayAccumulation (#sec-runtime-semantics-arrayaccumulation) for a
spread of a live lexical array. GetIterator (#sec-getiterator) and the
native iterator steps consume the machine's remaining iterator budget,
even when the operand produces no elements. -/
private theorem spreadHead (env : Env) (addr : Addr) (vs : List Val)
    (tail : List Expr) (k : List Frame) (n : Nat)
    (values : iteratorValues n (Machine.call true n) (.obj addr) s = .ok vs s) :
    Machine.run true (n+1) (.ret (.val (.obj addr)), .argHead env true tail :: k) s =
      Machine.run true n (.args env tail, .argTail vs :: k) s := by
  change (Next.over k <$> guarded (do
    let front ← iteratorValues n (Machine.call true n) (.obj addr)
    pure (.args env tail, [.argTail front])) >>= Machine.run true n) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, values]
  rfl

open MachineProjection (pathExtra Reads)

private structure Path (peer : Nat) (s : State w) (env : Env) (e : Expr) where
  value : Val
  run : ∀ t, Stable peer s t → Reads t env e (pathExtra e + 1) value

private def path? (peer : Nat) (s : State w) (env : Env) (e : Expr) :
    Option (Path peer s env e) := do
  let path ← MachineProjection.path? (fun a => a.region ≠ peer+1) s env e
  if safe : path.root.region ≠ peer+1 then
    return ⟨path.value, fun t h => path.replay t (h.cells path.root safe) h.heap⟩
  else none

private structure Head (peer : Nat) (s : State w) (env : Env) (e : Expr) (n : Nat) where
  values : List Val
  run : ∀ t, Stable peer s t → ∀ tail k,
    Machine.run true (n + pathExtra e + 3) (.args env (e :: tail), k) t =
      Machine.run true n (.args env tail, .argTail values :: k) t

private def head? (peer : Nat) (s : State w) (env : Env) (n : Nat) :
    (e : Expr) → Option (Head peer s env e n)
  | .spreadArg (.var name) => do
    let path ← path? peer s env (.var name)
    match recv : path.value with
    | .obj addr =>
      if safe : addr.region ≠ peer+1 then
        match atObj : s.objAt addr with
        | none => none
        | some o =>
          let ⟨native⟩ ← nativeArrayIteration? s
          let snapshot ← denseStringSnapshot? o
          if enough : snapshot.texts.length < n then
            return ⟨snapshot.texts.map Val.str, by
              intro t stable tail k
              change Machine.run true (n+1 + (pathExtra (.var name) + 1))
                (.expr env (.var name), .argHead env true tail :: k) t = _
              rw [path.run t stable, recv]
              apply spreadHead
              rw [snapshot.iterate ((stable.heap addr safe).trans atObj) (nativeOfStable stable native),
                  ite_eq_left enough]⟩
          else none
      else none
    | _ => none
  | .get base key => do
    let path ← path? peer s env (.get base key)
    return ⟨[path.value], by
      intro t stable tail k
      rw [show n + pathExtra (.get base key) + 3 = n+1 + (pathExtra (.get base key) + 1) + 1 by omega]
      change Machine.run true (n+1 + (pathExtra (.get base key) + 1))
        (.expr env (.get base key), .argHead env false tail :: k) t = _
      rw [path.run t stable]
      rfl⟩
  | e =>
    match lit : e.literalValue? with
    | none => none
    | some v => some ⟨[v], by
        intro t _ tail k
        have zero : pathExtra e = 0 := by cases e <;> simp_all [pathExtra, Expr.literalValue?]
        rw [zero, Nat.add_zero]
        exact congrFun (OrderedMachine.literalHead lit env tail k n) t⟩

private structure Elements (peer : Nat) (s : State w) (env : Env) (es : List Expr) (fuel : Nat) where
  values : List Val
  left : Nat
  run : ∀ t, Stable peer s t → ∀ k,
    Machine.run true fuel (.args env es, k) t =
      Machine.run true left (.ret (.vals values), k) t

/-- Charge each operand at its own argHead, including any property lookups.
Unwinding its argTail costs one transition regardless of how many values
it yielded. Carry the remaining fuel so each operand is visited once. -/
private def elements? (peer : Nat) (s : State w) (env : Env) :
    (es : List Expr) → (fuel : Nat) → Option (Elements peer s env es fuel)
  | [], 0 => none
  | [], n+1 => some ⟨[], n, fun _ _ _ => rfl⟩
  | e :: es, fuel => do
    if enough : pathExtra e + 3 ≤ fuel then
      let n := fuel - (pathExtra e + 3)
      let head ← head? peer s env n e
      let tail ← elements? peer s env es n
      match rest : tail.left with
      | 0 => none
      | m+1 =>
        return ⟨head.values ++ tail.values, m, by
          intro t stable k
          rw [show fuel = n + pathExtra e + 3 by unfold n; omega,
            head.run t stable, tail.run t stable, rest]
          match tail.values with
          | [] | [_] | _ :: _ :: _ => rfl⟩
    else none

private theorem discard (vs : List Val) (n : Nat) :
    (Machine.run true (n+4) (.ret (.vals vs), [.arrayDone, .exprStmt]) >>= Ret.flow? : M w Flow) =
      (alloc (arrayObject vs) >>= fun _ => pure .normal) := by
  have step : (Machine.run true (n+4) (.ret (.vals vs), [.arrayDone, .exprStmt]) : M w Ret) =
      (Next.over [.exprStmt] <$> guarded (do give (.val (.obj (← alloc (arrayObject vs))))) >>=
        Machine.run true (n+3)) := by
    match vs with
    | [] | [_] | _ :: _ :: _ => rfl
  rw [step]
  funext t
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, alloc]
  cases t.heap[t.region]? <;> rfl

def reduce? (peer : Nat) (s : State w) (n : Nat) :
    (u : LinkedUnit) → Option (Reduction peer s n u)
  | (id, .decl .const x (.arr es), env) => do
    if ready : LinkedBehavior.inRegion (id+1) env x then
      let args ← elements? peer s env es (n+6)
      match rest : args.left with
      | m+4 =>
        let obj := arrayObject args.values
        return ⟨(alloc obj >>= fun a => initVar env x (.obj a) >>= fun _ => pure .normal),
          (local_alloc obj).bind' fun a =>
            (local_initVar (fun _ h => inRegion_owns ready h) _).bind' fun _ => local_pure _, by
          intro t stable
          change (Machine.run true (n+6) (.args env es, [.arrayDone, .declStmt env .const x]) >>= Ret.flow?) t = _
          rw [M.bind_apply, args.run t stable, rest, ← M.bind_apply, OrderedMachine.arrayValues,
            OrderedMachine.arrayRun, bind_assoc]
          exact congrFun (M.bind_congr rfl fun a => SharedPrefix.finish env .const x (.obj a) m) t⟩
      | _ => none
    else none
  | (_, .expr (.arr es), env) => do
    let args ← elements? peer s env es (n+6)
    match rest : args.left with
    | m+4 =>
      let obj := arrayObject args.values
      return ⟨(alloc obj >>= fun _ => pure .normal), (local_alloc obj).bind' fun _ => local_pure _, by
        intro t stable
        change (Machine.run true (n+6) (.args env es, [.arrayDone, .exprStmt]) >>= Ret.flow?) t = _
        rw [M.bind_apply, args.run t stable, rest, ← M.bind_apply, discard]⟩
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineDenseSpread

end
