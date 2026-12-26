module

import Checker.Machine.Scope.SparseMetadataTest

open CoreJS SparseMetadataExamples

public def main : IO Unit := do
  let run := Machine.runProgram World.probe []
  unless output (run 32 source) == #["true"] && output (run 32 reversed) == #["undefined"] do
    throw (IO.userError "reordering the sparse read did not change the trace")
  let .ok () small := run 2 terminalSparse | throw (IO.userError "hoisted row did not finish at two ticks")
  unless run 2 terminalPadded matches .fuel do throw (IO.userError "padding finished at two ticks")
  let .ok () large := run 8 terminalPadded | throw (IO.userError "padding did not finish")
  unless small.heap.size == 2 && large.heap.size == 3 &&
      small.cellAt ⟨1, 0⟩ == large.cellAt ⟨1, 0⟩ do throw (IO.userError "padding changed the wrong region")
  for (padded, size) in [(false, 2), (true, 3)] do
    unless hoistedShape (run 8 (hoisted padded)) == some (size, 1, 0, some ⟨1, 0⟩) do
      throw (IO.userError "wrong closure capture or allocation region")
    unless unknownShape (run 16 (opaqueProgram padded)) == some (size, 1) do
      throw (IO.userError "wrong unknown result or state")
    unless throwShape (Machine.runProgram throwingWorld [] 16 (opaqueProgram padded)) == some (size, 1, 1) do
      throw (IO.userError "lost throwing host state")
