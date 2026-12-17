module

import Operations.Graph
import Operations.GraphReadbackTrace
import Operations.PublicIdentity
import EsmSplit.CoreJS.JobObservation
import EsmSplit.CoreJS.Reachability
import EsmSplit.CoreJS.SuspendingEquivalence
import EsmSplit.CoreJS.VisibleFrameCheck
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

open CoreJS.LinkedBehavior.JobObservation (Observes Retained snapshot)
open CoreJS.Machine.Suspending (Reaches Equivalent)
open PublicIdentity (need requireFact)

private structure AtThrow where
  program : Program
  state : State World.probe
  env : Env
  seen : Addr
  readback : StartupTraceReadback program [] 128 program.entry "seen" seen state
    (.error (.num 3)) (readCell seen state)

private theorem AtThrow.reached (a : AtThrow) :
    Reaches World.probe [] a.program (.user (.num 3)) (snapshot a.state (.num 3)) :=
  ⟨_, ⟨128, a.readback.threw, by simp⟩, rfl, rfl⟩

private structure Pending (replaceFirst : Bool) extends AtThrow where
  hidden : Addr
  allowed : HeapNode → Bool
  kept : Retained state (.cell hidden) ↔ replaceFirst = false

private def retention (s : State World.probe) (hidden read seen : Addr) (replaceFirst : Bool) :
    Except String ((HeapNode → Bool) × PLift (Retained s (.cell hidden) ↔ replaceFirst = false)) := do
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
      -- For the comparison, include the saved callee and its own edges.
      -- Even the late case must reach the cell comparison with a closed heap.
      let visible (n : HeapNode) := allowed true n || n == .obj saved || fn.nodes.contains n
      return (visible, ⟨by
        refine ⟨fun h => Bool.eq_false_iff.mpr fun early => ?_,
          fun late => kept.edge (.obj callee (capture.mpr late))⟩
        have inside := h.envelope (A := fun n => allowed true n = true)
          (fun j hj => List.all_eq_true.mp (Array.all_eq_true_iff_forall_mem.mp jobs j hj))
          (accessOk_sound (closed.trans early)).closed
        rw [excluded] at inside
        contradiction⟩)
    | _ => throw "missing saved activation"
  | _ => throw "throw did not preserve the pending await"

private def atThrow (source : String) (expected : Val) : IO AtThrow := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let link := (← IO.ofExcept graph.originalLink).link
  let some (_, env) := link.linked.head? | throw (IO.userError "missing entry")
  let ⟨[("seen", seen)], ⟨resolved⟩⟩ ← IO.ofExcept
      (PublicIdentity.exportsOf (EntryExports.resolve graph.installed.entry link.linked))
    | throw (IO.userError "only seen should be public")

  let ⟨s, hit⟩ ← IO.ofExcept (show Except String { s : State World.probe //
      beforeJobs World.probe [] 128 graph.installed = .throw (.num 3) s } from
    match beforeJobs World.probe [] 128 graph.installed with
    | .throw (.num 3) s => .ok ⟨s, rfl⟩
    | _ => .error "expected the module throw")
  unless s.world.handed.isEmpty && s.out.isEmpty && s.cellAt seen == some ⟨some (.num 0), true⟩ do
    throw (IO.userError "wrong state at the throw")

  -- A separate diagnostic drain, never part of the throwing run above.
  let .ok () resumed := Machine.drainJobs 128 1 s | throw (IO.userError "resume failed")
  let .ok value _ := readCell seen resumed | throw (IO.userError "missing resumed write")
  unless resumed.jobs.isEmpty && value == expected do
    throw (IO.userError "resume lost the saved call or read a stale value")
  return ⟨graph.installed, s, env, seen,
    ⟨link, _, resolved, by simp, machineTrace_beforeJobs link 128, hit, rfl⟩⟩

/-- EvaluateCall saves the callee before awaiting the argument. Only that
saved object can still reach hidden once the read binding is overwritten. -/
private def pending (replaceFirst writeFirst : Bool) (args : String := "await 0") : IO (Pending replaceFirst) := do
  let source := "let hidden = 1; let read = () => hidden; export let seen = 0; " ++
    "async function later() { seen = read(" ++ args ++ "); } " ++
    (if replaceFirst then "read = () => 9; later(); " else "later(); read = () => 9; ") ++
    (if writeFirst then "hidden = 2; throw 3;" else "throw 3; hidden = 2;")
  let expected := Val.num (if writeFirst then 2 else 1)
  let run ← atThrow source (if replaceFirst then .num 9 else expected)
  let some hidden := run.env.vars.lookup "hidden" | throw (IO.userError "missing private cell")
  let some read := run.env.vars.lookup "read" | throw (IO.userError "missing callee binding")
  unless run.state.cellAt hidden == some ⟨some expected, true⟩ do
    throw (IO.userError "wrong private value at the throw")
  let (allowed, ⟨kept⟩) ← IO.ofExcept (retention run.state hidden read run.seen replaceFirst)
  return ⟨run, hidden, allowed, kept⟩

private instance : DecidableEq World.probe.σ := by
  change DecidableEq Unit
  infer_instance

