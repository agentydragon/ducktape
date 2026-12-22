module

public import Operations.Machine.Schedule

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Run both installed schedules, including their job drains, and read the
same public object through the live export cell in each final state. -/
def checkPivotExport {p q : Program} (machine : MachineFamily.Checked p q) (name : Name) (fuel : Nat) : IO Unit := do
  let some left := exports World.probe p | throw (IO.userError "source exports did not resolve")
  let some right := exports World.probe q | throw (IO.userError "candidate exports did not resolve")
  let some cell := left.lookup name | throw (IO.userError s!"source export {name} is missing")
  unless right.lookup name == some cell do throw (IO.userError s!"candidate changed the cell for {name}")
  let .ok () source := Machine.runProgram World.probe [] fuel p
    | throw (IO.userError "source pivot did not complete")
  let .ok () candidate := Machine.runProgram World.probe [] fuel q
    | throw (IO.userError "candidate pivot did not complete")
  let .ok (.obj a) _ := readCell cell source | throw (IO.userError "source export is not an object")
  let .ok (.obj b) _ := readCell cell candidate | throw (IO.userError "candidate export is not an object")
  unless a == b && (source.objAt a).isSome && (candidate.objAt b).isSome &&
      (StateMatch.probe source candidate).isSome do
    throw (IO.userError "pivot changed the exported allocation or final state")
  have _all : ∀ w d n, Machine.runProgram w d n p = Machine.runProgram w d n q := machine.run
  pure ()

end EsmSplit.Approaches.Operations
end
