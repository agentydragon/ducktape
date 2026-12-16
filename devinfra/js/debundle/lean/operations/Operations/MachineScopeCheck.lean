module

public import Operations.MachineArguments
public import Operations.MachineScope
public import Operations.OrderedObject
public import EsmSplit.CoreJS.LiteralValue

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

def supported : Stmt → Bool
  | .decl _ _ a => (check a).isSome
  | _ => false

/-- For the statement obligation of an ordered pair of linked units. -/
theorem statement {stmt : Stmt} (agree : Agree stmt.free e e') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt true (n+2) e stmt : M w Flow) = Machine.execStmt true (n+2) e' stmt := by
  unfold supported at ok
  split at ok
  · rename_i kind x a
    obtain ⟨⟨proof⟩, _⟩ := Option.isSome_iff_exists.mp ok
    apply initializeDecl (agree.vars x (by simp [Stmt.free])) kind n
    exact fun ret => proof (agree.mono fun y hy => by simp [Stmt.free, hy]) ret
  · contradiction

end EsmSplit.Approaches.Operations.MachineScope

end
