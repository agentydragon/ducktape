module

public section

namespace Debundle.Cli


/-- Time the entire action, including pure preparation inside the thunk.
A stage may contain other stages. Keep stdout reserved for the verdict. -/
def timedStage {α : Type} (stage : String) (action : Unit → IO α) : IO α := do
  IO.eprintln ("{\"event\":\"progress\",\"stage\":\"" ++ stage ++ "\",\"status\":\"started\"}")
  (← IO.getStderr).flush
  unless (← IO.getEnv "DEBUNDLE_PROFILE") == some "1" do return ← action ()
  let start ← IO.monoNanosNow
  try
    action ()
  finally
    let elapsed := (← IO.monoNanosNow) - start
    IO.eprintln s!"debundle-profile {stage} {elapsed} ns"

end Debundle.Cli

end
