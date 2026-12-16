module

public import Operations.OrderedGlobalRead

@[expose] public section

namespace EsmSplit.Approaches.Operations.OrderedCall

open CoreJS CoreJS.Machine

variable {w : World} {e e' : Env} {k l : List Frame}

/-- Two stacks may save different environments. They must agree on both
ways the call can return, with any amount of fuel left. -/
private structure Returns (w : World) (k l : List Frame) : Prop where
  value : ∀ n v, (Machine.run true n (.ret (.val v), k) : M w Ret) =
    Machine.run true n (.ret (.val v), l)
  raised : ∀ n v, (Machine.run true n (.raise v, k) : M w Ret) =
    Machine.run true n (.raise v, l)

private theorem read {x : Name} (same : e.vars.lookup x = e'.vars.lookup x)
    (ret : Returns w k l) (n : Nat) :
    (Machine.run true n (.expr e (.var x), k) : M w Ret) =
      Machine.run true n (.expr e' (.var x), l) := by
  cases n with
  | zero => rfl
  | succ n =>
    have step (env : Env) (stack : List Frame) :
        (Machine.run true (n+1) (.expr env (.var x), stack) : M w Ret) =
          (Next.over stack <$> guarded (do give (.val (← readVar env x))) >>= Machine.run true n) := rfl
    rw [step, step, readVar_agree same]
    exact OrderedGlobalRead.resumeRead _ _ _ n (ret.value n) (ret.raised n)

private theorem invoke (ret : Returns w k l) (f : Val) (vs : List Val) (n : Nat) :
    (Machine.run true n (.ret (.vals vs), .callArgs f .undef :: k) : M w Ret) =
      Machine.run true n (.ret (.vals vs), .callArgs f .undef :: l) := by
  cases n with
  | zero => rfl
  | succ n =>
    have h := OrderedGlobalRead.resumeRead (Machine.call true n f .undef vs) k l n
      (ret.value n) (ret.raised n)
    match vs with
    | [] | [_] | _ :: _ :: _ => exact h

private theorem argument
    (ret : Returns w k l) (f : Val) :
    Returns w (.argHead e false [] :: .callArgs f .undef :: k)
      (.argHead e' false [] :: .callArgs f .undef :: l) := by
  constructor
  · intro n v
    match n with
    | 0 | 1 | 2 => rfl
    | n+3 => exact invoke ret f [v] n
  · intro n v
    match n with
    | 0 | 1 => rfl
    | n+2 => exact ret.raised n v

/-- A function literal allocates the same closure when its free names
resolve to the same cells, even if the surrounding scopes differ. -/
private inductive Callee (e e' : Env) : Expr → Prop where
  | named {x} : e.vars.lookup x = e'.vars.lookup x → Callee e e' (.var x)
  | inlineFunc {f : Func} : Agree f.free e e' → Callee e e' (.func f)

private theorem Callee.eval {f : Expr} (same : Callee e e' f) (ret : Returns w k l) (n : Nat) :
    (Machine.run true n (.expr e f, k) : M w Ret) =
      Machine.run true n (.expr e' f, l) := by
  cases same with
  | named h => exact read h ret n
  | @inlineFunc fn agree =>
    cases n with
    | zero => rfl
    | succ n =>
      have step (env : Env) (stack : List Frame) :
          (Machine.run true (n+1) (.expr env (.func fn), stack) : M w Ret) =
            (Next.over stack <$> guarded (do give (.val (← makeFunc env fn))) >>= Machine.run true n) := rfl
      rw [step, step, makeFunc_agree agree]
      exact OrderedGlobalRead.resumeRead _ _ _ n (ret.value n) (ret.raised n)

private theorem direct {f : Expr} {args : List Expr}
    (callee : Callee e e' f)
    (argv : args = [] ∨ ∃ x, args = [.var x] ∧ e.vars.lookup x = e'.vars.lookup x)
    (ret : Returns w k l) (n : Nat) :
    (Machine.run true n (.expr e (.call f args), k) : M w Ret) =
      Machine.run true n (.expr e' (.call f args), l) := by
  cases n with
  | zero => rfl
  | succ n =>
    apply Callee.eval (w := w) (k := .callCallee e args :: k) (l := .callCallee e' args :: l) callee _ n
    constructor
    · intro m v
      match m with
      | 0 | 1 => rfl
      | m+2 =>
        rcases argv with rfl | ⟨x, rfl, same⟩
        · exact invoke ret v [] m
        · exact read same (argument (e := e) (e' := e') ret v) m
    · intro m v
      match m with
      | 0 => rfl
      | m+1 => exact ret.raised m v

private theorem branch {t : Stmt}
    (body : ∀ n, (Machine.run true n (.stmt e t, []) : M w Ret) =
      Machine.run true n (.stmt e' t, [])) :
    Returns w [.iteTest e t (.block [])] [.iteTest e' t (.block [])] := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      let choose (env : Env) (b : Except Abort Bool) : M w Ret :=
        Next.over [] <$> guarded (do
          if ← lift b then pure (.stmt env t, []) else pure (.stmt env (.block []), []))
          >>= Machine.run true n
      change choose e (toBoolean v w.hostObject) = choose e' (toBoolean v w.hostObject)
      cases toBoolean v w.hostObject with
      | error err => cases err <;> rfl
      | ok b =>
        cases b
        · change (Machine.run true n (.stmt e (.block []), []) : M w Ret) =
            Machine.run true n (.stmt e' (.block []), [])
          match n with
          | 0 | 1 | _+2 => rfl
        · exact body n
  · intro n v; cases n <;> rfl

private theorem guardNot {x : Name} (test : e.vars.lookup x = e'.vars.lookup x)
    {t : Stmt} (body : ∀ n, (Machine.run true n (.stmt e t, []) : M w Ret) =
      Machine.run true n (.stmt e' t, [])) (n : Nat) :
    (Machine.run true (n+2) (.stmt e (.ite (.unary .not (.var x)) t (.block [])), []) : M w Ret) =
      Machine.run true (n+2) (.stmt e' (.ite (.unary .not (.var x)) t (.block [])), []) := by
  let stack (env : Env) := [Frame.iteTest env t (.block [])]
  apply read (w := w) (k := .unaryOperand .not :: stack e) (l := .unaryOperand .not :: stack e') test _ n
  have ret := branch body
  constructor
  · intro m v
    cases m with
    | zero => rfl
    | succ m =>
      exact OrderedGlobalRead.resumeRead (do lift (unop (← getState) .not v))
        (stack e) (stack e') m (ret.value m) (ret.raised m)
  · intro m v
    cases m with
    | zero => rfl
    | succ m => exact ret.raised m v

def simple : List Expr → Bool
  | [] | [.var _] => true
  | _ => false

private theorem inputs {args : List Expr} (ok : simple args = true)
    (same : ∀ x ∈ freeExprs args, e.vars.lookup x = e'.vars.lookup x) :
    args = [] ∨ ∃ x, args = [.var x] ∧ e.vars.lookup x = e'.vars.lookup x := by
  unfold simple at ok
  split at ok
  · exact .inl rfl
  · exact .inr ⟨_, rfl, same _ (by simp [freeExprs, Expr.free])⟩
  · contradiction

private theorem initializeCall {x : Name} {f : Expr} {args : List Expr}
    (dest : e.vars.lookup x = e'.vars.lookup x)
    (callee : Callee e e' f)
    (argv : args = [] ∨ ∃ x, args = [.var x] ∧ e.vars.lookup x = e'.vars.lookup x)
    (kind : DeclKind) (n : Nat) :
    (Machine.execStmt true (n+2) e (.decl kind x (.call f args)) : M w Flow) =
      Machine.execStmt true (n+2) e' (.decl kind x (.call f args)) := by
  unfold Machine.execStmt
  apply M.bind_congr _ (fun _ => rfl)
  apply direct (k := [.declStmt e kind x]) (l := [.declStmt e' kind x]) callee argv _ (n+1)
  exact ⟨OrderedGlobalRead.finish dest kind, fun n v => by cases n <;> rfl⟩

theorem declaration {x f : Name} {args : List Expr}
    (dest : e.vars.lookup x = e'.vars.lookup x)
    (callee : e.vars.lookup f = e'.vars.lookup f)
    (argv : args = [] ∨ ∃ x, args = [.var x] ∧ e.vars.lookup x = e'.vars.lookup x)
    (kind : DeclKind) (n : Nat) :
    (Machine.execStmt true (n+2) e (.decl kind x (.call (.var f) args)) : M w Flow) =
      Machine.execStmt true (n+2) e' (.decl kind x (.call (.var f) args)) :=
  initializeCall dest (.named callee) argv kind n

private theorem expression {f : Name} {args : List Expr}
    (callee : e.vars.lookup f = e'.vars.lookup f)
    (argv : args = [] ∨ ∃ x, args = [.var x] ∧ e.vars.lookup x = e'.vars.lookup x)
    (n : Nat) :
    (Machine.run true n (.stmt e (.expr (.call (.var f) args)), []) : M w Ret) =
      Machine.run true n (.stmt e' (.expr (.call (.var f) args)), []) := by
  cases n with
  | zero => rfl
  | succ n =>
    apply direct (k := [.exprStmt]) (l := [.exprStmt]) (.named callee) argv _ n
    exact ⟨fun _ _ => rfl, fun _ _ => rfl⟩

/-- Direct calls consume only the named inputs and, for a declaration,
the result cell. The guard can skip the call without reading its inputs. -/
def supported : Stmt → Bool
  | .decl _ _ (.call (.func _) args) | .decl _ _ (.call (.var _) args) | .expr (.call (.var _) args)
  | .ite (.unary .not (.var _)) (.expr (.call (.var _) args)) (.block []) => simple args
  | _ => false

theorem same {stmt : Stmt} (agree : Agree stmt.free e e') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt true (n+2) e stmt : M w Flow) = Machine.execStmt true (n+2) e' stmt := by
  unfold supported at ok
  split at ok
  · exact initializeCall (agree.vars _ (by simp [Stmt.free]))
      (.inlineFunc (agree.mono fun x hx => by simp [Stmt.free, Expr.free, hx]))
      (inputs ok fun x hx => agree.vars x (by simp [Stmt.free, Expr.free, hx])) _ n
  · exact declaration (agree.vars _ (by simp [Stmt.free])) (agree.vars _ (by simp [Stmt.free, Expr.free]))
      (inputs ok fun x hx => agree.vars x (by simp [Stmt.free, Expr.free, hx])) _ n
  · unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    exact expression (agree.vars _ (by simp [Stmt.free, Expr.free]))
      (inputs ok fun x hx => agree.vars x (by simp [Stmt.free, Expr.free, hx])) _
  · unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    exact guardNot (agree.vars _ (by simp [Stmt.free, Expr.free]))
      (expression (agree.vars _ (by simp [Stmt.free, Expr.free]))
        (inputs ok fun x hx => agree.vars x (by simp [Stmt.free, Expr.free, hx]))) n
  · contradiction

end EsmSplit.Approaches.Operations.OrderedCall

end
