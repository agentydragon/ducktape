module

public import Operations.MachineDirectCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineReplyPrefix

open CoreJS CoreJS.LinkedBehavior

variable {p q : Program} {w : World} {d : Display} {n : Nat}

/-- Each link has its own remaining units. The candidate also admits the
source cut, with the same resumption for every possible reply. -/
structure Step (p q : Program) (w : World) (d : Display) (n : Nat) where
  source : MachineSites.Cursor p w d n .lexical
  candidate : MachineSites.Cursor q w d n .lexical
  shared : MachineDirectCall.Reached q d source.cut

theorem Step.runs (s : Step p q w d n) {r : Res w Val} (ran : s.source.cut.production = r) :
    let finish := MachineSites.checkpoint (n + 15) (s.source.cut.resume r)
    Machine.runProgram w d (n + 15) p = finish ∧ Machine.runProgram w d (n + 15) q = finish := by
  dsimp only
  rw [MachineCheckpoint.finish, MachineCheckpoint.finish, s.source.reached.before, s.shared.before, ran]
  exact ⟨rfl, rfl⟩

variable [DecidableEq w.σ]

private def compare (a : MachineSites.Cursor p w d n .lexical)
    (b : MachineSites.Cursor q w d n .lexical) : Except String (Step p q w d n) := do
  let ⟨shared⟩ ← MachineDirectCall.compareCuts a.cut b.cut b.reached
  return ⟨a, b, shared⟩

def first (l : CheckedLink p w d) (r : CheckedLink q w d) (n count : Nat) :
    Except String (Step p q w d n) := do
  compare (← MachineSites.first l n count .lexical) (← MachineSites.first r n count .lexical)

/-- Both actual calls must return before searching their suffixes.
Intervening initializers run from the respective post-assignment states. -/
def Step.next (s : Step p q w d n) (count : Nat) : Except String (Step p q w d n) := do
  compare (← s.source.next count .lexical) (← s.candidate.next count .lexical)

end EsmSplit.Approaches.Operations.MachineReplyPrefix

end
