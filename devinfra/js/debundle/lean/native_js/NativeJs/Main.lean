module

import EsmSplit.ESTree.Encode
import NativeJs.Input
import NativeJs.ConstructorSites

public section

open Lean

private def run (mode path : String) (sourceRanges : Bool) : IO Json := do
  if mode == "object-spread-sites" then
    let sites ← IO.ofExcept (NativeJs.objectSpreadSites (← IO.FS.readFile path))
    let range := fun (s : ESTree.Span) => Json.mkObj [("start", toJson s.start), ("end", toJson s.stop)]
    return .arr (sites.map fun site =>
      Json.mkObj [("object", range site.objectSpan), ("members", .arr (site.members.map range))])
  if mode == "label-sites" then
    let sites ← IO.ofExcept (NativeJs.labelSites (← IO.FS.readFile path))
    return .arr (sites.map fun (name, s) =>
      Json.mkObj [("name", toJson name), ("start", toJson s.start), ("end", toJson s.stop)])
  if mode == "constructor-sites" then
    return toJson (← IO.ofExcept (NativeJs.constructorSites (← IO.FS.readFile path)))
  unless mode == "parse" || mode == "parse-with-import-writes" do
    throw (IO.userError "expected parse, parse-with-import-writes, object-spread-sites, label-sites or constructor-sites")
  let result ← NativeJs.readModule path (sourceRanges := sourceRanges)
  let program := ESTree.Encode.program result.program
  return if mode == "parse" then program else
    Json.mkObj [("program", program), ("writtenImports", toJson result.writtenImports)]

private def execute (mode path : String) (sourceRanges : Bool) : IO UInt32 := do
  try
    IO.println (← run mode path sourceRanges).compress
    return 0
  catch error =>
    IO.eprintln s!"native-js: {error}"
    return 1

def main : List String → IO UInt32
  | ["parse", "--source-ranges", path] => execute "parse" path true
  | [mode, path] => execute mode path false
  | _ => do
    IO.eprintln "usage: native-js (parse | parse-with-import-writes | object-spread-sites | label-sites | constructor-sites) <module.mjs>"
    IO.eprintln "       native-js parse --source-ranges <module.mjs>"
    return 2

end
