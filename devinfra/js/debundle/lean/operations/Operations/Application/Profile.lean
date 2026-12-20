module

public section

namespace EsmSplit.Approaches.Operations

/-- Time the entire action, including pure preparation inside the thunk.
A stage may contain other stages. Keep stdout reserved for the verdict. -/
def timedStage {α : Type} (stage : String) (action : Unit → IO α) : IO α := do
  unless (← IO.getEnv "DEBUNDLE_PROFILE") == some "1" do return ← action ()
  let start ← IO.monoNanosNow
  try
    action ()
  finally
    let elapsed := (← IO.monoNanosNow) - start
    IO.eprintln s!"debundle-profile {stage} {elapsed} ns"

end EsmSplit.Approaches.Operations

end
