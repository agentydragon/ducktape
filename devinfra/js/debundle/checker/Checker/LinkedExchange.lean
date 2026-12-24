module

public import Checker.Machine.Footprint.Known
public import Checker.Machine.Prefix
public import Checker.Machine.LiveBindings
import Checker.Machine.PrivateReset

public section

namespace Debundle.Checker.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange MachineLiveBindings

/-- A checkpoint retains established facts, and derives execution budgets
only if a pair needs them. Both orders extend the same reached state. -/
structure Checkpoint (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) where
  cut : LinkedCut ready pre
  ordinary : Thunk (Option (MachinePrefix.PrefixBudget ready pre))
  known : Thunk (Footprint.Known ps ready pre)

def checkpoint (ps : List HostPromise) {ready pre} (cut : LinkedCut ready pre) : Checkpoint ps ready pre :=
  ⟨cut, Thunk.mk fun _ => MachinePrefix.prefixBudget? ready pre false,
    Thunk.mk fun _ => (Footprint.Known.start ps ready).extend pre⟩

def Checkpoint.extend {ps ready pre} (base : Checkpoint ps ready pre) (us : List LinkedUnit)
    (path : FinalFacts base.cut.facts us) : Checkpoint ps ready (pre ++ us) :=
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

/-- The pair commutes in every world that the used promises allow. -/
abbrev Step (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  (used : Bool) × PLift (PairAt (fun w s => Domain ps used w ∧ ∃ d, s = linkState w d ready) pre a b)

/-- Two statements whose orders have equal composed summaries. The prefix may
have called the host. The two statements may only make promised reads. -/
private def footprints? {ps ready pre} (base : Checkpoint ps ready pre) (a b : LinkedUnit) :
    Option (Step ps ready pre a b) := do
  let ⟨used, ⟨swap⟩⟩ ← base.known.get.compare? [a, b] [b, a] List.reverse fun rows same => by
    rw [List.map_reverse, same]; rfl
  return ⟨used, ⟨by
    rintro w n _ ⟨hw, d, rfl⟩ mid ran
    exact swap w hw mid ⟨d, _, ran⟩ (n+2)⟩⟩

/-- Equal summaries cover rows whose only use of the host is a promised read. Where the prefix
lost a binding's value but not its initialization, the summaries carry a
symbol for it. `reset?` covers a call that may reach the host. -/
def stepAt? {ps ready pre} (base : Checkpoint ps ready pre) (a b : LinkedUnit) : Option (Step ps ready pre a b) :=
  footprints? base a b <|> (reset? ready pre a b).map fun ⟨pair⟩ =>
    ⟨false, ⟨fun w n s start => pair w n s start.2⟩⟩

/-- The rule without promises, which holds in every world. -/
def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨_, ⟨pair⟩⟩ ← stepAt? (checkpoint [] (linkedCut ready pre)) a b
  return ⟨fun w n s start => pair w n s ⟨fun _ => noPromises w trivial, start⟩⟩

end Debundle.Checker.LinkedExchange
end
