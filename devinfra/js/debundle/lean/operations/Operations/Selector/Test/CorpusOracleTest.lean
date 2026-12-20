module

import Operations.Selector.Output
import Operations.Selector.SpecTree
import NativeJs.Input
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import Selector.Export
import Lean.Data.Json


open Lean (Json)
open EsmSplit.Approaches.Operations.AuthoredSpec
open EsmSplit.Approaches.Operations.SelectorCandidates
open EsmSplit.Approaches.Operations.SelectorOutput

namespace EsmSplit.Approaches.Operations.SelectorCorpusOracleTest

private partial def canonicalJson : Json → Json
  | .obj object =>
    let fields := object.toList.mergeSort (fun left right => left.1 < right.1)
    Json.mkObj (fields.map fun (key, value) => (key, canonicalJson value))
  | .arr values => .arr (values.map canonicalJson)
  | value => value

private def sameJson (left right : Json) : Bool :=
  canonicalJson left == canonicalJson right

private def firstDifference (left right : Array Json) : Option Nat := Id.run do
  let common := min left.size right.size
  for index in List.range common do
    if !sameJson left[index]! right[index]! then return some index
  if left.size != right.size then return some common
  return none

private def requiredArray (json : Json) (field : String) : IO (Array Json) := do
  let value ← IO.ofExcept (json.getObjVal? field)
  IO.ofExcept ((value.getArr?).mapError fun why => s!"{field}: {why}")

private def requirePlacement (rows : Array Json) (chunk : String) : IO Json := do
  let matchingRows := rows.filter fun row =>
    (row.getObjValAs? String "chunk_id").toOption == some chunk
  match matchingRows.toList with
  | [row] => pure row
  | [] => throw (IO.userError s!"Rust oracle has no placement for chunk {chunk}")
  | _ => throw (IO.userError s!"Rust oracle repeats placement for chunk {chunk}")

private def compareRows (chunk : String) (expectedRows actualRows : Array Json) : IO Unit := do
  match firstDifference expectedRows actualRows with
  | none => pure ()
  | some index =>
    let expected := expectedRows[index]?.map Json.compress |>.getD "<no row>"
    let actual := actualRows[index]?.map Json.compress |>.getD "<no row>"
    throw (IO.userError s!"{chunk}: selector outcomes differ at row {index}; expected {expected}; got {actual}")

private def compareChunk (chunk : String) (output : Selector.Export.Output)
    (expectedPlacements : Array Json) (expectedRows : Array Json) : IO Unit := do
  let expectedPlacement ← requirePlacement expectedPlacements chunk
  let actualPlacement := output.placement.toJson
  let expectedHash ← IO.ofExcept (expectedPlacement.getObjValAs? String "source_sha256")
  let actualHash := output.placement.sourceSha256
  unless expectedHash == actualHash do
    throw (IO.userError s!"{chunk}: source hash differs (Rust {expectedHash}, Lean {actualHash})")
  unless sameJson expectedPlacement actualPlacement do
    throw (IO.userError s!"{chunk}: canonical placement differs from the Rust oracle")
  let actualRows ← IO.ofExcept (output.outcomes.toRowsJson.getArr?)
  compareRows chunk expectedRows actualRows

private def sourceManifest (manifestPath : String) : IO (Array (String × String)) := do
  let raw ← IO.FS.readFile manifestPath
  let mut entries := #[]
  for line in raw.splitOn "\n" do
    if line.trimAscii.toString.isEmpty then continue
    match line.splitOn "\t" with
    | [chunk, path] =>
      if chunk.isEmpty || path.isEmpty then throw (IO.userError s!"{manifestPath}: empty chunk or source path")
      if entries.any (·.1 == chunk) then throw (IO.userError s!"{manifestPath}: duplicate chunk {chunk}")
      entries := entries.push (chunk, path)
    | _ => throw (IO.userError s!"{manifestPath}: expected one tab-separated chunk and source path per line")
  if entries.isEmpty then throw (IO.userError s!"{manifestPath}: no source chunks")
  return entries

private def authoredImportOrder (path : System.FilePath) : IO (Array (String × Array String)) := do
  let source ← IO.FS.readFile path
  IO.ofExcept do
    let raw ← Yaml.parse source
    match ← Yaml.find? raw "import_order" with
    | none => pure #[]
    | some order => (← Yaml.entries order).mapM fun (chunk, owners) => do
      let owners ← Yaml.strings owners
      pure (chunk, owners)

