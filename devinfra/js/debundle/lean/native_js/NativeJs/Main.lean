module

import EsmSplit.ESTree.Encode
import NativeJs.Input
import NativeJs.ConstructorSites

public section

open Lean

private def run (mode path : String) : IO Json := do
  if mode == "object-spread-sites" then
    let sites ← IO.ofExcept (NativeJs.objectSpreadSites (← IO.FS.readFile path))
    let range := fun (s : ESTree.Span) => Json.mkObj [("start", toJson s.start), ("end", toJson s.stop)]
    return .arr (sites.map fun site =>
      Json.mkObj [("object", range site.objectSpan), ("members", .arr (site.members.map range))])
  if mode == "first-argument-sites" then
    let sites ← IO.ofExcept (NativeJs.firstArgumentSites (← IO.FS.readFile path))
    return .arr (sites.map fun (stop, s) =>
      Json.mkObj [("callEnd", toJson stop), ("start", toJson s.start), ("end", toJson s.stop)])
  if mode == "label-sites" then
    let sites ← IO.ofExcept (NativeJs.labelSites (← IO.FS.readFile path))
    return .arr (sites.map fun (name, s) =>
      Json.mkObj [("name", toJson name), ("start", toJson s.start), ("end", toJson s.stop)])
  if mode == "constructor-sites" then
    return toJson (← IO.ofExcept (NativeJs.constructorSites (← IO.FS.readFile path)))
  unless mode == "parse" || mode == "parse-with-import-writes" do
    throw (IO.userError "expected parse, parse-with-import-writes, object-spread-sites, first-argument-sites, label-sites or constructor-sites")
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
    IO.eprintln "usage: native-js (parse | parse-with-import-writes | object-spread-sites | first-argument-sites | label-sites | constructor-sites) <module.mjs>"
    return 2

end
