module

public import Checker.Machine.Footprint.Known
public import Checker.Machine.Prefix
public import Checker.Machine.LiveBindings
public import Checker.Machine.PrivateReset

public section

namespace Debundle.Checker.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange MachineLiveBindings

/-- A checkpoint retains established facts, and derives execution budgets
only if a pair needs them. Both orders extend the same reached state. -/
structure Checkpoint (ready : State World.probe) (pre : List LinkedUnit) where
  cut : LinkedCut ready pre
  ordinary : Thunk (Option (MachinePrefix.PrefixBudget ready pre))
  known : Thunk (Footprint.Known ready pre)

def checkpoint {ready pre} (cut : LinkedCut ready pre) : Checkpoint ready pre :=
  ⟨cut, Thunk.mk fun _ => MachinePrefix.prefixBudget? ready pre false,
    Thunk.mk fun _ => (Footprint.Known.start ready).extend pre⟩

def Checkpoint.extend {ready pre} (base : Checkpoint ready pre) (us : List LinkedUnit)
    (path : FinalFacts base.cut.facts us) : Checkpoint ready (pre ++ us) :=
  ⟨base.cut.extend us path, Thunk.mk fun _ => do
    let start ← base.ordinary.get
    return start.extend (← MachinePrefix.prefixBudget? start.next us false),
    Thunk.mk fun _ => base.known.get.extend us⟩

private def reset? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨pair⟩ ← MachinePrivateReset.pair? ready pre a b
  return ⟨by
    intro w n s start mid ran
    obtain ⟨d,rfl⟩ := start
    exact pair w d n mid ran⟩

/-- Two statements whose orders have equal composed summaries. The prefix may
have called the host; neither of the two may. -/
private def footprints? {ready pre} (base : Checkpoint ready pre) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨swap⟩ ← base.known.get.compare? [a, b] [b, a] List.reverse fun rows same => by
    rw [List.map_reverse, same]; rfl
  return ⟨by
    rintro w n _ ⟨d, rfl⟩ mid ran
    exact swap w mid ⟨d, _, ran⟩ (n+2)⟩

/-- Equal summaries cover rows that cannot reach the host. Where the prefix
lost a binding's value but not its initialization, the summaries carry a
symbol for it. `reset?` covers a call that may reach the host. -/
def stepAt? {ready pre} (base : Checkpoint ready pre) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) :=
  footprints? base a b <|> reset? ready pre a b

def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  stepAt? (checkpoint (linkedCut ready pre)) a b

end Debundle.Checker.LinkedExchange
end
