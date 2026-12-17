module

import Operations.Graph
import EsmSplit.CoreJS.HostObservation
import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.Reachability
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- EvaluateCall saves the callee before awaiting the argument. Only that
saved object can still reach hidden once the read binding is overwritten. -/
private def pending (replaceFirst writeFirst : Bool) : IO (Array Job × Addr × Addr) := do
  let source := "let hidden = 1; let read = () => hidden; export let seen = 0; " ++
    "async function later() { seen = read(await 0); } " ++
    (if replaceFirst then "read = () => 9; later(); " else "later(); read = () => 9; ") ++
    (if writeFirst then "hidden = 2; throw 3;" else "throw 3; hidden = 2;")
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let link := (← IO.ofExcept graph.originalLink).link
  let some (_, env) := link.linked.head? | throw (IO.userError "missing entry")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private cell")
  let some read := env.vars.lookup "read" | throw (IO.userError "missing callee binding")
  let [("seen", seen)] ← IO.ofExcept (EntryExports.resolve file.name link.linked)
    | throw (IO.userError "only seen should be public")

  let .throw (.num 3) s := Machine.runProgram World.probe [] 128 graph.installed
    | throw (IO.userError "expected the module throw")
  let expected := Val.num (if writeFirst then 2 else 1)
  let .ok (.obj current) _ := readCell read s | throw (IO.userError "missing replacement")
  unless s.world.handed.isEmpty && s.out.isEmpty && s.cellAt seen == some ⟨some (.num 0), true⟩ &&
      s.cellAt hidden == some ⟨some expected, true⟩ do
    throw (IO.userError "wrong state at the throw")
  let [.reaction .fulfill none (some (.obj handler)) (.num 0)] := s.jobs.toList
    | throw (IO.userError "throw did not preserve the pending await")
  let some (.awaitContinuation frames promise false) := (s.objAt handler).bind Obj.code
    | throw (IO.userError "missing saved activation")
  let some saved := frames.findSome? (fun
      | .callArgs (.obj fn) .undef => some fn
      | _ => none)
    | throw (IO.userError "missing saved callee")
  let some fn := s.objAt saved | throw (IO.userError "missing callee object")
  let roots := frames.flatMap Frame.nodes
  unless (saved == current) == replaceFirst && roots.contains (.obj saved) && !roots.contains (.cell hidden) &&
      fn.nodes.contains (.cell hidden) == !replaceFirst do
    throw (IO.userError "wrong path from the saved call to the private cell")

  -- Check closure of the public roots, then include the pending activation.
  -- The old reader is outside this set even though its binding is inside.
  let allowed (queued : Bool) : HeapNode → Bool := fun
    | .cell a => a == seen || a == read
    | .obj a => a.region == globalObject.region || a == current || (queued && (a == handler || a == promise))
  unless accessOk s [some seen] (allowed false) && s.jobs.all (fun j => j.nodes.all (allowed true)) &&
      accessOk s [some seen] (allowed true) == replaceFirst do
    throw (IO.userError "the queue should expose the old reader only for a late replacement")

  -- A separate diagnostic drain, never part of the throwing run above.
  let .ok () resumed := Machine.drainJobs 128 1 s | throw (IO.userError "resume failed")
  let .ok value _ := readCell seen resumed | throw (IO.userError "missing resumed write")
  unless resumed.jobs.isEmpty && value == (if replaceFirst then .num 9 else expected) do
    throw (IO.userError "resume lost the saved function or read a stale value")
  return (s.jobs, hidden, seen)

public def main : IO Unit := do
  for replaceFirst in [false, true] do
    let before ← pending replaceFirst false
    let after ← pending replaceFirst true
    unless before == after do throw (IO.userError "moving the private write changed the FIFO or cell addresses")
