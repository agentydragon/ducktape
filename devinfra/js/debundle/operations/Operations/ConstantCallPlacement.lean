module

public import Operations.Machine.Compose

public section

namespace EsmSplit.Approaches.Operations.ConstantCallPlacement

open CoreJS CoreJS.LinkedBehavior

structure Runs (ready : State World.probe) (us vs : List LinkedUnit) : Prop where
  machine : ∀ w d n, Machine.runUnits (n+2) us (linkState w d ready) =
    Machine.runUnits (n+2) vs (linkState w d ready)

/-- The reached-call lemmas use the common comparison at fuel n+2. -/
def exchanged? (s : State World.probe) (us vs : List LinkedUnit) : Option (PLift (Runs s us vs)) := do
  let ⟨runs⟩ ← Compose.compare? s us vs
  return ⟨⟨fun w d n => runs w trivial d (n+2)⟩⟩

end EsmSplit.Approaches.Operations.ConstantCallPlacement

end
