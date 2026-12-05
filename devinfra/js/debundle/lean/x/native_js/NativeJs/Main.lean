import EsmSplit.ESTree.Encode
import NativeJs.Parser
import NativeJs.Resolve

open Lean

private def run (mode path : String) : IO Json := do
  unless mode == "parse" || mode == "parse-with-import-writes" do
    throw (IO.userError "expected parse or parse-with-import-writes")
  let bytes ← IO.FS.readBinFile path
  let some source := String.fromUTF8? bytes | throw (IO.userError "source is not UTF-8")
  let result ← IO.ofExcept <| NativeJs.parse source >>= NativeJs.resolve
  let program := ESTree.Encode.program result.program
  return if mode == "parse" then program else
    Json.mkObj [("program", program), ("writtenImports", toJson result.writtenImports)]

def main : List String → IO UInt32
  | [mode, path] => do
    try
      IO.println (← run mode path).compress
      return 0
    catch error =>
      IO.eprintln s!"native-js: {path}: {error}"
      return 1
  | _ => do
    IO.eprintln "usage: native-js (parse | parse-with-import-writes) <module.mjs>"
    return 2
