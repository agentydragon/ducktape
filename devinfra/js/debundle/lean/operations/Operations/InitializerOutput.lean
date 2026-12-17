module

public import Operations.InitializerOutcome

@[expose] public section

namespace EsmSplit.Approaches.Operations.InitializerOutput

open CoreJS InitializerStartup

/-- Read the emitted files and diagnose both installed programs in the given
world. A stopped outcome supplies raw observations only. The all-world
recursive check is available via Operations.InitializerEquivalence. -/
def diagnose (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String ((out : Readback prior) × Outcome prior.installed out.next.installed w d (out.helperId.toNat+1)) := do
  let out ← readback prior caller provider site helper callerRead providerRead
  checkPublicCells out
  return ⟨out, ← observe out w d⟩

/-- Return evidence for publication only when both exact runs completed.
Use `diagnose` to inspect the snapshots of a stopped pair. -/
def check (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String ((out : Readback prior) × Completed prior.installed out.next.installed w d (out.helperId.toNat+1)) := do
  let ⟨out, outcome⟩ ← diagnose prior caller provider site helper callerRead providerRead w d
  match outcome with
  | .completed done => return ⟨out, done⟩
  | .stopped stop => throw (match stop.phase with
    | .suffix => "initializer stopped in the suffix"
    | .drain => "initializer stopped in the drain")

end EsmSplit.Approaches.Operations.InitializerOutput

end
