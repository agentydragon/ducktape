module

import Operations.Graph
import Operations.PublicIdentity
import EsmSplit.CoreJS.JobObservation
import EsmSplit.CoreJS.Reachability
import EsmSplit.CoreJS.SuspendingEquivalence
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

open CoreJS.LinkedBehavior.JobObservation (Retained snapshot)
open CoreJS.Machine.Suspending (Reaches Equivalent)
open PublicIdentity (need requireFact)

private structure Pending (replaceFirst : Bool) where
  program : Program
  state : State World.probe
  hidden : Addr
  seen : Addr
  reached : Reaches World.probe [] program (.user (.num 3)) (snapshot state (.num 3))
  kept : Retained state (.cell hidden) ↔ replaceFirst = false

private def retention (s : State World.probe) (hidden read seen : Addr) (replaceFirst : Bool) :
    Except String (PLift (Retained s (.cell hidden) ↔ replaceFirst = false)) := do
  let .ok (.obj current) _ := readCell read s | throw "missing replacement"
  match queue : s.jobs.toList with
  | [.reaction .fulfill none (some (.obj handler)) (.num 0)] =>
    let ⟨obj, ⟨found⟩⟩ ← need (s.objAt handler) "missing handler"
    match paused : obj.code with
    | some (.awaitContinuation frames promise false) =>
      let some saved := frames.findSome? (fun
          | .callArgs (.obj fn) .undef => some fn
          | _ => none)
        | throw "missing saved callee"
      let ⟨fn, ⟨callee⟩⟩ ← need (s.objAt saved) "missing callee object"
      let roots := frames.flatMap Frame.nodes
      unless (saved == current) == replaceFirst && !roots.contains (.cell hidden) do
        throw "unexpected saved callee or direct access to the private cell"
      let ⟨member⟩ ← requireFact (HeapNode.obj saved ∈ roots) "missing edge to the saved callee"
      let ⟨capture⟩ ← requireFact (HeapNode.cell hidden ∈ fn.nodes ↔ replaceFirst = false)
        "wrong callee capture"
      have kept : Retained s (.obj saved) :=
        .ofAwaitFrame (kind := .fulfill) (capability := none) (arg := .num 0)
          (Array.mem_toList_iff.mp (by rw [queue]; simp)) found paused member

      -- The public roots and current reader exclude hidden. Adding the pending
      -- job keeps this set closed only if the call saved the replacement.
      let allowed (queued : Bool) : HeapNode → Bool := fun
        | .cell a => a == seen || a == read
        | .obj a => a.region == globalObject.region || a == current || (queued && (a == handler || a == promise))
      unless accessOk s [some seen] (allowed false) do throw "public roots escaped"
      let ⟨excluded⟩ ← requireFact (allowed true (.cell hidden) = false) "private cell aliases a root"
      let ⟨jobs⟩ ← requireFact (s.jobs.all fun j => j.nodes.all (allowed true)) "missing a queued root"
      let ⟨closed⟩ ← requireFact (accessOk s [some seen] (allowed true) = replaceFirst)
        "unexpected reachability from the pending activation"
      return ⟨by
        refine ⟨fun h => Bool.eq_false_iff.mpr fun early => ?_,
          fun late => kept.edge (.obj callee (capture.mpr late))⟩
        have inside := h.envelope (A := fun n => allowed true n = true)
          (fun j hj => List.all_eq_true.mp (Array.all_eq_true_iff_forall_mem.mp jobs j hj))
          (accessOk_sound (closed.trans early)).closed
        rw [excluded] at inside
        contradiction⟩
    | _ => throw "missing saved activation"
  | _ => throw "throw did not preserve the pending await"

/-- EvaluateCall saves the callee before awaiting the argument. Only that
saved object can still reach hidden once the read binding is overwritten. -/
private def pending (replaceFirst writeFirst : Bool) : IO (Pending replaceFirst) := do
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

  let ⟨s, reached⟩ ← IO.ofExcept (show Except String { s : State World.probe //
      Reaches World.probe [] graph.installed (.user (.num 3)) (snapshot s (.num 3)) } from
    match hit : Machine.runProgram World.probe [] 128 graph.installed with
    | .throw (.num 3) s => .ok ⟨s, ⟨_, ⟨128, hit, by simp⟩, rfl, rfl⟩⟩
    | _ => .error "expected the module throw")
  let expected := Val.num (if writeFirst then 2 else 1)
  unless s.world.handed.isEmpty && s.out.isEmpty && s.cellAt seen == some ⟨some (.num 0), true⟩ &&
      s.cellAt hidden == some ⟨some expected, true⟩ do
    throw (IO.userError "wrong state at the throw")
  let ⟨kept⟩ ← IO.ofExcept (retention s hidden read seen replaceFirst)

  -- A separate diagnostic drain, never part of the throwing run above.
  let .ok () resumed := Machine.drainJobs 128 1 s | throw (IO.userError "resume failed")
  let .ok value _ := readCell seen resumed | throw (IO.userError "missing resumed write")
  unless resumed.jobs.isEmpty && value == (if replaceFirst then .num 9 else expected) do
    throw (IO.userError "resume lost the saved function or read a stale value")
  return ⟨graph.installed, s, hidden, seen, reached, kept⟩

public def main : IO Unit := do
  for replaceFirst in [false, true] do
    let before ← pending replaceFirst false
    let after ← pending replaceFirst true
    unless before.state.jobs == after.state.jobs && before.hidden == after.hidden && before.seen == after.seen do
      throw (IO.userError "moving the private write changed the FIFO or cell addresses")
    let ⟨binding, ⟨live⟩⟩ ← IO.ofExcept (need (before.state.cellAt before.hidden) "missing private cell")
    let ⟨different⟩ ← IO.ofExcept (requireFact (after.state.cellAt before.hidden ≠ some binding)
      "moving the private write had no effect")
    if late : replaceFirst = false then
      have _different : ¬ Equivalent .endings (HostPromise.Worlds []) before.program after.program := by
        intro same
        have admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
        exact different ((same.2 (.num 3)).retained_cell admitted before.reached after.reached
          (before.kept.mpr late) live).2
      pure ()
