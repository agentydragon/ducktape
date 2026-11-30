import EsmSplit.CoreJS.Fragment
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.LinkedInputCensus
import EsmSplit.CoreJS.Run

/-- Replay uses the recorded Node host; the census defaults to the empty production profile. -/
def main (args : List String) : IO UInt32 := do
  match args with
  | "--lowering-census" :: rest =>
    CoreJS.LinkedInputCensus.runCensusArgs CoreJS.LinkedInputCensus.concreteCensus false rest
  | ["--ast", file] =>
    for line in (← IO.FS.lines file) do
      IO.println
          (CoreJS.runLine 100000 line fun j scripts =>
            CoreJS.LinkedInput.program j
              ((j.getObjVal? "providers").toOption.getD (Lean.Json.mkObj []))
              (Std.HashSet.ofList (scripts.map Prod.fst))
              ((j.getObjValAs? String "entry").toOption.getD "main"))
    pure 0
  | _ =>
    CoreJS.main args
