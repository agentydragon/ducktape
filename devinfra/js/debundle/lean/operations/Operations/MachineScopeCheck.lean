module

public import Operations.MachineArguments
public import Operations.MachineScope
public import Operations.MachineScopeAssign
public import Operations.MachineScopeCall
public import Operations.MachineScopeLogic
public import Operations.MachineScopeMethod
public import Operations.OrderedObject
public import EsmSplit.CoreJS.PrimitiveLiteral

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Immediate resumeRead initializeDecl)

variable {w : World} {e e' : Env}

theorem Scoped.literal {a : Expr} {v : Val} (hit : a.literalValue? = some v) : Scoped a := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    cases a <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;>
      subst v <;> exact ret.value n _

mutual
/-- Build evidence bottom up; no value, descriptor, or world is inspected. -/
def check : (a : Expr) → Option (PLift (Scoped a))
  | .var x => some ⟨by
    intro w e e' agree k l ret
    exact Immediate.eval (.named (agree.vars x (by simp [Expr.free]))) ret⟩
  | .func f => some ⟨by
    intro w e e' agree k l ret
    exact Immediate.eval (.inlineFunc agree) ret⟩
  | .prim (.globalRef name) [] => some ⟨by
    intro w e e' agree k l ret n
    match n with
    | 0 | 1 | 2 => rfl
    | n+3 =>
      exact resumeRead (prim (Machine.call true n) (.globalRef name) [])
        k l n (ret.value n) (ret.raised n)⟩
  | .get base key => do
    let ⟨left⟩ ← check base
    let ⟨right⟩ ← check key
    return ⟨left.get right⟩
  | .binary op a b => do
    let ⟨left⟩ ← check a
    let ⟨right⟩ ← check b
    return ⟨Scoped.binary op left right⟩
  | .unary op a => do
    let ⟨operand⟩ ← check a
    return ⟨Scoped.unary op operand⟩
  | .logical op a b => do
    let ⟨left⟩ ← check a
    let ⟨right⟩ ← check b
    return ⟨Scoped.logical op left right⟩
  | .cond a b c => do
    let ⟨test⟩ ← check a
    let ⟨yes⟩ ← check b
    let ⟨no⟩ ← check c
    return ⟨Scoped.cond test yes no⟩
  | .call f es => do
    let ⟨callee⟩ ← check f
    let ⟨args⟩ ← Args.check es
    return ⟨callee.call args⟩
  | .callMethod base key es => do
    let ⟨receiver⟩ ← check base
    let ⟨property⟩ ← check key
    let ⟨args⟩ ← Args.check es
    return ⟨receiver.callMethod property args⟩
  | .assign (.member base key) rhs => do
    let ⟨receiver⟩ ← check base
    let ⟨property⟩ ← check key
    let ⟨value⟩ ← check rhs
    return ⟨receiver.assignMember property value⟩
  | .arr es => do
    let ⟨args⟩ ← Args.check es
    return ⟨Scoped.array args⟩
  | .prim (.sparseArray holes) es => do
    let ⟨args⟩ ← Args.check es
    return ⟨Scoped.sparseArray holes args⟩
  | .obj ps => do
    let ⟨fields⟩ ← checkProps ps
    return ⟨Scoped.obj fields⟩
  | a => do
    match hit : a.literalValue? with
    | some _ => return ⟨Scoped.literal hit⟩
    | none => none

/-- Data property definitions evaluate keys and values in the enclosing scope.
Prototype setters, spreads and methods require different frame proofs. -/
def checkProps : (ps : List PropDef) → Option (PLift (Fields ps))
  | [] => some ⟨.nil⟩
  | .init key value :: ps => do
    let ⟨k⟩ ← check key
    let ⟨v⟩ ← check value
    let ⟨rest⟩ ← checkProps ps
    return ⟨.cons k v rest⟩
  | _ => none

def Args.check : (es : List Expr) → Option (PLift (Args es))
  | [] => some ⟨.nil⟩
  | a :: tail => do
    if plain : a.argument.1 = false then
      let ⟨head⟩ ← check a
      let ⟨rest⟩ ← Args.check tail
      return ⟨.cons plain head rest⟩
    else none
end

-- An effectful lookup is scope-safe if the receiver and key agree.
-- Neither a spread iterator nor a saved await frame follows from this.
example (table key x : Name) :
    (Args.check [.var x, .get (.var table) (.var key), .num 4, .var x]).isSome = true := rfl

example (xs : Name) : (Args.check [.num 2, .spreadArg (.var xs)]).isSome = false := rfl

example (p : Name) : (Args.check [.num 2, .prim .awaitValue [.var p]]).isSome = false := rfl

/-- An await statement can pause before entering its expression. -/
def enters : Expr → Bool
  | .prim (.await _) _ => false
  | _ => true

private theorem enterExpr (a : Expr) (h : enters a = true) (env : Env) (n : Nat) :
    (Machine.run true (n+1) (.stmt env (.expr a), []) : M w Ret) =
      Machine.run true n (.expr env a, [.exprStmt]) := by
  cases a <;> try rfl
  case prim p es => cases p <;> first | rfl | contradiction

def supported : Stmt → Bool
  | .expr a => enters a && (check a).isSome
  | .decl _ _ a => (check a).isSome
  | _ => false

/-- For the statement obligation of an ordered pair of linked units. -/
theorem statement {stmt : Stmt} (agree : Agree stmt.free e e') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt true (n+2) e stmt : M w Flow) = Machine.execStmt true (n+2) e' stmt := by
  unfold supported at ok
  split at ok
  · rename_i a
    obtain ⟨start, hit⟩ := Bool.and_eq_true_iff.mp ok
    obtain ⟨⟨proof⟩, _⟩ := Option.isSome_iff_exists.mp hit
    unfold Machine.execStmt
    rw [enterExpr a start, enterExpr a start]
    exact M.bind_congr (proof agree ⟨fun _ _ => rfl, fun _ _ => rfl⟩ (n+1)) (fun _ => rfl)
  · rename_i kind x a
    obtain ⟨⟨proof⟩, _⟩ := Option.isSome_iff_exists.mp ok
    apply initializeDecl (agree.vars x (by simp [Stmt.free])) kind n
    exact fun ret => proof (agree.mono fun y hy => by simp [Stmt.free, hy]) ret
  · contradiction

end EsmSplit.Approaches.Operations.MachineScope

end
