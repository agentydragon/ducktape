module

import Operations.Graph
import Operations.GuardedArithmetic
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarRows

private def observe {p} (link : CheckedLink p World.probe []) : IO String := do
  let api ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some cell := api.lookup "before" | throw (IO.userError "missing before export")
  match Machine.runProgram World.probe [] 128 p with
  | .ok () s =>
    let some (.num n) := (s.cellAt cell).bind (·.value) | throw (IO.userError "missing before value")
    return if n == 10 then "10" else if n == 15 then "15" else s!"{n}"
  | .throw _ _ => return "throw"
  | _ => throw (IO.userError "unexpected startup outcome")

private def inspect (entry code : String) (moved : List Nat) (back : List String)
    (src : List Nat) (expected : String) (refusal : Option String) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource code)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (GraphState.init [] entry input)
  let dep := "main/values.mjs"
  let moves : List MoveOperation := [⟨entry, dep, moved, .declared back⟩]
  for retain in [false, true] do
    match state.inspectBatch [] moves [(entry,[dep])] .checked retain with
    | .error r => throw (IO.userError r.reason)
    | .ok a =>
      let pair := a.pair
      unless source pair == src && target pair == moved ++ src.filter (!moved.contains ·) do
        throw (IO.userError s!"unexpected linked order {source pair} → {target pair}")
      let old ← observe pair.before
      let new ← observe pair.after
      unless old == "10" && new == expected do throw (IO.userError s!"unexpected before: {old} → {new}")
      if refusal != some "missing source arithmetic budget" then
        let .error "conflicting schedule" := ScalarSchedule.check pair
          | throw (IO.userError "expected scalar conflict")
      match GuardedArithmetic.check pair with
      | .ok ⟨c⟩ =>
        have _layout := c.exactLayout []
        have _checkpoint := c.checkpoint World.probe [] 128
        unless refusal.isNone do throw (IO.userError "unexpected guarded acceptance")
      | .error why =>
        unless refusal == some why do throw (IO.userError s!"unexpected guarded refusal: {why}")
      IO.println s!"{entry} retain={retain} {target pair} before={old}→{new} {refusal.getD "accepted"}"

public def main (args : List String) : IO Unit := do
  let [dir] := args | throw (IO.userError "expected fixture directory")
  let read := fun name => IO.FS.readFile (System.FilePath.mk dir / name)
  let entry := "entry.mjs"
  let code ← read entry
  let src := List.range 7
  inspect "snapshot.mjs" (← read "snapshot.mjs") [1,2] [] (List.range 3) "10" none
  inspect entry code [2] [] src "10" none
  inspect entry code [0,1,3,4,5] [] src "10" none
  inspect entry code [1] [entry] src "throw" (some "conflicting schedule")
  inspect entry code [0,1,2,3,5] [] src "15" (some "conflicting schedule")
  inspect entry "export const before = 10; export const flag = true;" [0] [] [0,1] "10"
    (some "missing source arithmetic budget")
