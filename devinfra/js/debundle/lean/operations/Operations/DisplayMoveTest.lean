module

import Operations.DisplayRegistration
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTree.Print
import EsmSplit.ESTreeEmit
import NativeJs.Input

open EsmSplit.Approaches.Operations

private def plan (source : String) (name : String) (units : List Nat := [0, 1, 2]) : Except String GraphState := do
  let parsed ← NativeJs.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let initial ← GraphState.init [] file.name input
  let move : Operation := .move ⟨file.name, "cells.mjs", units, .declared []⟩
  let rename : Operation := .rename ⟨"cells.mjs", name, "changed"⟩
  (applyAll (·.apply · []) initial [move, rename]).mapError (·.refusal.reason)

/-- The rename guard may reject the observable name before a graph reaches
the display checker. A different planning failure is not a valid control. -/
private def rejectObservableRename (source : String) : Except String Unit := do
  match plan source "commit" with
  | .error "`commit` supplies the observable name of a function or class; cannot certify a change to `changed`" =>
    pure ()
  | .error why => throw s!"unexpected planning failure: {why}"
  | .ok state =>
    let .error "renamed declaration does not own the export" := DisplayMove.check state "selected" "commit"
      | throw "expected display checker to refuse an observable rename"

private def checked (source : String) : Except String GraphState := do
  let state ← plan source "flag"
  let evidence ← DisplayMove.check state "selected" "commit"
  unless evidence.scalar.unit == 0 && evidence.printed == "changed" && evidence.key.spelling == "commit" do
    throw "unexpected display keys"
  let .error "renamed declaration does not own the export" := DisplayMove.check state "backup" "commit"
    | throw "accepted an equal-valued second cell"
  let rebound ← plan (source.replace "flag as selected" "spare as selected") "flag"
  let .error "renamed declaration does not own the export" := DisplayMove.check rebound "selected" "commit"
    | throw "accepted an export redirected to an equally initialized cell"
  rejectObservableRename source
  rejectObservableRename (source.replace "function commit() { flag = true; }" "class commit {}")
  return state

private def abrupt (source : String) : Except String GraphState := do
  let state ← plan source "flag"
  let expected := DisplayWriter.Exit.raise "written"
  discard <| DisplayMove.check state "selected" "commit" expected
  let altered ← plan (source.replace "written" "other") "flag"
  let .error "unexpected callback body" := DisplayMove.check altered "selected" "commit" expected
    | throw "accepted an altered callback throw"
  let redirected ← plan (source.replace "flag as selected" "spare as selected") "flag"
  let .error "renamed declaration does not own the export" :=
      DisplayMove.check redirected "selected" "commit" expected
    | throw "accepted a redirected export on the throw path"
  return state

private def duringStartup (source : String) : Except String GraphState := do
  let moved := [0, 1, 2, 3, 4]
  let state ← plan source "flag" moved
  let inspect (s : GraphState) (k : Nat) := DisplayMove.check s "selected" "commit" (.tdz "late") (some k)
  let evidence ← inspect state 3
  let site ← DisplayMove.registration evidence
  unless site.host == "register" do throw "unexpected registration host"
  let swapped ← plan (source.replace "register(commit); let late = false;" "let late = false; register(commit);")
    "flag" moved
  let .error "expected an uninitialized lexical" := inspect swapped 4
    | throw "accepted a read after initialization as a TDZ read"
  let wrong ← plan (source.replace "register(commit)" "register(spare)") "flag" moved
  let .error "different callback argument" := DisplayMove.registration (← inspect wrong 3)
    | throw "accepted a different registration argument"
  let rebound ← plan (source.replace "flag as selected" "spare as selected") "flag" moved
  let .error "renamed declaration does not own the export" := inspect rebound 3
    | throw "accepted a different public cell during reentry"
  return state

public def main (args : List String) : IO Unit := do
  let (input, dir, validate) ← match args with
    | [input, dir] => pure (input, dir, checked)
    | [input, dir, "tdz"] => pure (input, dir, duringStartup)
    | [input, dir, "throw"] => pure (input, dir, abrupt)
    | _ => throw (IO.userError "expected source and output directory")
  let source ← IO.FS.readFile input
  let state ← IO.ofExcept (validate source)
  let graph := state.checked
  let [part] := graph.parts | throw (IO.userError "expected one source")
  let planned ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms graph.program graph.nodes source
    (some "entry.mjs") part.renames.display)
  let original ← IO.ofExcept (ESTree.OutputCheck.original source part.renames)
  let mut files : ESTree.Files := ∅
  for (name, ast) in planned.toList do
    let path := System.FilePath.mk dir / name
    let text ← IO.ofExcept (ESTree.Print.program original ast)
    IO.FS.writeFile path text
    let read ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile path))
    let verified ← IO.ofExcept (ESTree.OutputCheck.compare original ast read.program)
    files := files.insert name (restoreProgram part.renames.restore (· == "cells.mjs") name verified)
  discard <| IO.ofExcept (CoreJS.ConstructedOutput.checkConstructedOutput files graph.program .openWorldReferences)
