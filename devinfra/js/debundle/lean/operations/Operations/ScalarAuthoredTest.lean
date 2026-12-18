module

import Operations.ScalarAuthored
import Operations.GraphRealization
import Operations.GraphTrace

open CoreJS EsmSplit EsmSplit.Approaches.Operations ModuleFiles ScalarAuthored

public def main (args : List String) : IO Unit := do
  let [dir, out] := args | throw (IO.userError "expected fixture and output directories")
  let root := System.FilePath.mk dir
  let bad ← ScalarAuthored.load root "wrong"
  let .error "wrong selector owners" := ScalarAuthored.resolve bad |
    throw (IO.userError "valid selectors assigned to wrong owners were not refused")
  let f ← ScalarAuthored.load root
  let h ← IO.ofExcept (ScalarAuthored.resolve f)
  match initialized : GraphState.init [.ecmascript] ScalarAuthored.entry h.input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    match applied : applyAll (·.apply · []) initial [Resolved.Step.batch h.steps] with
    | .error why => throw (IO.userError (toString why))
    | .ok final =>
      unless final.startupDisplay.isEmpty do throw (IO.userError "unexpected rename")
      let parts ← final.checked.parts.mapM fun part => do
        let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
          final.nodes part.file.source (some part.file.name) part.renames.display)
        pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes, renames := part.renames } : OutputPart)
      IO.ofExcept (← certifyOutput parts (System.FilePath.mk out / "emitted") (System.FilePath.mk out / "work") fun tree => pure do
        let ⟨physical⟩ ← GraphRealization.check h.input initial final tree
        let realized := physical.strict initialized applied
        have _fixed : GraphRealization.Realized h.input initial final [expected] tree := h.fixedLog ▸ realized
        let _ ← realized.output
        pure ())