private def chunkInput (tree : TreeData) (chunk sourcePath : String) : IO ChunkProgram := do
  let bytes ← IO.FS.readBinFile sourcePath
  let some source := String.fromUTF8? bytes
    | throw (IO.userError s!"{sourcePath}: source is not UTF-8")
  let parsed ← IO.ofExcept ((NativeJs.resolveSource source).mapError fun why => s!"{sourcePath}: {why}")
  let modules : Array ModuleSpec := tree.modules.filterMap fun module =>
    if module.chunk == chunk then
      some { path := module.path, canonicalPath := some module.canonicalPath, spec := module.contents }
    else none
  let chunkImports := (tree.config.chunkImports.find? (·.1 == chunk)).map (·.2)
  if modules.isEmpty && chunkImports.isNone then throw (IO.userError s!"authored spec has no modules for chunk {chunk}")
  let importOrder := (tree.config.importOrder.find? (·.1 == chunk)).map (·.2) |>.getD #[]
  return {
    chunk
    program := parsed.program
    modules
    sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 bytes))
    importOrder
    chunkImports
  }

private def run (args : List String) : IO Unit := do
  let [configPath, specRootArg, sourceManifestPath, rustPlacementArg, rustOutcomePath] := args
    | throw (IO.userError "usage: selector corpus oracle CONFIG MODULES_ROOT|SPEC_ANCHOR SOURCE_MANIFEST RUST_PLACEMENT|- RUST_OUTCOMES")
  let configPath := System.FilePath.mk configPath
  let specRootArg := System.FilePath.mk specRootArg
  let specRoot := if specRootArg.toString.endsWith "/modules" then specRootArg
    else (specRootArg.parent.getD ".") / "modules"
  let loadedTree := (← loadTree configPath specRoot).toTreeData
  let tree ← if specRootArg.toString.endsWith "/modules" then pure loadedTree else do
    let importOrder ← authoredImportOrder specRootArg
    pure { loadedTree with config := { loadedTree.config with importOrder } }
  let sources ← if sourceManifestPath == "auto" then do
    let sourceRoot := (configPath.parent.getD ".") / "chunks"
    let chunks := tree.config.importOrder.map Prod.fst
    if chunks.isEmpty then throw (IO.userError "config has no import_order chunks for auto source manifest")
    pure (chunks.map fun chunk => (chunk, (sourceRoot / (chunk ++ ".js")).toString))
  else sourceManifest sourceManifestPath
  let rustPlacements ← if rustPlacementArg == "-" then pure none else do
    let raw ← IO.FS.readFile rustPlacementArg
    let json ← IO.ofExcept ((Json.parse raw).mapError fun why => s!"{rustPlacementArg}: {why}")
    some <$> requiredArray json "placements"
  let rustOutcomeJson ← IO.FS.readFile rustOutcomePath >>= fun raw =>
    IO.ofExcept ((Json.parse raw).mapError fun why => s!"{rustOutcomePath}: {why}")
  let rustOutcomes ← IO.ofExcept ((rustOutcomeJson.getArr?).mapError fun why =>
    s!"{rustOutcomePath}: {why}")
  for (chunk, sourcePath) in sources do
    let input ← chunkInput tree chunk sourcePath
    let report ← IO.ofExcept ((SelectorOutput.resolveReport input).mapError fun why =>
      s!"{chunk}: selector report failed: {why}")
    let expectedRows := rustOutcomes.filter fun row =>
      (row.getObjValAs? String "chunk").toOption == some chunk
    let actualRows ← IO.ofExcept (report.toRowsJson.getArr?)
    if let some rustPlacements := rustPlacements then
      let output ← IO.ofExcept ((SelectorOutput.resolveOutput input).mapError fun why =>
        s!"{chunk}: Rust has placement but Lean refuses: {why}")
      compareChunk chunk output rustPlacements expectedRows
      IO.println s!"{chunk}: placement and {expectedRows.size} selector outcomes match"
    else
      let hasFailure := actualRows.any fun row =>
        (row.getObjValAs? String "severity").toOption == some "error"
      unless hasFailure do throw (IO.userError s!"{chunk}: Rust has no placement but all Lean outcomes resolve")
      if (SelectorOutput.resolveOutput input).isOk then
        throw (IO.userError s!"{chunk}: Lean produced placement despite Rust refusing it")
      compareRows chunk expectedRows actualRows
      IO.println s!"{chunk}: {expectedRows.size} selector outcomes match; both resolvers refuse placement"

public def main (args : List String) : IO UInt32 := do
  try
    run args
    return 0
  catch error =>
    IO.eprintln s!"selector corpus oracle: {error}"
    return 1

end EsmSplit.Approaches.Operations.SelectorCorpusOracleTest

public def main (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.SelectorCorpusOracleTest.main args
