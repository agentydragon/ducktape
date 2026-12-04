import EsmSplit.CoreJS.Fragment
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.LinkedInputCensus
import EsmSplit.CoreJS.Run
import EsmSplit.ESTree.Decode

/-- Replay uses the recorded Node host; the census defaults to the empty production profile. -/
def main (args : List String) : IO UInt32 := do
  match args with
  | "--lowering-census" :: rest =>
    CoreJS.LinkedInputCensus.runCensusArgs CoreJS.LinkedInputCensus.concreteCensus false rest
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
            CoreJS.LinkedInput.program (← ESTree.Decode.program j) providers
              (Std.HashSet.ofList (scripts.map Prod.fst)) entry)
    pure 0
  | _ =>
    CoreJS.main args
