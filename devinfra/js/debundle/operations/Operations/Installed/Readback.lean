module

public import Operations.Installed.Exact
public import Operations.Graph.Trace

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- The export gates of this installed pair and an all-budget machine check
give a receipt for precisely the inspected candidate. -/
theorem BatchAttempt.installedExact {s : GraphState} (a : BatchAttempt s) {ps : List HostPromise}
    (before : ∀ w, HostPromise.Worlds ps w → ∀ d n,
      beforeJobs w d n s.installed = beforeJobs w d n a.candidate) :
    InstalledExact ps s.before.modules s.installed a.candidate :=
  ⟨⟨a.entryExports, before⟩, a.publicExports⟩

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
