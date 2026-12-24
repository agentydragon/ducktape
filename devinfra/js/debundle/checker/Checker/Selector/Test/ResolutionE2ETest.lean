module

import Checker.Selector.Output
import Checker.Selector.Placement
import Checker.Selector.SpecTree
import NativeJs.Input
import Lean.Data.Json


open Lean (Json)
open Debundle.Checker.AuthoredSpec
open Debundle.Checker.SelectorCandidates
open Debundle.Checker.Resolved
open Debundle.Checker.SelectorOutput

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
  check (placement.imports == [("logic", [Debundle.Checker.Resolved.ImportEntry.module "vendor/math",
      Debundle.Checker.Resolved.ImportEntry.chunk "vendor"])])
    "authored module and chunk imports were not retained in typed placement"

  let throughSource := "const early = 0, enabled = true; opaque().install(); tail();"
  let throughProgram ← IO.ofExcept (NativeJs.resolveSource throughSource)
  let throughInput : ChunkProgram := {
    chunk := "main"
    program := throughProgram.program
    modules := #[{ path := "startup", spec := {
      throughMatch := some "const DECLARATORS, enabled = true;"
      imports := some #[]
    }}]
    sourceSha256 := some digest
    importOrder := #["startup"]
  }
  let throughOutput ← IO.ofExcept (resolveOutput throughInput)
  let throughPlacement := Placement.fromSelector throughOutput.placement
  check (throughPlacement.ownership.units.map (·.owner) ==
      #[some "startup", some "startup", none, none])
    "through_match did not claim the contiguous prefix through the final split declarator"
  let throughChunk ← IO.ofExcept (resolveChunk throughInput)
  check (throughChunk.ownership.units.map (·.owner) == throughPlacement.ownership.units.map (·.owner))
    "resolveChunk did not preserve through_match prefix ownership"

  let withRest (input : ChunkProgram) : ChunkProgram := { input with
    mode := .catchallFile "rest"
    modules := input.modules.push { path := "rest", spec := { imports := some #[] } }
    importOrder := input.importOrder.push "rest"
  }
  let split ← IO.ofExcept (resolveChunk (withRest throughInput))
  check (split.ownership.units.map (·.owner) == #[some "startup", some "startup", some "rest", some "rest"])
    "the catchall took a split declarator from the prefix"

  -- Only the first packed declaration refers to the settled binding.
  let anchor : SourceMatch := { matchSource := "const selected = 1;", kind := .bindings ⟨.local "selected", #[]⟩ }
  let endpoint := "const DECLARATORS, value = AST_CONTAINS_BINDING(selected);"
  let guarded : ChunkProgram := { throughInput with
    program := (← IO.ofExcept (NativeJs.resolveSource
      "const a = 1; const x = 0, y = a; const b = 2; const p = 0, q = b;")).program
    modules := #[{ path := "startup", spec := {
      sourceMatches := #[anchor], throughMatch := some endpoint, imports := some #[]
    } }]
  }
  IO.ofExcept (assertIndexEquivalent #[guarded])
  let replayed ← IO.ofExcept (resolveChunk (withRest guarded))
  check (replayed.ownership.units.map (·.owner) ==
      #[some "startup", some "startup", some "startup", some "rest", some "rest", some "rest"])
    "deferred through_match must claim through the last split unit of the matching declaration"
  let anonymous := { guarded with modules := #[{ path := "startup", spec := {
    sourceMatches := #[anchor, { matchSource := endpoint, kind := .claimStatement none }], imports := some #[]
  } }] }
  let .error why := resolveChunk anonymous | throw (IO.userError "a deferred anonymous claim accepted a declaration")
  check (why.contains "claim_statement requires one anonymous statement") why

  let seriesSource := "const seed = { prelude: 1, first: 2, second: 3, continuation: 4, final: 5, tail: 6 }; opaquePrelude(seed.prelude); const first = seed.first; export { first as exposed }; const second = seed.second; const opaqueContinuation = seed.continuation; const final = seed.final; export { final, tail }; import './kept.mjs'; const tail = seed.tail;"
  let seriesProgram ← IO.ofExcept (NativeJs.resolveSource seriesSource)
  let series : ChunkProgram := { throughInput with
    program := seriesProgram.program
    modules := #[
      { path := "prelude", spec := { throughMatch := some "opaquePrelude(seed.prelude);", imports := some #[] } },
      { path := "first", spec := {
        sourceMatches := #[{ matchSource := "const first = seed.first;", kind := .bindings ⟨.local "first", #[]⟩ }]
        imports := some #[]
      } },
      { path := "second", spec := {
        sourceMatches := #[{ matchSource := "const second = seed.second;", kind := .bindings ⟨.local "second", #[]⟩ }]
        imports := some #[]
      } },
      { path := "continuation", spec := { throughMatch := some "const final = seed.final;", imports := some #[] } }
    ]
    importOrder := #["prelude", "first", "second", "continuation"]
  }
  let seriesChunk ← IO.ofExcept (resolveChunk series)
  check (seriesChunk.ownership.units.map (·.owner) ==
      #[some "prelude", some "prelude", some "first", none, some "second", some "continuation",
        some "continuation", none, none, none])
    "ordered through_match spans did not preserve exact owners, metadata and residual units"

  let importedCall : ChunkProgram := { throughInput with
    program := (← IO.ofExcept (NativeJs.resolveSource
      "const ready = true; import { log } from './vendor.js'; log(ready);")).program
    modules := #[{ path := "startup", spec := { throughMatch := some "log(ready);", imports := some #[] } }]
  }
  let called ← IO.ofExcept (resolveChunk importedCall)
  check (called.ownership.units.map (·.owner) == #[some "startup", none, some "startup"])
    "through_match must preserve the import between a declaration and its use"

  let exhausted ← IO.ofExcept (resolveChunk (withRest importedCall))
  check (exhausted.ownership.units.map (·.owner) == #[some "startup", none, some "startup"] &&
      exhausted.ownership.owners == ["startup"] && exhausted.imports == [("startup", [])])
    "a prefix spanning all executable units retained an empty catchall or moved the import"

  let importEnd : ChunkProgram := { throughInput with
    program := (← IO.ofExcept (NativeJs.resolveSource "const early = 0; import './effect.mjs';")).program
    modules := #[{ path := "startup", spec := { throughMatch := some "import './effect.mjs';", imports := some #[] } }]
  }
  let .error why := resolveOutput importEnd | throw (IO.userError "accepted a static import as the prefix endpoint")
  check (why.contains "startup: through_match: static import at unit 1") why

  let simpleThroughProgram ← IO.ofExcept (NativeJs.resolveSource
    "const early = 0; opaque().install(); tail();")
  let simpleThrough : ChunkProgram := { throughInput with
    program := simpleThroughProgram.program
    modules := #[{ path := "startup", spec := {
      throughMatch := some "EXPR().install();"
      imports := some #[]
    }}]
  }
  let simpleThroughOutput ← IO.ofExcept (resolveOutput simpleThrough)
  check ((Placement.fromSelector simpleThroughOutput.placement).ownership.units.map (·.owner) ==
      #[some "startup", some "startup", none])
    "through_match did not claim its simple leading startup prefix"

  let missing : ChunkProgram := { throughInput with
    program := (← IO.ofExcept (NativeJs.resolveSource "init();")).program
    modules := #[{ path := "startup", spec := {
      throughMatch := some "EXPR().install();"
      imports := some #[]
    }}]
  }
  check (!(resolveOutput missing).isOk) "accepted a missing through_match"
  let ambiguous : ChunkProgram := { missing with
    program := (← IO.ofExcept (NativeJs.resolveSource "one().install(); two().install();")).program
  }
  check (!(resolveOutput ambiguous).isOk) "accepted an ambiguous through_match"
  let conflictingBinding : SourceMatch := {
    matchSource := "const early = 0;"
    kind := .bindings ⟨.local "early", #[]⟩
  }
  let startupSpec : Module := { throughMatch := some "opaque().install();", imports := some #[] }
  let otherSpec : Module := { sourceMatches := #[conflictingBinding], imports := some #[] }
  let conflict : ChunkProgram := { throughInput with
    modules := #[
      { path := "startup", spec := startupSpec },
      { path := "other", spec := otherSpec }
    ]
    importOrder := #["startup", "other"]
  }
  check (!(resolveOutput conflict).isOk) "accepted a through_match prefix conflicting with another owner"
  let .error why := resolveOutput { conflict with mode := .catchallFile "other" }
    | throw (IO.userError "a prefix overwrote an explicit claim made by the catchall owner")
  check (why.contains "startup prefix conflicts at unit 0, already claimed by other") why
