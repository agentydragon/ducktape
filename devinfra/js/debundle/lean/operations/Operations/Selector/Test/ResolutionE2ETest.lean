module

import Operations.Selector.Output
import Operations.Selector.Placement
import Operations.Selector.SpecTree
import NativeJs.Input
import Lean.Data.Json


open Lean (Json)
open EsmSplit.Approaches.Operations.AuthoredSpec
open EsmSplit.Approaches.Operations.SelectorCandidates
open EsmSplit.Approaches.Operations.Resolved
open EsmSplit.Approaches.Operations.SelectorOutput

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

public def main : IO Unit := do
  let source := String.intercalate "\n" [
    "import { helper } from \"vendor/math\";",
    "const first = 1;",
    "const second = first + helper;",
    "const result = second;",
    "register(second);",
    ""]
  let authoredYaml := String.intercalate "\n" [
    "members:",
    "  - name: helper",
    "    selector:",
    "      binding: { name: helper, kind: import_specifier }",
    "source_matches:",
    "  - match: |",
    "      const localFirst = 1;",
    "      const localSecond = localFirst + helper;",
    "    bindings:",
    "      - local: localFirst",
    "        name: First",
    "      - local: localSecond",
    "        name: Second",
    "  - match: 'const result = AST_CONTAINS_BINDING(Second);'",
    "    bindings:",
    "      - local: result",
    "        name: Result",
    "  - match: 'register(Second);'",
    "    claim_statement: true",
    "imports:",
    "  - module: vendor/math",
    "  - chunk: vendor",
    ""]
  let configYaml := String.intercalate "\n" [
    "main_chunk_id: main",
    "module_roots: {logic: main}",
    "inputs: {root: extracted, js_list_path: extracted/js-files.txt}",
    "unassigned_mode: {main: {kind: inline_in_entry}}",
    "import_order: {main: [logic]}",
    ""]
  let some tmp ← IO.getEnv "TEST_TMPDIR" | throw (IO.userError "missing TEST_TMPDIR")
  let root := System.FilePath.mk tmp / "selector-resolution-e2e"
  let modulesRoot := root / "modules"
  IO.FS.createDirAll (modulesRoot / "logic")
  IO.FS.writeFile (root / "config.yaml") configYaml
  IO.FS.writeFile (modulesRoot / "logic" / "logic.yaml") authoredYaml
  IO.FS.writeFile (root / "main.js") source
  let tree ← loadTree (root / "config.yaml") modulesRoot
  check (tree.modules.map (·.path) == #["logic"])
    "filesystem loader did not produce the logical module from authored YAML"
  let some module := tree.modules[0]? | throw (IO.userError "filesystem loader returned no module")
  let spec := module.contents
  let config := tree.config
  let sourceText ← IO.FS.readFile (root / "main.js")
  let parsed ← IO.ofExcept (NativeJs.resolveSource sourceText)
  let digest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  let some (_, importOrder) := config.importOrder.find? (·.1 == "main") |
    throw (IO.userError "authoring config omitted the main chunk import order")
  let input : ChunkProgram := {
    chunk := config.mainChunkId
    program := parsed.program
    modules := #[{ path := "logic", spec }]
    sourceSha256 := some digest
    importOrder
  }
  let output ← IO.ofExcept (resolveOutput input)
  check (output.outcomes.outcomes.size == 5)
    "candidate resolution omitted a pin, grouped target, guarded target, or claim outcome"
  check (output.outcomes.outcomes.all fun row => match row.outcome with
      | .resolved .. => true
      | _ => false)
    "a selector outcome did not settle to one source placement"
  check (!(output.placement.toJson.getObjVal? "chunk_imports").isOk)
    "canonical placement serialized an omitted chunk import list"
  let empty ← IO.ofExcept (resolveOutput { input with chunkImports := some #[] })
  let emptyImports ← IO.ofExcept (empty.placement.toJson.getObjVal? "chunk_imports")
  check (emptyImports == .arr #[]) "canonical placement dropped an explicit empty chunk import list"
  let ordered ← IO.ofExcept (resolveOutput { input with
    chunkImports := some #[.qualified "vendor" "math/adapter", .chunk "vendor", .module "logic"] })
  let orderedImports ← IO.ofExcept (ordered.placement.toJson.getObjVal? "chunk_imports")
  check (orderedImports == .arr #[
    Json.mkObj [("chunk", .str "vendor"), ("module", .str "math/adapter")],
    Json.mkObj [("chunk", .str "vendor")],
    Json.mkObj [("module", .str "logic")]])
    "canonical placement changed import order or lost a qualified import"
  let placement := Placement.fromSelector output.placement
  check (placement.chunkImports.isNone &&
      (Placement.fromSelector empty.placement).chunkImports == some [] &&
      (Placement.fromSelector ordered.placement).chunkImports ==
        some [.qualified "vendor" "math/adapter", .chunk "vendor", .module "logic"])
    "typed placement changed the authored chunk import declaration"
  let chunkPlacement ← IO.ofExcept (resolveChunk input)
  check (chunkPlacement.ownership.units.map (·.owner) == placement.ownership.units.map (·.owner))
    "resolveChunk did not return the exported typed placement"
  check (chunkPlacement.ownership.owners == placement.ownership.owners &&
      chunkPlacement.imports == placement.imports)
    "resolveChunk changed authored order or imports"

  check (placement.ownership.chunk == "main") "typed placement lost the source chunk"
  check (output.placement.sourceSha256 == digest) "the selector export did not retain the supplied digest"
  check (placement.ownership.owners == ["logic"]) "typed placement lost the retained module import order"
  check (placement.ownership.units.size == 5) "typed placement changed the source-unit census"
  check (placement.ownership.units[0]?.map (·.owner) == some (some "logic")) "import-specifier pin did not claim its import unit"
  check (placement.members[0]? == some [("helper", "helper")])
    "import-specifier pin did not retain its authored readable name"
  check (placement.ownership.units[1]?.map (·.owner) == some (some "logic")) "first grouped target did not resolve"
  check (placement.members[1]? == some [("first", "First")])
    "first grouped target has the wrong member mapping"
  check (placement.ownership.units[2]?.map (·.owner) == some (some "logic")) "second grouped target did not resolve"
  check (placement.members[2]? == some [("second", "Second")])
    "second grouped target has the wrong member mapping"
  check (placement.ownership.units[3]?.map (·.owner) == some (some "logic")) "delayed binding guard did not resolve"
  check (placement.members[3]? == some [("result", "Result")])
    "delayed binding guard resolved to the wrong binding"
  check (placement.ownership.units[4]?.map (·.owner) == some (some "logic")) "referenced anonymous claim did not resolve"
  check (placement.members[4]? == some ([] : List (String × String)))
    "anonymous claim became a named exported member"
  check (placement.imports == [("logic", [EsmSplit.Approaches.Operations.Resolved.ImportEntry.module "vendor/math",
      EsmSplit.Approaches.Operations.Resolved.ImportEntry.chunk "vendor"])])
    "authored module and chunk imports were not retained in typed placement"
