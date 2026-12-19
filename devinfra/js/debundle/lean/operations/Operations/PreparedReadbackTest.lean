module

import Operations.PreparedReadback
import Operations.ScalarJoined
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit EsmSplit.Approaches.Operations ModuleFiles

private def suite (root : System.FilePath) : IO Unit := do
  let entry := "entry.mjs"
  let owner := "values.mjs"
  let parsed ← IO.ofExcept (NativeJs.resolveSource "const a = 2; const b = 9; export const result = a + b;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let source ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let moves : List MoveOperation := [⟨entry, owner, [0,1], .declared []⟩]
  -- These are supplied planning inputs, not evidence that a retry occurred.
  for retain in [false, true] do
    match seen : source.inspectBatch [] moves [(entry, [owner])] .checked retain with
    | .error why => throw (IO.userError why.reason)
    | .ok attempt =>
      have ⟨install, _placement, _resume⟩ := GraphState.inspectBatch_checked seen
      have ⟨_built, _fromPlan⟩ := GraphState.inspectBatch_parts seen
      let parts := attempt.parts
      let program := attempt.program
      let v := PreparedReadback.view source parts
      let some dep := program.find owner | throw (IO.userError "missing generated provider")
      unless dep.body.map Prod.fst == [0,1] do throw (IO.userError "wrong prepared owner")
      let outputs ← parts.toList.mapM fun part => do
        let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
          source.nodes part.file.source (some part.file.name) part.renames.display)
        pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
                renames := part.renames } : OutputPart)
      for redirect in [false, true] do
        let out := root / "out"
        let verdict ← certifyOutput (α := Unit) outputs out (root / "work") fun tree => do
          if !redirect then
            let ⟨physical⟩ ← IO.ofExcept (PreparedReadback.check input source parts program tree)
            let ⟨schedule⟩ ← IO.ofExcept (ScalarSchedule.check attempt.pair)
            let src ← IO.ofExcept (ScalarStartup.source source.installed v.startupDisplay 128)
            let run : ScalarJoined.Verified input source v 128 tree :=
              ScalarJoined.Verified.ofSchedule (physical.installed install) schedule src
            have same := Except.ok.inj (run.installed.symm.trans (physical.installed install))
            let link : CheckedLink run.program ScalarStartup.world v.startupDisplay :=
              same.symm ▸ attempt.pair.after.forWorld ScalarStartup.world v.startupDisplay
            let api ← IO.ofExcept (EntryExports.resolve run.program.entry link.linked)
            let some addr := api.lookup "result" | throw (IO.userError "missing result export")
            let .ok (.num 11) _ := readCell addr run.source.final |
              throw (IO.userError "wrong result after startup")
            let .error "prepared parts differ from the inspected program" :=
                PreparedReadback.check input source parts source.checked.program tree |
              throw (IO.userError "misidentified the inspected program")
            return .error "inspection complete; no publication"
          let path := tree.directory / entry
          let text ← IO.FS.readFile path
          let edit := text.replace "a, b" "b as a, b"
          if edit == text then throw (IO.userError s!"missing generated import: {text}")
          IO.FS.writeFile path edit
          let parsed ← loadModule path
          let some report := parsed.writtenImports | throw (IO.userError "missing parser report")
          let changed := { tree with
            files := tree.files.insert entry parsed.program
            writtenImports := tree.writtenImports.insert entry report }
          let decoded ← IO.ofExcept (GraphRealization.decode input v changed)
          unless decoded.fileUnitPlacements == program.fileUnitPlacements do
            throw (IO.userError "redirect changed the placement")
          -- Even an unexpected acceptance must not trigger the staging rename.
          let .error reason := PreparedReadback.check input source parts program changed |
            throw (IO.userError "accepted redirected import")
          return .error reason
        let expected := if redirect then "reread output differs from the constructed CoreJS program"
          else "inspection complete; no publication"
        let .error actual := verdict | throw (IO.userError "inspection promoted output")
        unless actual == expected && !(← out.pathExists) do throw (IO.userError s!"unexpected verdict: {actual}")

public def main : IO Unit := IO.FS.withTempDir suite
