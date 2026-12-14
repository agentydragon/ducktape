module

public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.LinkedInputCensus
public import EsmSplit.CoreJS.Run
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
public import EsmSplit.ESTree.Decode

public section

private def runAst (evaluator : CoreJS.Evaluator) (file : String) (runtime : Option CoreJS.World) :
    IO UInt32 := do
  for line in (← IO.FS.lines file) do
    IO.println
      (CoreJS.runLine 100000 line (runtime := runtime) (evaluator := evaluator) fun j scripts => do
        -- Each AST line is the entry Program with optional `providers` and `entry` fields beside its own.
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
          | .error _ =>
            pure (if runtime.isSome then CoreJS.HostProfile.standaloneECMAScript else CoreJS.HostProfile.nodeRecording)
        CoreJS.LinkedInput.program (← ESTree.Decode.program j) providers
          (Std.HashSet.ofList (scripts.map Prod.fst)) entry profile)
  pure 0

private def run (evaluator : CoreJS.Evaluator) : List String → IO UInt32
  | ["--ast", file] => runAst evaluator file none
  | ["--ast-ecmascript", file] => runAst evaluator file (some CoreJS.ECMAScriptStartup.world)
  | args => CoreJS.main args

/-- Run through the FIFO drain by default. The two synchronous evaluators
remain available for differential checks of the adequacy theorem. -/
def main (args : List String) : IO UInt32 := do
  match args with
  | "--lowering-census" :: rest => CoreJS.LinkedInputCensus.runCensusArgs rest
  | "--machine" :: rest => run .machine rest
  | "--suspend" :: rest => run .suspending rest
  | "--big-step" :: rest => run .bigStep rest
  | _ => run .suspending args
