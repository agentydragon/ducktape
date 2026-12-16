module

public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.Scope

@[expose] public section

namespace EsmSplit.Approaches.Operations.OrderedGlobalRead

open CoreJS CoreJS.Machine

variable {w : World}

/-- Resume a real read on two stacks. Even an abrupt answer carries the
post-read state into unwinding. A decline, violation or exhaustion stops both. -/
theorem resumeRead (m : M w Val) (k l : List Frame) (n : Nat)
    (value : ∀ v, (Machine.run true n (.ret (.val v), k) : M w Ret) =
      Machine.run true n (.ret (.val v), l))
    (raised : ∀ v, (Machine.run true n (.raise v, k) : M w Ret) =
      Machine.run true n (.raise v, l)) :
    ((Next.over k <$> guarded (do give (.val (← m)))) >>= Machine.run true n : M w Ret) =
      ((Next.over l <$> guarded (do give (.val (← m)))) >>= Machine.run true n) := by
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s with
  | ok v next => exact congrFun (value v) next
  | throw v next => exact congrFun (raised v) next
  | _ => rfl

/-- A declaration frame consumes only the destination lookup. At zero
remaining ticks the machine stops before touching either destination. -/
theorem finish {env env' : Env} {x : Name} (same : env.vars.lookup x = env'.vars.lookup x)
    (kind : DeclKind) (n : Nat) (v : Val) :
    (Machine.run true n (.ret (.val v), [.declStmt env kind x]) : M w Ret) =
      Machine.run true n (.ret (.val v), [.declStmt env' kind x]) := by
  cases n with
  | zero => rfl
  | succ =>
    simp only [Machine.run, Config.stop?, Config.finished?, Config.pause?, step, resume,
      initVar_agree same, writeVar_agree same]

/-- Two stacks may save different environments. They must agree on both
ways an expression can return, with any amount of fuel left. -/
structure Returns (w : World) (k l : List Frame) : Prop where
  value : ∀ n v, (Machine.run true n (.ret (.val v), k) : M w Ret) =
    Machine.run true n (.ret (.val v), l)
  raised : ∀ n v, (Machine.run true n (.raise v, k) : M w Ret) =
    Machine.run true n (.raise v, l)

/-- Both forms produce a value in one entry step. GetBindingValue reads a
binding now. OrdinaryFunctionCreate (#sec-ordinaryfunctioncreate) saves
[[Environment]]; CoreJS keeps the free binding addresses, receiver and
home object. Equal current values would not suffice after a later write. -/
inductive Immediate (e e' : Env) : Expr → Prop where
  | named {x} : e.vars.lookup x = e'.vars.lookup x → Immediate e e' (.var x)
  | inlineFunc {f : Func} : Agree f.free e e' → Immediate e e' (.func f)

theorem Immediate.eval {e e' : Env} {a : Expr} {k l : List Frame}
    (same : Immediate e e' a) (ret : Returns w k l) (n : Nat) :
    (Machine.run true n (.expr e a, k) : M w Ret) =
      Machine.run true n (.expr e' a, l) := by
  cases n with
  | zero => rfl
  | succ n =>
    let run (m : M w Val) (stack : List Frame) : M w Ret :=
      Next.over stack <$> guarded (do give (.val (← m))) >>= Machine.run true n
    have resume (m : M w Val) : run m k = run m l :=
      resumeRead m k l n (ret.value n) (ret.raised n)
    cases same with
    | @named x h =>
      change run (readVar e x) k = run (readVar e' x) l
      rw [readVar_agree h, resume]
    | @inlineFunc f h =>
      change run (makeFunc e f) k = run (makeFunc e' f) l
      rw [makeFunc_agree h, resume]

/-- Initializers share the same destination frame, including unwinding
on abrupt completion. The value can come from a read, closure or call. -/
theorem initializeDecl {e e' : Env} {x : Name} {a : Expr}
    (dest : e.vars.lookup x = e'.vars.lookup x) (kind : DeclKind) (n : Nat)
    (same : Returns w [.declStmt e kind x] [.declStmt e' kind x] → ∀ m,
      (Machine.run true m (.expr e a, [.declStmt e kind x]) : M w Ret) =
        Machine.run true m (.expr e' a, [.declStmt e' kind x])) :
    (Machine.execStmt true (n+2) e (.decl kind x a) : M w Flow) =
      Machine.execStmt true (n+2) e' (.decl kind x a) := by
  unfold Machine.execStmt
  apply M.bind_congr _ (fun _ => rfl)
  exact same ⟨finish dest kind, fun m v => by cases m <;> rfl⟩ (n+1)

theorem variableDeclaration {env env' : Env} {x source : Name}
    (destCell : env.vars.lookup x = env'.vars.lookup x)
    (sourceCell : env.vars.lookup source = env'.vars.lookup source)
    (kind : DeclKind) (n : Nat) :
    (Machine.execStmt true (n+8) env (.decl kind x (.var source)) : M w Flow) =
      Machine.execStmt true (n+8) env' (.decl kind x (.var source)) :=
  initializeDecl destCell kind (n+6) (Immediate.eval (.named sourceCell))

/-- After either receiver lookup, evaluate the literal key and perform the
live Get. The declaration writes a var cell or initializes a lexical cell. -/
private theorem property {env env' : Env} {x : Name}
    (same : env.vars.lookup x = env'.vars.lookup x)
    (kind : DeclKind) (key : JSString) (n : Nat) (receiver : Val) :
    (Machine.run true n (.ret (.val receiver),
      [.getBase env (.str key), .declStmt env kind x]) : M w Ret) =
    Machine.run true n (.ret (.val receiver),
      [.getBase env' (.str key), .declStmt env' kind x]) := by
  match n with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    let dest (e : Env) := [Frame.declStmt e kind x]
    apply resumeRead (getProp (Machine.call true n) receiver (.str key)) (dest env) (dest env') n
    · exact finish same kind n
    · intro v; cases n <;> rfl

/-- The receiver lookup runs first. The property operation uses the actual
receiver and the state left by lookup, including any changes to the world.
Only the destination cell has to agree across the two lexical scopes. -/
private theorem declarationTwo {env env' : Env} {x : Name} (same : env.vars.lookup x = env'.vars.lookup x)
    (kind : DeclKind) (binding : String) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+2) env
      (.decl kind x (.get (.prim (.globalRef binding) []) (.str key))) : M w Flow) =
    Machine.execStmt true (n+2) env'
      (.decl kind x (.get (.prim (.globalRef binding) []) (.str key))) := by
  match n with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    let dest (e : Env) := [Frame.declStmt e kind x]
    let base (e : Env) := Frame.getBase e (.str key) :: dest e
    apply resumeRead (prim (Machine.call true n) (.globalRef binding) []) (base env) (base env') n
    · exact property same kind key n
    · intro v; cases n with
      | zero => rfl
      | succ n => cases n <;> rfl

theorem declaration {env env' : Env} {x : Name} (same : env.vars.lookup x = env'.vars.lookup x)
    (kind : DeclKind) (binding : String) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+8) env
      (.decl kind x (.get (.prim (.globalRef binding) []) (.str key))) : M w Flow) =
    Machine.execStmt true (n+8) env'
      (.decl kind x (.get (.prim (.globalRef binding) []) (.str key))) :=
  declarationTwo same kind binding key (n+6)

/-- The alias read and the property operation both run on the live state.
The declaration continuation writes an existing var cell or initializes a
lexical cell, using the state returned by the property operation. -/
private theorem aliasDeclarationTwo {env env' : Env} {x alias : Name}
    (destCell : env.vars.lookup x = env'.vars.lookup x)
    (receiverCell : env.vars.lookup alias = env'.vars.lookup alias)
    (kind : DeclKind) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+2) env
      (.decl kind x (.get (.var alias) (.str key))) : M w Flow) =
    Machine.execStmt true (n+2) env'
      (.decl kind x (.get (.var alias) (.str key))) := by
  match n with
  | 0 => rfl
  | n + 1 =>
    unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    let dest (e : Env) := [Frame.declStmt e kind x]
    let base (e : Env) := Frame.getBase e (.str key) :: dest e
    have lookup (e : Env) :
        (Machine.run true (n+1) (.expr e (.var alias), base e) : M w Ret) =
          (Next.over (base e) <$> guarded (do give (.val (← readVar e alias))) >>= Machine.run true n) := by
      rfl
    change (Machine.run true (n+1) (.expr env (.var alias), base env) : M w Ret) =
      Machine.run true (n+1) (.expr env' (.var alias), base env')
    rw [lookup, lookup, readVar_agree receiverCell]
    apply resumeRead
    · exact property destCell kind key n
    · intro v; cases n with
      | zero => rfl
      | succ n => cases n <;> rfl

theorem aliasDeclaration {env env' : Env} {x alias : Name}
    (destCell : env.vars.lookup x = env'.vars.lookup x)
    (receiverCell : env.vars.lookup alias = env'.vars.lookup alias)
    (kind : DeclKind) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+8) env
      (.decl kind x (.get (.var alias) (.str key))) : M w Flow) =
    Machine.execStmt true (n+8) env'
      (.decl kind x (.get (.var alias) (.str key))) :=
  aliasDeclarationTwo destCell receiverCell kind key (n+6)

/-- SameUnit supplies the cell agreements for these literal-key reads. -/
def live : Stmt → Bool
  | .decl _ _ (.var _) => true
  | .decl _ _ (.func _) => true
  | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
  | .decl _ _ (.get (.var _) (.str _)) => true
  | _ => false

theorem live_two {env env' : Env} {stmt : Stmt}
    (agree : Agree stmt.free env env') (ok : live stmt = true) (n : Nat) :
    (Machine.execStmt true (n+2) env stmt : M w Flow) = Machine.execStmt true (n+2) env' stmt := by
  unfold live at ok
  split at ok
  · exact initializeDecl (agree.vars _ (by simp [Stmt.free])) _ n
      (Immediate.eval (.named (agree.vars _ (by simp [Stmt.free, Expr.free]))))
  · exact initializeDecl (agree.vars _ (by simp [Stmt.free])) _ n
      (Immediate.eval (.inlineFunc (agree.mono fun x hx => by simp [Stmt.free, Expr.free, hx])))
  · exact declarationTwo (agree.vars _ (by simp [Stmt.free])) _ _ _ n
  · exact aliasDeclarationTwo (agree.vars _ (by simp [Stmt.free]))
      (agree.vars _ (by simp [Stmt.free, Expr.free])) _ _ n
  · contradiction

theorem live_same {env env' : Env} {stmt : Stmt}
    (agree : Agree stmt.free env env') (ok : live stmt = true) (n : Nat) :
    (Machine.execStmt true (n+8) env stmt : M w Flow) = Machine.execStmt true (n+8) env' stmt :=
  live_two agree ok (n+6)

end EsmSplit.Approaches.Operations.OrderedGlobalRead

end
