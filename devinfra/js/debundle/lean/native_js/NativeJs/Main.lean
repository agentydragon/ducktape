import EsmSplit.ESTree.Encode
import NativeJs.Input

open Lean

private def run (mode path : String) : IO Json := do
  unless mode == "parse" || mode == "parse-with-import-writes" do
    throw (IO.userError "expected parse or parse-with-import-writes")
  let result ← NativeJs.readModule path
  let program := ESTree.Encode.program result.program
  return if mode == "parse" then program else
    Json.mkObj [("program", program), ("writtenImports", toJson result.writtenImports)]

def main : List String → IO UInt32
  | [mode, path] => do
    try
      IO.println (← run mode path).compress
      return 0
    catch error =>
      IO.eprintln s!"native-js: {error}"
      return 1
  | _ => do
    IO.eprintln "usage: native-js (parse | parse-with-import-writes) <module.mjs>"
    return 2
