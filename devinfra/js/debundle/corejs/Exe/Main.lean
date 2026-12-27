module

public import CoreJS.Modules.LinkedInput
public import CoreJS.Modules.LinkedInputCensus
public import CoreJS.Exe.Run
public import CoreJS.Runtime.ECMAScript.Startup.Basic
public import ESTree.Decode

public section

private def runAst (file : String) (runtime : Option CoreJS.World) : IO UInt32 := do
  for line in (← IO.FS.lines file) do
    IO.println
      (CoreJS.runLine 100000 line (runtime := runtime) fun j scripts => do
        -- Each AST line is the entry Program with optional `providers` and `entry` fields beside its own.
        let providers ←
          match j.getObjVal? "providers" with
          | .ok files => ESTree.Decode.files files
          | .error _ => pure {}
        let entry ←
          match j.getObjVal? "entry" with
          | .ok entry => entry.getStr?
          | .error _ => pure "main"
        let profile := if runtime.isSome then CoreJS.HostProfile.standaloneECMAScript else .openWorldReferences
        CoreJS.LinkedInput.program (← ESTree.Decode.program j) providers
          (Std.HashSet.ofList (scripts.map fun (key, _) => (key.code, key.part))) entry profile)
  pure 0

def main (args : List String) : IO UInt32 := do
  match args with
  | "--lowering-census" :: rest => CoreJS.LinkedInputCensus.runCensusArgs rest
  | ["--ast", file] => runAst file none
  | ["--ast-ecmascript", file] => runAst file (some (CoreJS.ECMAScriptStartup.world { errorRealm := some .standard }))
  | _ =>
    IO.eprintln "usage: corejs (--ast | --ast-ecmascript) dumps.jsonl | corejs --lowering-census [--decisions] ast.json"
    pure 2