private def comparePending {early} (a b : Pending early) :=
  VisibleFrame.check a.allowed [a.seen] [.num 3] a.state b.state

/-- EvaluateCall saves the receiver along with the method. Both boxes share
the same function, and the binding points to the second box at both throws. -/
private def checkReceiver : IO Unit := do
  -- Keep the call in the same unit so both jobs have the same handler address.
  let source (initial : String) := "function read() { return this.value; } " ++
    "const first = {read: read, value: 1}; const next = {read: read, value: 2}; " ++
    "let box = " ++ initial ++ "; export let seen = 0; " ++
    "async function later() { seen = box.read(await 0); } later(); box = next; throw 3;"
  let late ← atThrow (source "first") (.num 1)
  let early ← atThrow (source "next") (.num 2)
  let some box := late.env.vars.lookup "box" | throw (IO.userError "missing receiver binding")
  let .ok (.obj current) _ := readCell box late.state | throw (IO.userError "missing replacement box")
  let [.reaction .fulfill none (some (.obj handler)) (.num 0)] := late.state.jobs.toList
    | throw (IO.userError "missing queued method call")
  let some (.awaitContinuation (head :: .callArgs (.obj fn) (.obj saved) :: rest) promise false) :=
      (late.state.objAt handler).bind Obj.code | throw (IO.userError "missing saved method and receiver")
  let some method := late.state.objAt fn | throw (IO.userError "missing method")
  unless late.seen == early.seen && late.state.jobs == early.state.jobs && saved != current do
    throw (IO.userError "expected a replaced receiver with the same export and FIFO")

  -- Await allocates two handlers. Only the queued one retains this call.
  let allowed : HeapNode → Bool := fun
    | .cell a => a == late.seen || a == box
    | .obj a => a.region == globalObject.region || [handler, promise, fn, saved, current].contains a ||
        method.nodes.contains (.obj a)
  let check (s : State World.probe) := VisibleFrame.check allowed [late.seen] [.num 3] s early.state
  match check late.state with
  | .error "different visible objects" => pure ()
  | .error reason => throw (IO.userError s!"wrong receiver refusal: {reason}")
  | .ok _ => throw (IO.userError "missed the saved receiver")

  -- Changing just the receiver must make the visible heap match, including
  -- the original callee, the argument frames and both boxes.
  let redirected := head :: .callArgs (.obj fn) (.obj current) :: rest
  let code := Code.awaitContinuation redirected promise false
  let heap := late.state.heap.modify handler.region (·.modify handler.index fun o => {o with code := some code})
  discard <| IO.ofExcept (check {late.state with heap})

public def main : IO Unit := do
  checkReceiver
  for replaceFirst in [false, true] do
    let before ← pending replaceFirst false
    let after ← pending replaceFirst true
    unless before.state.jobs == after.state.jobs && before.seen == after.seen do
      throw (IO.userError "moving the private write changed the FIFO or export address")
    let ⟨shared⟩ ← IO.ofExcept (requireFact (before.hidden = after.hidden) "different private cell")
    let ⟨binding, ⟨live⟩⟩ ← IO.ofExcept (need (before.state.cellAt before.hidden) "missing private cell")
    let ⟨different⟩ ← IO.ofExcept (requireFact (after.state.cellAt before.hidden ≠ some binding)
      "moving the private write had no effect")
    if late : replaceFirst = false then
      let .error "different visible cells" := comparePending before after
        | throw (IO.userError "expected a mismatch in the retained cell")
      -- Even a different budget cannot recover the old binding through
      -- the saved callee. No frame points at the private cell directly.
      have _noReplay : ¬ ∃ n obs, Observes (Machine.runProgram World.probe [] n after.program)
          (.user (.num 3)) obs ∧ obs.jobs = before.state.jobs ∧
          obs.retained (.cell before.hidden) = some (.inr binding) := by
        intro replay
        have kept : Retained after.state (.cell before.hidden) := shared.symm ▸ after.kept.mpr late
        have value := (after.readback.throw_retained kept _ _ _).mp replay
        apply different
        simpa [content] using value.2.2.symm
      have _different : ¬ Equivalent .endings (HostPromise.Worlds []) before.program after.program := by
        intro same
        have admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
        exact different ((same.2 (.num 3)).retained_cell admitted before.reached after.reached
          (before.kept.mpr late) live).2
      pure ()
    else
      let ⟨checked⟩ ← IO.ofExcept (comparePending before after)
      have _shared : Reaches World.probe [] after.program (.user (.num 3)) (snapshot before.state (.num 3)) := by
        rw [checked.observations.values (.num 3) (by simp)]
        exact after.reached
      pure ()

  -- The replacement ignores its arguments, so every drain still writes 9.
  -- Compare both the value saved before await and the expression after it.
  let original ← pending true false "1, await 0, 2"
  let moved ← pending true true "1, await 0, 2"
  discard <| IO.ofExcept (comparePending original moved)
  for args in ["3, await 0, 2", "1, await 0, 3"] do
    let changed ← pending true false args
    let .error "different visible objects" := comparePending original changed
      | throw (IO.userError s!"missed changed pending arguments: {args}")
    pure ()
