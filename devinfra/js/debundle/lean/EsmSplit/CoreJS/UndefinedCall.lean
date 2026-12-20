module

public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

/-! A retained method can throw before a later capture is read. Check the
callee and argument reads in the method's live environment. -/

namespace CoreJS.UndefinedCall

open Machine

/-- A plain binding argument takes four transitions: enter the operand,
read it, start the remaining arguments, then prepend the value. -/
private theorem arguments {env : Env} {s : State w} (names : List Name)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s) :
    ∃ values, ∀ k n, run (n + 4 * names.length + 1) (.args env (names.map Expr.var), k) s =
      run n (.ret (.vals values), k) s := by
  induction names with
  | nil => exact ⟨[], fun _ _ => rfl⟩
  | cons x xs ih =>
    obtain ⟨v, read⟩ := reads x List.mem_cons_self
    obtain ⟨vs, tail⟩ := ih (fun y hy => reads y (List.mem_cons_of_mem _ hy))
    refine ⟨v :: vs, fun k n => ?_⟩
    rw [List.length_cons, show n + 4 * (xs.length+1) + 1 = n+1+4*xs.length+1+1+1+1 by omega]
    change run (n+1+4*xs.length+1+1+1)
      (.expr env (.var x), .argHead env false (xs.map Expr.var) :: k) s = _
    rw [Evaluates.named read]
    change run (n+1+4*xs.length+1) (.args env (xs.map Expr.var), .argTail [v] :: k) s = _
    rw [tail]
    cases vs with
    | nil => rfl
    | cons y ys => cases ys <;> rfl

/-- Dispatch after the reads. The remaining two frames are the binding
and the rest of the statement list. -/
private theorem atCall {env : Env} {s : State w} {callee : Name} {names : List Name}
    (undef : readVar env callee s = .ok .undef s)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s)
    (kind : DeclKind) (pattern : BindingPattern) (tail : List Stmt) (n : Nat) :
    ∃ vs, run (n + 4 * names.length + 6)
        (.stmts env (.bind kind pattern (.call (.var callee) (names.map Expr.var)) :: tail), []) s =
      run n (.ret (.vals vs), [.callArgs .undef .undef, .bindStmt env kind pattern, .stmtsRest env tail]) s := by
  obtain ⟨vs, same⟩ := arguments names reads
  refine ⟨vs, ?_⟩
  change run (n+4*names.length+1+1+1+1)
    (.expr env (.call (.var callee) (names.map Expr.var)), [.bindStmt env kind pattern, .stmtsRest env tail]) s = _
  rw [(Evaluates.beforeArguments (.named undef) _ _ (n+4*names.length+1)).1]
  exact same _ _

private theorem dispatch {s : State w} (env : Env) (kind : DeclKind) (pattern : BindingPattern)
    (tail : List Stmt) (vs : List Val) (n : Nat) :
    run (n+2) (.ret (.vals vs), [.callArgs .undef .undef, .bindStmt env kind pattern, .stmtsRest env tail]) s =
      ((Next.over [.bindStmt env kind pattern, .stmtsRest env tail] <$>
        guarded (do give (.val (← Error.raiseType "not a function")))) >>= run (n+1)) s := by
  have atArgs : run (n+2) (.ret (.vals vs), [.callArgs .undef .undef, .bindStmt env kind pattern, .stmtsRest env tail]) s =
      ((Next.over [.bindStmt env kind pattern, .stmtsRest env tail] <$>
    guarded (do give (.val (← Machine.call (n+1) .undef .undef vs)))) >>= run (n+1)) s := by
    cases vs with
    | nil => rfl
    | cons x xs => cases xs <;> rfl
  rw [atArgs]
  have fails : Machine.call (n+1) .undef .undef vs s = Error.raiseType "not a function" s := by rfl
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, fails]

/-- A binding pattern and the remaining statements are unreachable. Pay
for dispatch and for unwinding both frames before reporting the throw. -/
theorem bind_throws {env : Env} {s : State w} {callee : Name} {names : List Name}
    (undef : readVar env callee s = .ok .undef s)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s)
    (kind : DeclKind) (pattern : BindingPattern) (tail : List Stmt) (n : Nat) :
    run (n + 4 * names.length + 10)
        (.stmts env (.bind kind pattern (.call (.var callee) (names.map Expr.var)) :: tail), []) s =
      Error.raiseType "not a function" s := by
  obtain ⟨vs, hit⟩ := atCall undef reads kind pattern tail (n+4)
  rw [show n + 4 * names.length + 10 = n+4+4*names.length+6 by omega, hit, dispatch]
  cases hp : Error.prototype? w.errorRealm (some .type) <;>
    cases row : s.heap[s.region]? <;>
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, Error.raiseType, Error.raiseNative, hp, alloc,
      row, throwVal, throwErr] <;> rfl

