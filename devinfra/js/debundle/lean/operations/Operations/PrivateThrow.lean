module

public import Operations.MachineSchedule
public import Operations.MachineSegments

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior

/-- These linked rows differ in the value of a lexical binding at a primitive
throw. Nothing has escaped to the host when the two-row schedule starts. -/
inductive Rows (s : State World.probe) : List LinkedUnit → List LinkedUnit → Prop where
  | swap {i j : Nat} {msg : JSString} {name : Name} {v : Bool} {reader writer : Env}
      {c : Addr} {vs : List LinkedUnit}
      (bound : writer.vars.lookup name = some c) (fresh : s.cellAt c = some ⟨none,false⟩)
      (privateRoots : s.world.handed = #[])
      (target : MachineExchange.Ordered [(j,.decl .const name (.bool v),writer),(i,.throw (.str msg),reader)] vs) :
      Rows s [(i,.throw (.str msg),reader),(j,.decl .const name (.bool v),writer)] vs

structure Checked (pair : CheckedProbePair p q) : Prop where
  initial : pair.before.ready = pair.after.ready
  exports : SameExports p q
  rows : Rows pair.before.ready (unitsOf pair.before.linked) (unitsOf pair.after.linked)

private def rows? (s : State World.probe) : (us vs : List LinkedUnit) → Option (PLift (Rows s us vs))
  | [(i,.throw (.str msg),reader),(j,.decl .const name (.bool v),writer)], vs => do
    let ⟨c,bound⟩ ← (writer.vars.lookup name).attach
    if fresh : s.cellAt c = some ⟨none,false⟩ then
      if roots : s.world.handed = #[] then
        let ⟨target⟩ ← (MachineExchange.checkOrdered
          [(j,.decl .const name (.bool v),writer),(i,.throw (.str msg),reader)] vs).toOption
        return ⟨.swap bound fresh roots target⟩
      else none
    else none
  | _, _ => none

/-- Recognize only the checked single transposition on the full installed rows. -/
def check? (work : MachineFamily.Prepared p q) (steps : Option (List Nat)) :
    Option (PLift (Checked work.pair)) := do
  guard (steps == some [0])
  let ⟨initial⟩ ← work.initial
  let ⟨rows⟩ ← rows? work.pair.before.ready work.rows.before.full work.rows.after.full
  if exports : exportsMatchFrom work.pair.before work.pair.after then
    return ⟨initial, work.pair.sameExports exports,
      work.rows.before.all_eq.symm ▸ work.rows.after.all_eq.symm ▸ rows⟩
  else none

end EsmSplit.Approaches.Operations.PrivateThrow
end
