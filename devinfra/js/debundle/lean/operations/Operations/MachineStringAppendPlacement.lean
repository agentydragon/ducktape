module

public import Operations.MachinePrefix
public import Operations.MachineSegments
public import EsmSplit.CoreJS.ExchangeScript

public section

namespace EsmSplit.Approaches.Operations.MachineStringAppendPlacement

open CoreJS CoreJS.LinkedBehavior

/-- The machine supplies the actual cell write or closure allocation at each
row. Store these facts as proofs: clients can interpret the same rows without
repeating binding lookup or closure creation. -/
inductive Row (s : State World.probe) : LinkedUnit → State World.probe → Prop where
  | seed {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {a : JSString}
      (lex : kind ≠ .var) (r : SharedPrefix.ResolvedWrite env x (.str a)) {v : Val}
      (value : SharedPrefix.Source.Value s r.source v) :
      Row s (id, .decl kind x (.str a), env) {s.assign r.dest v with region := 0}
  | varSeed {id : Nat} {env : Env} {x : Name} {a : JSString} {t : State World.probe}
      (wrote : ∀ w d, inRegion id (writeVar env x (.str a) >>= fun _ => pure Flow.normal)
        (linkState w d s) = .ok .normal (linkState w d t)) :
      Row s (id, .decl .var x (.str a), env) t
  | closure {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {f : Func}
      {dest : Addr} {v : Val} {t : State World.probe} (lex : kind ≠ .var)
      (bound : env.vars.lookup x = some dest) (made : makeFunc env f f.display {s with region := id+1} = .ok v t) :
      Row s (id, .decl kind x (.func f), env) {t.assign dest v with region := 0}
  | append {u cell value} (write : MachineStringAppend.Resolved s u cell value) :
      Row s u {s.assign cell value with region := 0}

inductive Trace : State World.probe → List LinkedUnit → State World.probe → Prop where
  | nil : Trace s [] s
  | cons (head : Row s u t) (tail : Trace t us last) : Trace s (u :: us) last

private def row? (s : State World.probe) : (u : LinkedUnit) →
    Option {b : MachineDeclaration.Budget s u // Row s u b.next}
  | (id, .decl kind x (.func f), env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let ⟨b, facts⟩ ← MachineDeclaration.lexicalFunction? s id lex env x f
    return ⟨b, by obtain ⟨dest, v, t, bound, made, eq⟩ := facts; rw [eq]; exact .closure lex bound made⟩
  | (id, .decl .var x (.str a), env) => do
    let ⟨b, cost⟩ ← MachineDeclaration.varBudget? s id env x (.str a)
    return ⟨b, .varSeed (by
      intro w d
      have ran := b.run 5 w trivial d
      rw [cost] at ran
      change inRegion id (Machine.execStmt (3+2) env (.decl .var x (.str a))) _ = .ok .normal _ at ran
      rw [OrderedMachine.literalTwo (v := .str a) rfl env .var x 3, SharedPrefix.finish env .var x (.str a) 0] at ran
      exact ran)⟩
  | (id, .decl kind x (.str a), env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let r ← SharedPrefix.resolve? env x (.str a)
    let ⟨b, _, facts⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    return ⟨b, by obtain ⟨v, value, eq⟩ := facts; rw [eq]; exact .seed lex r value⟩
  | u => do
    let write ← MachineStringAppend.write? s u
    return ⟨⟨8, {s.assign write.cell write.value with region := 0}, fun fuel w _ d =>
      write.run (linkState w d s) rfl fuel⟩, .append write.resolved⟩

private def trace? (s : State World.probe) : (us : List LinkedUnit) →
    Option {b : MachinePrefix.PrefixBudget s us // Trace s us b.next}
  | [] => some ⟨MachinePrefix.PrefixBudget.empty s, .nil⟩
  | u :: us => do
    let ⟨head, row⟩ ← row? s u
    let ⟨tail, trace⟩ ← trace? head.next us
    return ⟨MachinePrefix.PrefixBudget.prepend head tail, .cons row trace⟩

/-- Only move a closure across independent string initialization or append
rows. Replay the proposed positions and check the target syntax and scopes. -/
private def displaced? (units : List LinkedUnit) (crossed : Bool) : List Nat → Option (List LinkedUnit)
  | [] => if crossed then some units else none
  | index :: rest => do
    let cut ← ExchangeScript.position? units index
    let a := cut.left
    let b := cut.right
    let .decl _ name (.func _) := b.stmt | none
    let dest ← b.env.vars.lookup name
    guard (a.id != b.id && dest.region == b.id+1)
    let cell ← match a.stmt with
      | .decl _ x (.str _) => do
        let c ← a.env.vars.lookup x
        guard (c.region == a.id+1)
        pure c
      | .expr (.assignOp (.var x) .add (.str (.text _))) => a.env.vars.lookup x
      | _ => none
    guard (cell.region != b.id+1 && cell.region != 0)
    displaced? (cut.pre ++ b :: a :: cut.tail) (crossed || (a.stmt matches .expr _)) rest

@[expose] def rowDepth (u : LinkedUnit) : Nat :=
  if u.stmt matches .expr _ then 3 else 2

@[expose] def depth : List LinkedUnit → Nat
  | [] => 0
  | u :: us => max (rowDepth u) (depth us)

structure Comparison (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ next, Trace s us next ∧ Trace s vs next
  sameDepth : depth us = depth vs
  machine : ∀ w d n, Machine.runUnits n us (linkState w d s) = Machine.runUnits n vs (linkState w d s)

def check? (s : State World.probe) (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (PLift (Comparison s us vs)) := do
  guard (us.any fun u => u.stmt matches .expr (.assignOp _ .add _))
  let out ← displaced? us false (← plan.get)
  let .ok _ := MachineExchange.checkOrdered out vs | none
  let ⟨left, before⟩ ← trace? s us
  let ⟨right, after⟩ ← trace? s vs
  let ⟨same, runs⟩ ← MachinePrefix.compareBudgets? left right
  let .isTrue cost := (inferInstance : Decidable (depth us = depth vs)) | none
  return ⟨⟨⟨left.next, before, same.symm ▸ after⟩, cost, runs⟩⟩

end EsmSplit.Approaches.Operations.MachineStringAppendPlacement
end