/-- If the active region exists the error can be allocated. One less
tick leaves it on the stack; smaller budgets exhaust by monotonicity. -/
theorem bind_fuel {env : Env} {s : State w} {callee : Name} {names : List Name}
    (undef : readVar env callee s = .ok .undef s)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s)
    (region : s.region < s.heap.size)
    (kind : DeclKind) (pattern : BindingPattern) (tail : List Stmt) (n : Nat)
    (low : n < 4 * names.length + 10) :
    run n (.stmts env (.bind kind pattern (.call (.var callee) (names.map Expr.var)) :: tail), []) s = .fuel := by
  apply (Suspending.mono n (4 * names.length + 9) (W := w) (by omega)).run _ s |>.elim id
  intro same
  obtain ⟨vs, hit⟩ := atCall undef reads kind pattern tail 3
  rw [same, show 4 * names.length + 9 = 3 + 4 * names.length + 6 by omega, hit, dispatch]
  have row : s.heap[s.region]? = some s.heap[s.region] := by simp [region]
  cases hp : Error.prototype? w.errorRealm (some .type) <;>
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, Error.raiseType, Error.raiseNative, hp, alloc,
      row, throwVal, throwErr] <;> rfl

def variableArguments? : (args : List Expr) →
    Option ((names : List Name) × PLift (names.map Expr.var = args))
  | [] => some ⟨[], ⟨rfl⟩⟩
  | .var x :: rest => do
    let ⟨names, ⟨same⟩⟩ ← variableArguments? rest
    return ⟨x :: names, ⟨by simp only [List.map_cons, same]⟩⟩
  | _ => none

/-- The checked guard describes the environment at the binding statement.
A caller carrying this across a host call must keep the callee undefined at
every reentrant invocation of the method. -/
structure Guard (body : List Stmt) where
  callee : Name
  arguments : List Name
  run : ∀ {w : World} (env : Env) (s : State w),
    readVar env callee s = .ok .undef s →
    (∀ x ∈ arguments, ∃ v, readVar env x s = .ok v s) →
    s.region < s.heap.size → ∀ fuel,
    run fuel (.stmts env body, []) s =
      if 4 * arguments.length + 10 ≤ fuel then Error.raiseType "not a function" s else .fuel

def check? : (body : List Stmt) → Option (Guard body)
  | .bind kind pattern (.call (.var callee) args) :: tail => do
    let ⟨names, ⟨same⟩⟩ ← variableArguments? args
    return ⟨callee, names, by
      subst args
      intro w env s undef reads region fuel
      split
      next enough =>
        obtain ⟨extra, rfl⟩ := Nat.exists_eq_add_of_le enough
        simpa only [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using
          bind_throws undef reads kind pattern tail extra
      next below => exact bind_fuel undef reads region kind pattern tail fuel (by omega)⟩
  | _ => none

/-- The first statement initializes a lexical local. Its write is visible in
the state returned by the throw. The callee and argument reads are checked
in that state, so aliasing the new local cannot invalidate these premises. -/
structure MethodGuard (body : List Stmt) where
  localName : Name
  callee : Name
  arguments : List Name
  run : ∀ {w : World} (env : Env) (s t : State w),
    initVar env localName .undef s = .ok () t →
    readVar env callee t = .ok .undef t →
    (∀ x ∈ arguments, ∃ v, readVar env x t = .ok v t) →
    t.region < t.heap.size → ∀ fuel,
    run fuel (.stmts env body, []) s =
      if 4 * arguments.length + 15 ≤ fuel then Error.raiseType "not a function" t else .fuel

/-- Recognize an empty local declaration followed by a checked binding call. -/
def methodGuard? : (body : List Stmt) → Option (MethodGuard body)
  | .decl .let_ localName .undef :: rest => do
    let g ← check? rest
    return ⟨localName, g.callee, g.arguments, by
      intro w env s t init undef reads region fuel
      match fuel with
      | 0 | 1 | 2 | 3 => rw [ite_eq_right (by omega)]; rfl
      | m + 4 =>
        change ((Next.over [.stmtsRest env rest] <$>
          guarded (do initVar env localName .undef; give (.flow .normal))) >>= run m) s = _
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, init]
        cases m with
        | zero => rw [ite_eq_right (by omega)]; rfl
        | succ n =>
          change run n (.stmts env rest, []) t = _
          simpa only [Nat.succ_le_succ_iff] using g.run env t undef reads region n⟩
  | _ => none

end CoreJS.UndefinedCall

end
