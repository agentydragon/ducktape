module

public import EsmSplit.CoreJS.Scope

@[expose] public section

/-! A retained method can throw before a later capture is read. Check the
callee and argument reads in the method's live environment. -/

namespace CoreJS.UndefinedCall

/-- Evaluating ordinary binding arguments neither hands their values to the
world nor reads their properties, even when those values are callable. -/
private theorem arguments {env : Env} {s : State w} (names : List Name)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s) (n : Nat) :
    ∃ values, evalArgs (n + names.length + 1) env (names.map Expr.var) s = .ok values s := by
  induction names with
  | nil => exact ⟨[], rfl⟩
  | cons x xs ih =>
    obtain ⟨v, read⟩ := reads x List.mem_cons_self
    obtain ⟨vs, tail⟩ := ih (fun y hy => reads y (List.mem_cons_of_mem _ hy))
    refine ⟨v :: vs, ?_⟩
    simp only [List.length_cons, List.map_cons, Nat.add_succ, evalArgs, Expr.argument,
      evalExpr, Bool.false_eq_true, ↓reduceIte, pure_bind, M.bind_apply, read, tail]
    rfl

/-- The binding pattern and all following statements are unreachable. The
arguments must be plain live reads: an argument getter could otherwise run
before the type error. The bound pays for each argument and the enclosing
statement. -/
theorem bind_throws {env : Env} {s : State w} {callee : Name} {names : List Name}
    (undef : readVar env callee s = .ok .undef s)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s)
    (kind : DeclKind) (pattern : BindingPattern) (tail : List Stmt) (n : Nat) :
    execStmts (n + names.length + 4) env
        (.bind kind pattern (.call (.var callee) (names.map Expr.var)) :: tail) s =
      Error.raiseType "not a function" s := by
  obtain ⟨vs, args⟩ := arguments names reads n
  simp only [execStmts, execStmt, evalExpr, continueBody, directExprCall, M.bind_apply, undef, args]
  have fails : callFn (n + names.length + 1) .undef .undef vs s =
      Error.raiseType "not a function" s := by rfl
  rw [fails]
  cases hp : Error.prototype? w.errorRealm (some .type) <;>
    cases row : s.heap[s.region]? <;>
    simp only [Error.raiseType, Error.raiseNative, hp, M.bind_apply, alloc, row, throwVal, throwErr]

private theorem arguments_fuel {env : Env} {s : State w} (names : List Name)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s) (n : Nat) (low : n ≤ names.length) :
    evalArgs n env (names.map Expr.var) s = .fuel := by
  induction names generalizing n with
  | nil =>
    have : n = 0 := by simpa using low
    subst n
    rfl
  | cons x xs ih =>
    cases n with
    | zero => rfl
    | succ n =>
      cases n with
      | zero => rfl
      | succ n =>
        obtain ⟨v, read⟩ := reads x List.mem_cons_self
        have tail := ih (fun y hy => reads y (List.mem_cons_of_mem _ hy)) (n + 1)
          (by simpa only [List.length_cons, Nat.succ_le_succ_iff] using low)
        simp only [List.map_cons, evalArgs, Expr.argument, evalExpr, Bool.false_eq_true,
          ↓reduceIte, pure_bind, M.bind_apply, read]
        rw [tail]

/-- All smaller fuel bounds run out before the type error. -/
theorem bind_fuel {env : Env} {s : State w} {callee : Name} {names : List Name}
    (undef : readVar env callee s = .ok .undef s)
    (reads : ∀ x ∈ names, ∃ v, readVar env x s = .ok v s)
    (kind : DeclKind) (pattern : BindingPattern) (tail : List Stmt) (n : Nat)
    (low : n < names.length + 4) :
    execStmts n env (.bind kind pattern (.call (.var callee) (names.map Expr.var)) :: tail) s = .fuel := by
  match n with
  | 0 | 1 | 2 | 3 => rfl
  | n + 4 =>
    have args := arguments_fuel names reads (n + 1) (by omega)
    simp only [execStmts, execStmt, evalExpr, continueBody, directExprCall, M.bind_apply, undef, args]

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
    (∀ x ∈ arguments, ∃ v, readVar env x s = .ok v s) → ∀ fuel,
    execStmts fuel env body s =
      if arguments.length + 4 ≤ fuel then Error.raiseType "not a function" s else .fuel

def check? : (body : List Stmt) → Option (Guard body)
  | .bind kind pattern (.call (.var callee) args) :: tail => do
    let ⟨names, ⟨same⟩⟩ ← variableArguments? args
    return ⟨callee, names, by
      subst args
      intro w env s undef reads fuel
      split
      next enough =>
        obtain ⟨extra, rfl⟩ := Nat.exists_eq_add_of_le enough
        simpa only [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using
          bind_throws undef reads kind pattern tail extra
      next below => exact bind_fuel undef reads kind pattern tail fuel (by omega)⟩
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
    (∀ x ∈ arguments, ∃ v, readVar env x t = .ok v t) → ∀ fuel,
    execStmts fuel env body s =
      if arguments.length + 5 ≤ fuel then Error.raiseType "not a function" t else .fuel

/-- Recognize an empty local declaration followed by a checked binding call. -/
def methodGuard? : (body : List Stmt) → Option (MethodGuard body)
  | .decl .let_ localName .undef :: rest => do
    let g ← check? rest
    return ⟨localName, g.callee, g.arguments, by
      intro w env s t init undef reads fuel
      match fuel with
      | 0 | 1 | 2 => rfl
      | n + 3 =>
        have first : execStmt (n + 2) env (.decl .let_ localName .undef) s = .ok .normal t := by
          have empty : evalExpr (n + 1) env .undef s = .ok .undef s := rfl
          simp only [execStmt, M.bind_apply, empty, init]
          rfl
        simp only [execStmts, continueBody, M.bind_apply, first, g.run env t undef reads (n + 2),
          Nat.succ_le_succ_iff]⟩
  | _ => none

end CoreJS.UndefinedCall

end
