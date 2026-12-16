module

public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.ScopeKernel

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

/-- A value-consuming frame whose effect is independent of the saved
environment. The effect may run user code; unwinding bypasses it. -/
theorem Returns.effect {k l : List Frame} (ret : Returns w k l) (frame : Frame) (action : Nat → Val → M w Val)
    (value : ∀ stack n v,
      (Machine.run true (n+1) (.ret (.val v), frame :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do give (.val (← action n v))) >>= Machine.run true n))
    (raised : ∀ stack n v,
      (Machine.run true (n+1) (.raise v, frame :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack)) :
    Returns w (frame :: k) (frame :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      rw [value, value]
      exact resumeRead (action n v) k l n (ret.value n) (ret.raised n)
  · intro n v
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, ret.raised]

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) uses the evaluated
base as the receiver, even for an inherited accessor. -/
theorem Returns.getKey {k l : List Frame} (ret : Returns w k l) (receiver : Val) :
    Returns w (.getKey receiver :: k) (.getKey receiver :: l) :=
  ret.effect _ (fun m v => getProp (Machine.call true m) receiver v)
    (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- A primitive with no operands cannot pause at its argument frame.
Use the actual operation, including any state change or abrupt reply.
For global [GetValue](https://tc39.es/ecma262/#sec-getvalue) and
[typeof](https://tc39.es/ecma262/#sec-typeof-operator), CoreJS has already
distinguished global observations from lexical name lookups. -/
theorem Returns.nullary {e e' : Env} {k l : List Frame} (ret : Returns w k l) (p : Prim) (n : Nat) :
    (Machine.run true n (.expr e (.prim p []), k) : M w Ret) =
      Machine.run true n (.expr e' (.prim p []), l) := by
  match n with
  | 0 | 1 | 2 => rfl
  | n+3 => exact resumeRead (prim (Machine.call true n) p []) k l n (ret.value n) (ret.raised n)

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

/-- GetValue (#sec-getvalue) for literal keys. Pass the actual base as
receiver (GetThisValue, #sec-getthisvalue) in the state left by lookup.
An abrupt lookup skips the key and property access. -/
private theorem Returns.getBase {e e' : Env} {k l : List Frame}
    (ret : Returns w k l) (key : JSString) :
    Returns w (.getBase e (.str key) :: k) (.getBase e' (.str key) :: l) := by
  constructor
  · intro n receiver
    match n with
    | 0 | 1 => rfl
    | n+2 => exact (ret.getKey receiver).value n (.str key)
  · intro n v
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n v

private theorem propertyDeclaration {e e' : Env} {x : Name} {base : Expr}
    (dest : e.vars.lookup x = e'.vars.lookup x)
    (same : ∀ {k l : List Frame}, Returns w k l → ∀ m,
      (Machine.run true m (.expr e base, k) : M w Ret) = Machine.run true m (.expr e' base, l))
    (kind : DeclKind) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+2) e (.decl kind x (.get base (.str key))) : M w Flow) =
      Machine.execStmt true (n+2) e' (.decl kind x (.get base (.str key))) := by
  apply initializeDecl dest kind n
  intro ret fuel
  cases fuel with
  | zero => rfl
  | succ m => exact same (ret.getBase key) m

theorem declaration {env env' : Env} {x : Name} (same : env.vars.lookup x = env'.vars.lookup x)
    (kind : DeclKind) (binding : String) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+8) env
      (.decl kind x (.get (.prim (.globalRef binding) []) (.str key))) : M w Flow) =
    Machine.execStmt true (n+8) env'
      (.decl kind x (.get (.prim (.globalRef binding) []) (.str key))) :=
  propertyDeclaration same (fun ret => ret.nullary (.globalRef binding)) kind key (n+6)

theorem aliasDeclaration {env env' : Env} {x alias : Name}
    (destCell : env.vars.lookup x = env'.vars.lookup x)
    (receiverCell : env.vars.lookup alias = env'.vars.lookup alias)
    (kind : DeclKind) (key : JSString) (n : Nat) :
    (Machine.execStmt true (n+8) env
      (.decl kind x (.get (.var alias) (.str key))) : M w Flow) =
    Machine.execStmt true (n+8) env'
      (.decl kind x (.get (.var alias) (.str key))) :=
  propertyDeclaration destCell (fun ret => Immediate.eval (.named receiverCell) ret) kind key (n+6)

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
  · exact propertyDeclaration (agree.vars _ (by simp [Stmt.free])) (fun ret => ret.nullary _) _ _ n
  · exact propertyDeclaration (agree.vars _ (by simp [Stmt.free]))
      (fun ret => Immediate.eval (.named (agree.vars _ (by simp [Stmt.free, Expr.free]))) ret) _ _ n
  · contradiction

theorem live_same {env env' : Env} {stmt : Stmt}
    (agree : Agree stmt.free env env') (ok : live stmt = true) (n : Nat) :
    (Machine.execStmt true (n+8) env stmt : M w Flow) = Machine.execStmt true (n+8) env' stmt :=
  live_two agree ok (n+6)

end EsmSplit.Approaches.Operations.OrderedGlobalRead

end
