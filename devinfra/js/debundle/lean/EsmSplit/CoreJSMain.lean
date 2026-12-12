module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.LinkedInputCensus
public import EsmSplit.CoreJS.Run
public import EsmSplit.ESTree.Decode

public section

/-- Replay uses the recorded Node host; the census defaults to the empty production profile. -/
def main (args : List String) : IO UInt32 := do
  match args with
  | "--lowering-census" :: rest =>
    CoreJS.LinkedInputCensus.runCensusArgs rest
  | ["--ast", file] =>
    for line in (← IO.FS.lines file) do
      IO.println
          (CoreJS.runLine 100000 line fun j scripts => do
            -- A replay line is the entry Program with optional `providers` and `entry` fields beside its own.
            let providers ←
              match j.getObjVal? "providers" with
              | .ok files => ESTree.Decode.files files
              | .error _ => pure {}
            let entry ←
              match j.getObjVal? "entry" with
              | .ok entry => entry.getStr?
              | .error _ => pure "main"
            -- `"profile": "open-world-references"` lowers globals as the operations CLI does: world reads.
            let profile ←
              match j.getObjVal? "profile" with
              | .ok (.str "open-world-references") => pure CoreJS.HostProfile.openWorldReferences
              | .ok other => throw s!"unsupported replay profile {other.compress}"
              | .error _ => pure CoreJS.HostProfile.nodeRecording
            CoreJS.LinkedInput.program (← ESTree.Decode.program j) providers
              (Std.HashSet.ofList (scripts.map Prod.fst)) entry profile)
    pure 0
  | _ =>
    CoreJS.main args
