module

public import Operations.InstalledExact
public import Operations.GraphTrace

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Readback consumes an independently established graph and decode. Neither
the prior graph nor a prepared batch can stand in for the resulting layout. -/
theorem InstalledExact.readback {s : GraphState} {actual : Except String Program}
    (c : InstalledExact s.promises s.before.modules s.installed s.layout.installed)
    (decoded : actual = .ok s.checked.program)
    (installed : reinstall actual s.templates = .ok s.layout.installed)
    {w n} (source : StartupCompletes s.promises s.installed s.startupDisplay w n) :
    s.Readback false actual :=
  s.readback decoded installed (fun _ => ⟨w, n, c.startup source⟩)

end EsmSplit.Approaches.Operations
end
