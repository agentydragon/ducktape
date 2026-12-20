module

import Operations.Graph
import Operations.Host.StopCrossing
import Operations.NormalExport
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations

private def program (body : String) (binding := "live") : IO Program := do
  let source := "var live; export {" ++ binding ++ " as answer}; async function update() { " ++ body ++
    " } update(); export const initial = live;"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  return (← IO.ofExcept (GraphState.init [] file.name input)).installed

private theorem admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]

public def main : IO Unit := do
  -- Both initial snapshots precede the resumed assignment. Only the live
  -- export changes after the machine drains the reaction job.
  let a ← program "live = (await 0) + 1;"
  let b ← program "live = (await 0) + 2;"
  let some runs := NormalExport.observe? World.probe [] a b 128
    | throw (IO.userError "the resumed assignments did not finish")
  let some ⟨initial, _⟩ := NormalExport.sharedAddress? World.probe a b "initial"
    | throw (IO.userError "missing initial snapshot")
  unless NormalExport.value runs.left initial == some .undef && NormalExport.value runs.right initial == some .undef do
    throw (IO.userError "the assignment ran before the snapshot")
  for name in ["initial", "live"] do
    if (NormalExport.refute? admitted runs name).isSome then
      throw (IO.userError "an unchanged snapshot or private spelling distinguished the programs")
  let some mismatch := NormalExport.refute? admitted runs "answer"
    | throw (IO.userError "missed the resumed write through a public alias")
  unless mismatch.before == .num 1 && mismatch.after == .num 2 do
    throw (IO.userError "wrong values after draining jobs")
  have _endings := mismatch.notEquivalent .endings
  let redirected ← program "live = (await 0) + 2;" "initial"
  unless (NormalExport.address World.probe redirected "answer") == some initial &&
      (NormalExport.sharedAddress? World.probe a redirected "answer").isNone do
    throw (IO.userError "a public alias redirected to the snapshot matched the live binding")
  if (NormalExport.observe? World.probe [] a b 0).isSome then
    throw (IO.userError "exhaustion counted as normal completion")

  -- The unanswered read occurs inside the resumed activation.
  let early ← program "await 0; hook; live = {};"
  let late ← program "await 0; live = {}; hook;"
  let some ⟨_exact⟩ := HostStopCrossing.refute? admitted .undefined .object "hook" early late "answer" 128
    | throw (IO.userError "missed the object assignment across a resumed host stop")
