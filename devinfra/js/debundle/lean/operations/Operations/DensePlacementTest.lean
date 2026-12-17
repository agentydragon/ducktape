module

import Operations.Graph
import Operations.DenseAudit
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Extract three copies across both a local marker and an allocation
whose result is discarded. The graph move alone could use the fallback. -/
public def main : IO Unit := do
  let text := "const xs = ['a', 'b']; const ys = ['c', 'd']; const empty = []; " ++
    "const marker = 7; ['retained']; const both = [...xs, ...ys]; " ++
    "const label = ['date:', ...xs]; const copy = [...empty]; export {both, label, copy, marker};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.nativeArrayIteration] entry.name input)
  let request : MoveOperation :=
    { source := entry.name, target := "early.mjs", units := [0,1,2,5,6,7], importOrder := .exact [] }
  let moved ← IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))
  let .behavioral .allOutcomes _ (.machine _) := moved.layout.proof
    | throw (IO.userError "missing machine placement")
  let pair ← IO.ofExcept (checkProbePair graph.installed moved.layout.installed)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let plan := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
  unless plan == some [4,3,5,4,6,5] do throw (IO.userError "unexpected installed exchange")
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  let check := fun ps => DenseDecision.joint? ps work plan ⟨exported, empty⟩
  let some (checkpoint, ⟨checked⟩) := check moved.promises
    | throw (IO.userError "missed the installed dense block")
  have _audit := checked.holds
  have _machine := checkpoint.before
  if (check []).isSome then throw (IO.userError "accepted without native iteration")
