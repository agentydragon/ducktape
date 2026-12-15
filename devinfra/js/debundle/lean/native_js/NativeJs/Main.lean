module

import EsmSplit.ESTree.Encode
import NativeJs.Input
import NativeJs.ConstructorSites

public section

open Lean

private def run (mode path : String) : IO Json := do
  if mode == "constructor-sites" then
    return toJson (← IO.ofExcept (NativeJs.constructorSites (← IO.FS.readFile path)))
  unless mode == "parse" || mode == "parse-with-import-writes" do
    throw (IO.userError "expected parse, parse-with-import-writes or constructor-sites")
  let source ← NativeJs.readSource path
  let result ← IO.ofExcept ((NativeJs.resolveSource source).mapError fun why =>
    s!"source rejected: {path}: {why}")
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
    IO.eprintln "usage: native-js (parse | parse-with-import-writes | constructor-sites) <module.mjs>"
    return 2

end
