module

import EsmSplit.ESTree.Decode
import NativeJs.Input

public section

open Lean

private def run (sourcePath referencePath : String) : IO Unit := do
  let actual ← NativeJs.readModule sourcePath
  let referenceJson ← IO.ofExcept (Json.parse (← IO.FS.readFile referencePath))
  let reference ← IO.ofExcept (ESTree.Decode.program referenceJson)
  unless actual.program == reference do
    throw (IO.userError "typed native JavaScript Program differs from the Acorn reference")
  unless actual.writtenImports == #["seed", "step"] do
    throw (IO.userError s!"typed import writes differ from the fixture expectation: {actual.writtenImports}")

def main (args : List String) : IO UInt32 := do
  match args with
  | [sourcePath, referencePath] =>
    try
      run sourcePath referencePath
      return 0
    catch error =>
      IO.eprintln s!"typed-differential: {error}"
      return 1
  | _ =>
    IO.eprintln "usage: typed-differential <module.mjs> <acorn-reference.json>"
    return 2

end
