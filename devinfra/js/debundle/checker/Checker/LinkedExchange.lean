module

public import Checker.Machine.Footprint.Known
public import Checker.Machine.LiveBindings
import Checker.Machine.Footprint.Idle

public section

namespace Debundle.Checker.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange MachineLiveBindings

/-- A checkpoint retains established facts, and summarizes the prefix only if
a comparison needs it. Both orders extend the same reached state. -/
structure Checkpoint (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) where
  cut : LinkedCut ready pre
  known : Thunk (Footprint.Known ps ready pre)

def checkpoint (ps : List HostPromise) {ready pre} (cut : LinkedCut ready pre) : Checkpoint ps ready pre :=
  ⟨cut, Thunk.mk fun _ => (Footprint.Known.start ps ready).extend pre⟩

def Checkpoint.extend {ps ready pre} (base : Checkpoint ps ready pre) (us : List LinkedUnit)
    (path : FinalFacts base.cut.facts us) : Checkpoint ps ready (pre ++ us) :=
  ⟨base.cut.extend us path, Thunk.mk fun _ => base.known.get.extend us⟩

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

private def idle? {ps ready pre} (base : Checkpoint ps ready pre) (row peer : LinkedUnit) :
    Option (Step ps ready pre row peer) := do
  let ⟨used, ⟨swap⟩⟩ ← base.known.get.idle? row peer
  return ⟨used, ⟨by
    rintro w n _ ⟨hw, d, rfl⟩ mid ran
    exact swap w hw d (n+2) mid ran⟩⟩

/-- Equal summaries cover rows whose only use of the host is a promised read. Where the prefix
lost a binding's value but not its initialization, the summaries carry a
symbol for it. An idle row can also cross a statement that may call the host. -/
def stepAt? {ps ready pre} (base : Checkpoint ps ready pre) (a b : LinkedUnit) : Option (Step ps ready pre a b) :=
  footprints? base a b <|> idle? base a b <|> (idle? base b a).map fun ⟨used, ⟨swap⟩⟩ =>
    ⟨used, ⟨fun w n s start mid ran => (swap w n s start mid ran).symm⟩⟩

/-- The rule without promises, which holds in every world. -/
def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨_, ⟨pair⟩⟩ ← stepAt? (checkpoint [] (linkedCut ready pre)) a b
  return ⟨fun w n s start => pair w n s ⟨fun _ => noPromises w trivial, start⟩⟩

end Debundle.Checker.LinkedExchange
end
